package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/panyam/chakra/server/hostclient"
)

// binaries builds agentchat and agentweb once for every test, side by side in
// binDir, with make dogfood-build. Go links again for each new folder, even
// when every package is cached, and -w cuts agentchat's link from 9s to 3s by
// leaving out the debug info.
var binDir string

var binaries = sync.OnceValues(func() (string, error) {
	var err error
	if binDir, err = os.MkdirTemp("", "attach-exercise-"); err != nil {
		return "", err
	}
	// The target refuses to run without gopls. The scripted model never calls it,
	// so an empty one will do on a machine that has none, such as GitHub's.
	path := os.Getenv("PATH")
	if _, err := exec.LookPath("gopls"); err != nil {
		if err := os.WriteFile(filepath.Join(binDir, "gopls"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			return "", err
		}
		path = binDir + string(os.PathListSeparator) + path
	}
	cmd := exec.Command("make", "-C", filepath.Join("..", ".."), "dogfood-build", "DOGFOOD_BIN="+binDir)
	cmd.Env = append(os.Environ(), "PATH="+path, "GOFLAGS="+os.Getenv("GOFLAGS")+" -ldflags=-w")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("make dogfood-build: %v\n%s", err, out)
	}
	return binDir, nil
})

func TestMain(m *testing.M) {
	code := m.Run()
	if binDir != "" {
		os.RemoveAll(binDir)
	}
	os.Exit(code)
}

// served is a profile on agentweb's offline demo model, with a sessions folder
// and a port of its own.
type served struct {
	t                         *testing.T
	bin, profile, state, addr string
}

func newServed(t *testing.T) *served {
	t.Helper()
	t.Parallel()
	bin, err := binaries()
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	d := &served{t: t, bin: bin, profile: newProfile(t), state: t.TempDir(), addr: ln.Addr().String()}
	t.Cleanup(func() { _, _ = d.down() })
	return d
}

// newProfile makes a profile folder called dogfood.
func newProfile(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "dogfood")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func (d *served) command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "CHAKRA_PROFILE_FOLDER="+d.state)
	cmd.WaitDelay = time.Second
	return cmd
}

// run runs one command to its end with input typed into it.
func (d *served) run(input, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := d.command(ctx, name, args...)
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (d *served) up(input string, more ...string) (string, error) {
	args := append([]string{"up", "--profile", d.profile, "--addr", d.addr, "--ui", "plain"}, more...)
	return d.run(input, filepath.Join(d.bin, "agentchat"), append(args, "--", "--demo")...)
}

func (d *served) down() (string, error) {
	return d.run("", filepath.Join(d.bin, "agentchat"), "down", "--profile", d.profile)
}

func (d *served) serveArgs() []string {
	return []string{"--profile", d.profile, "--addr", d.addr, "--demo"}
}

// serve starts agentweb in the foreground and returns once it answers.
func (d *served) serve() *exec.Cmd {
	d.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cmd := d.command(ctx, filepath.Join(d.bin, "agentweb"), d.serveArgs()...)
	if err := cmd.Start(); err != nil {
		d.t.Fatal(err)
	}
	d.t.Cleanup(func() { cancel(); _ = cmd.Wait() })
	for range 600 {
		if c, err := net.Dial("tcp", d.addr); err == nil {
			c.Close()
			return cmd
		}
		time.Sleep(100 * time.Millisecond)
	}
	d.t.Fatal("the server never answered")
	return nil
}

// listenElsewhere is another program on the port. It takes a new port and
// keeps it, since a parallel test can take the one newServed closed.
func (d *served) listenElsewhere() {
	d.t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		d.t.Fatal(err)
	}
	d.addr = ln.Addr().String()
	d.t.Cleanup(func() { ln.Close() })
}

// titles are the server's sessions, by the start of their first message.
func (d *served) titles() []string {
	d.t.Helper()
	list, err := hostclient.New("http://"+d.addr, hostclient.Options{}).Sessions(context.Background())
	if err != nil {
		d.t.Fatal(err)
	}
	var out []string
	for _, s := range list {
		if s.GetTitle() != "" {
			out = append(out, s.GetTitle())
		}
	}
	return out
}

// says fails unless the output has want, and err matches ok.
func says(t *testing.T, out string, err error, ok bool, want string) {
	t.Helper()
	if (err == nil) != ok || !strings.Contains(out, want) {
		t.Errorf("err = %v, want ok = %v and %q in:\n%s", err, ok, want, out)
	}
}

func TestAgentwebServesAProfileOnce(t *testing.T) {
	d := newServed(t)
	first := d.serve()
	d.titles()
	out, err := d.run("", filepath.Join(d.bin, "agentweb"), d.serveArgs()...)
	says(t, out, err, false, "is already running at http://"+d.addr)

	out, err = d.down()
	says(t, out, err, true, "stopped the server")
	if t.Failed() {
		return // the server still runs, so waiting for it would hang
	}
	_ = first.Wait()
	out, err = d.down()
	says(t, out, err, true, "no server is running")
}

func TestAgentwebRefusesATakenPort(t *testing.T) {
	d := newServed(t)
	d.listenElsewhere()
	out, err := d.run("", filepath.Join(d.bin, "agentweb"), d.serveArgs()...)
	says(t, out, err, false, "another program is listening on "+d.addr)
}

// up shows the server's own reason, since the server's output goes to a file.
func TestUpRefusesATakenPort(t *testing.T) {
	d := newServed(t)
	d.listenElsewhere()
	out, err := d.up("")
	says(t, out, err, false, "another program is listening on "+d.addr)
}

// The first terminal starts the server, and closing it leaves the server and
// its session for the next terminal.
func TestUpStartsAServerThatOutlivesIt(t *testing.T) {
	d := newServed(t)
	out, err := d.up("hello\n")
	says(t, out, err, true, "starting a server")
	says(t, out, err, true, "keeps running at http://"+d.addr)
	if got := d.titles(); len(got) != 1 || got[0] != "hello" {
		t.Errorf("sessions = %q, want the terminal's", got)
	}
	out, err = d.up("/sessions\n/quit\n")
	says(t, out, err, true, "hello")
	if strings.Contains(out, "starting a server") {
		t.Errorf("a second server started:\n%s", out)
	}
}

// A server started by hand is the same server to up.
func TestUpAttachesToAgentweb(t *testing.T) {
	d := newServed(t)
	d.serve()
	out, err := d.up("/quit\n", "--active", "other")
	says(t, out, err, true, "attached to session")
	says(t, out, err, true, "this does nothing: --active=other")
	if strings.Contains(out, "starting a server") {
		t.Errorf("a second server started:\n%s", out)
	}
}

func TestTwoTerminalsAtOnceStartOneServer(t *testing.T) {
	d := newServed(t)
	outs := make(chan string, 2)
	for range 2 {
		go func() {
			out, err := d.up("/quit\n")
			if err != nil {
				out += err.Error()
			}
			outs <- out
		}()
	}
	all := <-outs + <-outs
	if strings.Count(all, "starting a server") != 1 || strings.Count(all, "attached to session") != 2 {
		t.Errorf("want one server and two terminals:\n%s", all)
	}
}

// Two checkouts have a folder with one name, so they share the sessions. While
// one's server runs, the other is refused. After that it takes over, with a
// note.
func TestTwoFoldersWithOneName(t *testing.T) {
	d := newServed(t)
	d.serve()
	first := d.profile
	d.profile = newProfile(t)
	out, err := d.up("")
	says(t, out, err, false, filepath.Join(filepath.Base(filepath.Dir(first)), "dogfood"))
	if out, err = d.down(); err != nil {
		t.Fatal(out, err)
	}
	out, err = d.up("/quit\n")
	says(t, out, err, true, "were last used from")
	says(t, out, err, true, "attached to session")
}

func TestUpRefusesAServerOnAnotherWorkspace(t *testing.T) {
	d := newServed(t)
	d.serve()
	out, err := d.up("", "--workspace", t.TempDir())
	says(t, out, err, false, "works on no folder, not on")
}

// A killed server leaves its record behind, and the next up starts a new one.
func TestUpAfterAKilledServer(t *testing.T) {
	d := newServed(t)
	first := d.serve()
	if err := first.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = first.Wait()
	out, err := d.up("/quit\n")
	says(t, out, err, true, "starting a server")
	says(t, out, err, true, "attached to session")
}

// The make targets are a build and the commands above.
// -o skips the build, which binaries has done.
func TestMakeDogfood(t *testing.T) {
	d := newServed(t)
	mk := func(target string) (string, error) {
		return d.run("hello\n/quit\n", "make", "-C", filepath.Join("..", ".."), "-o", "dogfood-build", target, "DOGFOOD_BIN="+d.bin,
			"DOGFOOD_ADDR="+d.addr, "DOGFOOD_UI=plain", "DOGFOOD_ACTIVE=", "DOGFOOD_ARGS=--demo", "CHAKRA_PROFILE_FOLDER="+d.state)
	}
	out, err := mk("dogfood")
	says(t, out, err, true, "attached to session")
	says(t, out, err, true, "keeps running at http://"+d.addr)
	out, err = mk("dogfood-stop")
	says(t, out, err, true, "stopped the server")
}
