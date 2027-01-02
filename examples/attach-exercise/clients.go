package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/creack/pty"
	"github.com/hinshun/vt10x"

	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/server/hostclient"
	"github.com/panyam/mcpkit/core"
)

// participant is what the steps need from client A.
type participant interface {
	// Submit types the task and doesn't wait for the turn.
	Submit(text string) error
	// ShowsAsk waits until the approval prompt is up, or until it is gone.
	ShowsAsk(ctx context.Context, up bool) error
	// ShowsTurnOnce waits for the finished turn, and fails if any part of it
	// is missing or shown twice.
	ShowsTurnOnce(ctx context.Context) error
	// ShowsChange waits until the client shows that B set the approval mode.
	ShowsChange(ctx context.Context, mode string) error
	// Exited says why the client stopped by itself, or nil if it is running.
	Exited() error
	// Kill ends the client without warning and waits until it is gone.
	Kill()
}

// newClient attaches a client to a session.
type newClient func(ctx context.Context, url, session string) (participant, error)

// goClient is a program that attaches with the server/hostclient package.
type goClient struct {
	session *hostclient.Session
	ctx     context.Context
	stop    context.CancelFunc
	running sync.WaitGroup

	mu      sync.Mutex
	events  []host.HostEvent
	err     error
	changed chan struct{}
}

func attachGo(ctx context.Context, url, session string) (participant, error) {
	return attach(ctx, url, session, "terminal")
}

// labelB is what B calls itself. A shows it beside what B does.
const labelB = "phone"

func attach(ctx context.Context, url, session, label string) (*goClient, error) {
	c := &goClient{session: hostclient.New(url, hostclient.Options{By: label}).Session(session), changed: make(chan struct{})}
	if _, err := c.session.Status(ctx); err != nil {
		return nil, err
	}
	c.ctx, c.stop = context.WithCancel(ctx)
	c.running.Go(func() {
		err := c.session.Events(c.ctx, hostclient.EventOptions{
			Event: func(ev host.HostEvent) { c.record(&ev, nil) },
			Reset: func() { c.record(nil, errors.New("the server couldn't continue the event stream")) },
		})
		c.record(nil, fmt.Errorf("the event stream ended: %w", err))
	})
	return c, nil
}

func (c *goClient) record(ev *host.HostEvent, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ev != nil {
		c.events = append(c.events, *ev)
	} else {
		c.err = err
	}
	close(c.changed)
	c.changed = make(chan struct{})
}

// waitFor returns the first event of kind, waiting for it if needed.
func (c *goClient) waitFor(ctx context.Context, kind host.HostEventKind) (host.HostEvent, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for {
		c.mu.Lock()
		events, err, changed := c.events, c.err, c.changed
		c.mu.Unlock()
		for _, ev := range events {
			if ev.Kind == kind {
				return ev, nil
			}
		}
		if err != nil {
			return host.HostEvent{}, err
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return host.HostEvent{}, fmt.Errorf("no %s event", kind)
		}
	}
}

func (c *goClient) count(kind host.HostEventKind) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, ev := range c.events {
		if ev.Kind == kind {
			n++
		}
	}
	return n
}

func (c *goClient) Submit(text string) error {
	c.running.Go(func() {
		// The call returns when the turn ends or this client is killed. The
		// events say how the turn went.
		_, _ = c.session.Submit(c.ctx, text, hostclient.SubmitOptions{})
	})
	return nil
}

func (c *goClient) ShowsAsk(ctx context.Context, up bool) error {
	ask, err := c.waitFor(ctx, host.HostElicitRequest)
	if err != nil || up {
		return err
	}
	done, err := c.waitFor(ctx, host.HostElicitResolved)
	if err == nil && done.AskID != ask.AskID {
		err = fmt.Errorf("ask %d is up, and ask %d was resolved", ask.AskID, done.AskID)
	}
	if err == nil && (done.By != labelB || done.Action != "accept") {
		err = fmt.Errorf("the ask was resolved with %q by %q", done.Action, done.By)
	}
	return err
}

// SetApprovals changes the session's approval mode, as a user would.
func (c *goClient) SetApprovals(ctx context.Context, mode string) error {
	_, err := c.session.Dispatch(ctx, "/approve "+mode)
	return err
}

func (c *goClient) ShowsChange(ctx context.Context, mode string) error {
	ev, err := c.waitFor(ctx, host.HostSessionUpdated)
	if err == nil && (ev.By != labelB || ev.Settings == nil || ev.Settings.ApprovalMode != mode) {
		err = fmt.Errorf("the change is %q by %q", ev.Message, ev.By)
	}
	return err
}

// Approve answers the ask that is up.
func (c *goClient) Approve(ctx context.Context) error {
	ask, err := c.waitFor(ctx, host.HostElicitRequest)
	if err != nil {
		return err
	}
	return c.session.RespondToAsk(ctx, ask.AskID, core.ElicitationResult{Action: "accept", Content: map[string]any{"confirm": true}}, "")
}

func (c *goClient) ShowsTurnOnce(ctx context.Context) error {
	done, err := c.waitFor(ctx, host.HostTurnDone)
	if err != nil {
		return err
	}
	if done.Result == nil || done.Result.Text != answer {
		return fmt.Errorf("the turn's answer is %+v", done.Result)
	}
	// A repeat would come after the turn-done above, so give it time to.
	time.Sleep(200 * time.Millisecond)
	for _, kind := range []host.HostEventKind{host.HostUserInput, host.HostElicitRequest, host.HostElicitResolved, host.HostTurnDone} {
		if n := c.count(kind); n != 1 {
			return fmt.Errorf("%d %s events, want 1", n, kind)
		}
	}
	var text strings.Builder
	results := 0
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, ev := range c.events {
		if ev.Kind == host.HostRunnerEvent {
			text.WriteString(ev.RunnerEvent.Text)
			if ev.RunnerEvent.ToolResult != nil {
				results++
			}
		}
	}
	if results != 1 {
		return fmt.Errorf("%d results for one command", results)
	}
	if n := strings.Count(text.String(), answer); n != 1 {
		return fmt.Errorf("the answer is shown %d times", n)
	}
	return nil
}

func (c *goClient) Exited() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func (c *goClient) Kill() {
	c.stop()
	c.running.Wait()
}

// terminal is agentchat in a pseudo-terminal.
type terminal struct {
	cmd    *exec.Cmd
	pty    *os.File
	exited chan struct{}

	mu  sync.Mutex
	out bytes.Buffer
	// screen is what a person would see now. The TUI redraws lines, so the raw
	// output has them many times.
	screen vt10x.Terminal
}

// buildAgentchat builds agentchat from this checkout.
func buildAgentchat() (bin string, cleanup func(), err error) {
	dir, err := os.MkdirTemp("", "attach-exercise-")
	if err != nil {
		return "", nil, err
	}
	if err := build(dir, "agentchat", "chat", "."); err != nil {
		os.RemoveAll(dir)
		return "", nil, err
	}
	return filepath.Join(dir, "agentchat"), func() { os.RemoveAll(dir) }, nil
}

// build builds pkg of a surface from this checkout, as dir/name. -w leaves out
// the debug info, which cuts agentchat's link from 9s to 3s. Go links again for
// each new dir, even when every package is cached.
func build(dir, name, surface, pkg string) error {
	cmd := exec.Command("go", "build", "-ldflags=-w", "-o", filepath.Join(dir, name), pkg)
	cmd.Dir = filepath.Join("..", "..", "surfaces", surface)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("build %s: %v\n%s", name, err, out)
	}
	return nil
}

func attachTerminal(bin string) newClient {
	return func(ctx context.Context, url, session string) (participant, error) {
		const rows, cols = 40, 120
		t := &terminal{screen: vt10x.New(vt10x.WithSize(cols, rows)), cmd: exec.CommandContext(ctx, bin, "--connect", url, "--session", session), exited: make(chan struct{})}
		t.cmd.Env = append(os.Environ(), "TERM=xterm-256color")
		f, err := pty.StartWithSize(t.cmd, &pty.Winsize{Rows: rows, Cols: cols})
		if err != nil {
			return nil, err
		}
		t.pty = f
		go func() {
			buf := make([]byte, 4096)
			for {
				n, err := f.Read(buf)
				t.mu.Lock()
				t.out.Write(buf[:n])
				_, _ = t.screen.Write(buf[:n])
				t.mu.Unlock()
				// At startup agentchat asks for the background color and the
				// cursor position, and waits 5 seconds for an answer.
				if bytes.Contains(buf[:n], []byte("\x1b[6n")) {
					_, _ = f.WriteString("\x1b]11;rgb:0000/0000/0000\x1b\\\x1b[1;1R")
				}
				if err != nil {
					break
				}
			}
			_ = t.cmd.Wait()
			close(t.exited)
		}()
		return t, nil
	}
}

var escapes = regexp.MustCompile("\x1b\\[[0-9;?]*[a-zA-Z]")

// Exited returns the last line agentchat printed, since an agentchat that
// can't attach says why and exits. What Submit typed is echoed before it.
func (t *terminal) Exited() error {
	select {
	case <-t.exited:
	default:
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	lines := strings.Split(strings.TrimSpace(escapes.ReplaceAllString(t.out.String(), "")), "\n")
	return fmt.Errorf("it exited: %s", strings.TrimSpace(lines[len(lines)-1]))
}

// Submit types once the input is on the screen, as a person would.
func (t *terminal) Submit(text string) error {
	err := t.shows(context.Background(), func(screen string) error {
		if !strings.Contains(screen, "message, or /command") {
			return errors.New("agentchat shows no input")
		}
		return nil
	})
	if err != nil {
		return err
	}
	_, err = t.pty.WriteString(text + "\r")
	return err
}

// shows waits until the screen passes check, which returns what is wrong.
func (t *terminal) shows(ctx context.Context, check func(screen string) error) error {
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := t.Exited(); err != nil {
			return err
		}
		t.mu.Lock()
		screen := t.screen.String()
		t.mu.Unlock()
		err := check(screen)
		if err == nil || ctx.Err() != nil {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w. The screen:\n%s", err, strings.TrimSpace(screen))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (t *terminal) ShowsAsk(ctx context.Context, up bool) error {
	return t.shows(ctx, func(screen string) error {
		if strings.Contains(screen, "confirm (y/n)") != up {
			return fmt.Errorf("the approval prompt is up = %v", !up)
		}
		if !up && !strings.Contains(screen, "approved on "+labelB) {
			return errors.New("the prompt went away without a word about who answered")
		}
		return nil
	})
}

func (t *terminal) ShowsTurnOnce(ctx context.Context) error {
	once := func(screen string) error {
		for _, want := range []string{"› " + task, "✓ deploy", "approved on " + labelB, answer} {
			if n := strings.Count(screen, want); n != 1 {
				return fmt.Errorf("%q is on the screen %d times", want, n)
			}
		}
		if strings.Contains(screen, "confirm (y/n)") {
			return errors.New("the answered approval asks again")
		}
		return nil
	}
	if err := t.shows(ctx, once); err != nil {
		return err
	}
	// The terminal's answer comes in as typed text. bubbletea asks before it
	// reads the keyboard, and a later question puts the answer in the input.
	t.mu.Lock()
	asked := bytes.Count(t.out.Bytes(), []byte("\x1b]11;?"))
	t.mu.Unlock()
	if asked > 1 {
		return fmt.Errorf("agentchat asked for the background color %d times", asked)
	}
	// A repeat would come later, so look again.
	time.Sleep(300 * time.Millisecond)
	return t.shows(ctx, once)
}

func (t *terminal) ShowsChange(ctx context.Context, mode string) error {
	return t.shows(ctx, func(screen string) error {
		for _, want := range []string{"approval mode: " + mode + " (from " + labelB + ")", "approvals " + mode} {
			if !strings.Contains(screen, want) {
				return fmt.Errorf("%q isn't on the screen", want)
			}
		}
		return nil
	})
}

func (t *terminal) Kill() {
	_ = t.cmd.Process.Kill()
	<-t.exited
	t.pty.Close()
}
