package main

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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
	t.Parallel()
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

// listenElsewhere is a program on the port that dogfood.sh didn't start. It
// takes a new port and keeps it, since a parallel test can take the one
// newDogfood closed.
func (d *dogfood) listenElsewhere() {
	d.t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		d.t.Fatal(err)
	}
	d.addr = ln.Addr().String()
	d.t.Cleanup(func() { ln.Close() })
}

func TestDogfoodServeRefusesATakenPort(t *testing.T) {
	d := newDogfood(t)
	d.listenElsewhere()
	out, err := d.run("", "serve")
	says(t, out, err, false, "make dogfood didn't start it")
}

// titles are the server's sessions, by the start of their first message.
func (d *dogfood) titles() []string {
	d.t.Helper()
	list, err := d.client().Sessions(context.Background())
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

// The first terminal starts the server, and closing it leaves the server and
// its session for the next terminal.
func TestDogfoodAttachStartsAServerThatOutlivesIt(t *testing.T) {
	d := newDogfood(t)
	out, err := d.run("hello\n", "attach")
	says(t, out, err, true, "starting a server")
	says(t, out, err, true, "keeps running at http://"+d.addr)
	if got := d.titles(); len(got) != 1 || got[0] != "hello" {
		t.Errorf("sessions = %q, want the terminal's", got)
	}
	out, err = d.run("/sessions\n/quit\n", "attach")
	says(t, out, err, true, "hello")
	says(t, out, err, true, "(this folder)")
	if strings.Contains(out, "starting a server") {
		t.Errorf("a second server started:\n%s", out)
	}
}

func TestTwoTerminalsAtOnceStartOneServer(t *testing.T) {
	d := newDogfood(t)
	outs := make(chan string, 2)
	for range 2 {
		go func() {
			out, err := d.run("/quit\n", "attach")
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

func TestDogfoodAttachRefusesAServerItDidntStart(t *testing.T) {
	d := newDogfood(t)
	d.listenElsewhere()
	out, err := d.run("", "attach")
	says(t, out, err, false, "make dogfood didn't start it")
}

func TestDogfoodAttachRefusesAnotherCheckout(t *testing.T) {
	d := newDogfood(t)
	d.serve()
	record := filepath.Join(d.dir, "server")
	b, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(b), "\n")
	lines[2] = "/another/checkout"
	if err := os.WriteFile(record, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := d.run("", "attach")
	says(t, out, err, false, "works on /another/checkout")
}

// The record of a server that was killed can have the id of some other process
// by now. This test's own process stands in for it.
func TestDogfoodAttachIgnoresALeftoverRecord(t *testing.T) {
	d := newDogfood(t)
	record := strconv.Itoa(os.Getpid()) + "\nhttp://" + d.addr + "\n/another/checkout\n"
	if err := os.WriteFile(filepath.Join(d.dir, "server"), []byte(record), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := d.run("/quit\n", "attach")
	says(t, out, err, true, "starting a server")
}
