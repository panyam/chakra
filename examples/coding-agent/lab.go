package main

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Some behaviors don't go through agentchat: a server's RPC, or what a make
// target prints. A case with a Do gets a Lab, which builds and runs any
// program in the tree.

// tree is a chakra source tree to grade. Its programs are built on first
// use, into bin, and shared by every case that runs on it.
type tree struct {
	Label string
	Dir   string

	bin   string
	mu    sync.Mutex
	built map[string]*once
}

// once is the result of something done once per tree.
type once struct {
	sync.Once
	out string
	err error
}

func newTree(dir, bin, label string) (*tree, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if bin, err = filepath.Abs(bin); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return nil, err
	}
	return &tree{Label: label, Dir: dir, bin: bin, built: map[string]*once{}}, nil
}

// do runs f the first time it is called with key, and returns that result
// every time.
func (t *tree) do(key string, f func() (string, error)) (string, error) {
	t.mu.Lock()
	o := t.built[key]
	if o == nil {
		o = &once{}
		t.built[key] = o
	}
	t.mu.Unlock()
	o.Do(func() { o.out, o.err = f() })
	return o.out, o.err
}

// goBuild builds pkg of the module at dir, and returns the binary's path.
func (t *tree) goBuild(name, dir, pkg string, flags ...string) (string, error) {
	return t.do("build "+name, func() (string, error) {
		out := filepath.Join(t.bin, name)
		args := append([]string{"build", "-o", out}, flags...)
		if msg, err := run(filepath.Join(t.Dir, dir), "go", append(args, pkg)...); err != nil {
			return "", fmt.Errorf("build %s in %s: %v\n%s", name, t.Label, err, msg)
		}
		return out, nil
	})
}

func (t *tree) agentchat() (string, error) { return t.goBuild("agentchat", "surfaces/chat", ".") }

// Lab is what a case's Do works with: one tree, a directory of its own, and
// ways to run the tree's programs. Everything it starts stops when Do
// returns.
type Lab struct {
	Tree string // the source tree's root
	Dir  string // the run's directory

	ctx   context.Context
	tree  *tree
	execs int
	stop  []func()
}

// newLab empties dir and returns a Lab on it.
func newLab(ctx context.Context, t *tree, dir string) (*Lab, error) {
	if err := os.RemoveAll(dir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	return &Lab{Tree: t.Dir, Dir: dir, ctx: ctx, tree: t}, nil
}

func (l *Lab) close() {
	for i := len(l.stop) - 1; i >= 0; i-- {
		l.stop[i]()
	}
}

// Exec runs one agentchat input, as a case with a Script does.
func (l *Lab) Exec(in input) (Run, error) {
	l.execs++
	return runScript(l.ctx, l.tree, in, filepath.Join(l.Dir, fmt.Sprintf("exec-%d", l.execs)))
}

// Bin builds the main package pkg of the module at dir, once per tree.
func (l *Lab) Bin(name, dir, pkg string, flags ...string) (string, error) {
	return l.tree.goBuild(name, dir, pkg, flags...)
}

//go:embed tasks/testdata/probes
var probes embed.FS

// Probe builds tasks/testdata/probes/<name>/main.go as a package of the
// module at dir. A probe reaches what no program of the tree offers, such as
// a second signed-in user. It uses only names the base commit has. The build
// goes through an overlay, so no file is added to the tree.
func (l *Lab) Probe(name, dir string) (string, error) {
	src, err := probes.ReadFile("tasks/testdata/probes/" + name + "/main.go")
	if err != nil {
		return "", err
	}
	file, overlay := filepath.Join(l.tree.bin, name+".go"), filepath.Join(l.tree.bin, name+".json")
	if _, err := l.tree.do("probe "+name, func() (string, error) {
		if err := os.WriteFile(file, src, 0o644); err != nil {
			return "", err
		}
		b, err := json.Marshal(map[string]any{"Replace": map[string]string{
			filepath.Join(l.Tree, dir, "specprobe", "main.go"): file,
		}})
		if err != nil {
			return "", err
		}
		return "", os.WriteFile(overlay, b, 0o644)
	}); err != nil {
		return "", err
	}
	return l.Bin("probe-"+name, dir, "./specprobe", "-overlay", overlay)
}

// Node runs tasks/testdata/probes/<name>.mts in a TypeScript tree, and returns
// what it prints. The tree needs tsx in its packages. The file is outside the
// tree, so the probe imports the tree's code by its working directory.
func (l *Lab) Node(name string, args ...string) (string, error) {
	file, err := l.tree.do("node "+name, func() (string, error) {
		src, err := probes.ReadFile("tasks/testdata/probes/" + name + ".mts")
		if err != nil {
			return "", err
		}
		file := filepath.Join(l.tree.bin, name+".mts")
		return file, os.WriteFile(file, src, 0o644)
	})
	if err != nil {
		return "", err
	}
	r, err := l.Command(".", nil, "node", append([]string{"--import", "tsx", file}, args...)...)
	if err == nil && r.Exit != 0 {
		err = fmt.Errorf("the %s probe exits %d: %s", name, r.Exit, strings.TrimSpace(r.Out))
	}
	return r.Out, err
}

// Result is what a command printed, and its exit code.
type Result struct {
	Out  string // stdout and stderr together
	Exit int
}

// Command runs a program in dir, a path in the tree, and waits for it. env
// adds NAME=value pairs. Its error is for a program that didn't start or
// didn't finish, and a non-zero exit is in the Result.
func (l *Lab) Command(dir string, env []string, name string, args ...string) (Result, error) {
	cmd := exec.CommandContext(l.ctx, name, args...)
	cmd.Dir = filepath.Join(l.Tree, dir)
	// A make that runs this program would pass its own flags to a make here.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "MAKEFLAGS=") || strings.HasPrefix(kv, "MFLAGS=") || strings.HasPrefix(kv, "MAKELEVEL=")
	})
	// go finds its module through PWD, which a symlinked temp directory
	// needs to match the paths in an overlay.
	cmd.Env = append(append(cmd.Env, "PWD="+cmd.Dir), env...)
	cmd.WaitDelay = 10 * time.Second
	ownGroup(cmd)
	out, err := cmd.CombinedOutput()
	r := Result{Out: string(out)}
	var ee *exec.ExitError
	switch {
	case l.ctx.Err() != nil:
		return r, fmt.Errorf("%s didn't finish: %w", name, l.ctx.Err())
	case errors.As(err, &ee):
		r.Exit = ee.ExitCode()
	case err != nil:
		return r, err
	}
	return r, nil
}

// Once returns f's result, and calls it only the first time a case on this
// tree asks for key. Several cases can then read one slow command's output.
func (l *Lab) Once(key string, f func() (string, error)) (string, error) { return l.tree.do(key, f) }

// Addr is a free address on the loopback interface.
func (l *Lab) Addr() (string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer ln.Close()
	return ln.Addr().String(), nil
}

// Server is a program the Lab started.
type Server struct {
	cmd  *exec.Cmd
	log  string
	done chan struct{}
}

// Start runs a server in the Lab's directory, and returns once url answers
// anything over HTTP. An address such as 127.0.0.1:6379 waits for a TCP
// connection instead.
func (l *Lab) Start(url, bin string, args ...string) (*Server, error) {
	s := &Server{cmd: exec.CommandContext(l.ctx, bin, args...), done: make(chan struct{})}
	f, err := os.CreateTemp(l.Dir, filepath.Base(bin)+"-*.log")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	s.log = f.Name()
	s.cmd.Dir, s.cmd.Stdout, s.cmd.Stderr = l.Dir, f, f
	ownGroup(s.cmd)
	if err := s.cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		s.cmd.Wait()
		close(s.done)
	}()
	l.stop = append(l.stop, s.Stop)
	client := &http.Client{Timeout: 5 * time.Second}
	up := func() bool {
		if !strings.Contains(url, "://") {
			c, err := net.DialTimeout("tcp", url, time.Second)
			if err == nil {
				c.Close()
			}
			return err == nil
		}
		resp, err := client.Get(url)
		if err == nil {
			resp.Body.Close()
		}
		return err == nil
	}
	deadline := time.Now().Add(30 * time.Second)
	for !up() {
		select {
		case <-s.done:
			return nil, fmt.Errorf("%s stopped: %s", filepath.Base(bin), s.tail())
		case <-l.ctx.Done():
			return nil, l.ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("%s never answered at %s: %s", filepath.Base(bin), url, s.tail())
		}
	}
	return s, nil
}

// Stop kills the server and waits for it.
func (s *Server) Stop() {
	s.cmd.Cancel()
	<-s.done
}

// tail is the last of what the server printed, or its panic when it had one.
func (s *Server) tail() string {
	b, _ := os.ReadFile(s.log)
	out := strings.TrimSpace(string(b))
	if i := strings.Index(out, "panic: "); i >= 0 {
		return firstLine(out[i:])
	}
	return out[max(0, len(out)-600):]
}

// Reply is an HTTP answer.
type Reply struct {
	Status int
	Body   string
}

// Get fetches url.
func (l *Lab) Get(url string) (Reply, error) {
	req, err := http.NewRequestWithContext(l.ctx, http.MethodGet, url, nil)
	if err != nil {
		return Reply{}, err
	}
	return send(http.DefaultClient, req)
}

// Post sends body as JSON. header adds headers, as name and value in turn.
func (l *Lab) Post(url string, body any, header ...string) (Reply, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return Reply{}, err
	}
	req, err := http.NewRequestWithContext(l.ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return Reply{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	return send(http.DefaultClient, req)
}

func send(c *http.Client, req *http.Request) (Reply, error) {
	resp, err := c.Do(req)
	if err != nil {
		return Reply{}, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return Reply{Status: resp.StatusCode, Body: string(b)}, err
}
