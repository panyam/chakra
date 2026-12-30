package main

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/panyam/chakra/server/hostclient"
)

// dogfood runs scripts/dogfood.sh over agentweb's offline demo model, with a
// state directory and a port of its own.
type dogfood struct {
	t         *testing.T
	dir, addr string
}

func newDogfood(t *testing.T) *dogfood {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	d := &dogfood{t: t, dir: t.TempDir(), addr: ln.Addr().String()}
	t.Cleanup(func() { _, _ = d.run("", "stop") })
	return d
}

func (d *dogfood) command(ctx context.Context, verb string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "bash", filepath.Join("..", "..", "scripts", "dogfood.sh"), verb)
	cmd.Env = append(os.Environ(), "DOGFOOD_DEMO=1", "DOGFOOD_DIR="+d.dir, "DOGFOOD_ADDR="+d.addr, "DOGFOOD_UI=plain", "DOGFOOD_ACTIVE=")
	cmd.WaitDelay = time.Second
	return cmd
}

// run runs one command to its end with input typed into it.
func (d *dogfood) run(input, verb string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := d.command(ctx, verb)
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// serve starts the server in the foreground and returns once it answers.
func (d *dogfood) serve() *exec.Cmd {
	d.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cmd := d.command(ctx, "serve")
	if err := cmd.Start(); err != nil {
		d.t.Fatal(err)
	}
	d.t.Cleanup(func() { cancel(); _ = cmd.Wait() })
	for range 1200 {
		if c, err := net.Dial("tcp", d.addr); err == nil {
			c.Close()
			return cmd
		}
		time.Sleep(100 * time.Millisecond)
	}
	d.t.Fatal("the server never answered")
	return nil
}

func (d *dogfood) client() *hostclient.Client {
	return hostclient.New("http://"+d.addr, hostclient.Options{})
}

// says fails unless the output has want, and err matches ok.
func says(t *testing.T, out string, err error, ok bool, want string) {
	t.Helper()
	if (err == nil) != ok || !strings.Contains(out, want) {
		t.Errorf("err = %v, want ok = %v and %q in:\n%s", err, ok, want, out)
	}
}

func TestDogfoodServesOnce(t *testing.T) {
	d := newDogfood(t)
	first := d.serve()
	if _, err := d.client().Sessions(context.Background()); err != nil {
		t.Fatal(err)
	}
	out, err := d.run("", "serve")
	says(t, out, err, false, "is already running at http://"+d.addr)

	out, err = d.run("", "stop")
	says(t, out, err, true, "stopped the server")
	_ = first.Wait()
	out, err = d.run("", "stop")
	says(t, out, err, true, "no server is running")
}

// listenElsewhere is a program on the port that dogfood.sh didn't start.
func (d *dogfood) listenElsewhere() {
	ln, err := net.Listen("tcp", d.addr)
	if err != nil {
		d.t.Fatal(err)
	}
	d.t.Cleanup(func() { ln.Close() })
}

func TestDogfoodServeRefusesATakenPort(t *testing.T) {
	d := newDogfood(t)
	d.listenElsewhere()
	out, err := d.run("", "serve")
	says(t, out, err, false, "make dogfood didn't start it")
}
