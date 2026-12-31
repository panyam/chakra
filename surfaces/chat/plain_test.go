package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/server"
	"github.com/panyam/chakra/server/hostclient"
	"github.com/panyam/mcpkit/core"
)

// toolCall is a model turn that calls one tool.
func toolCall(name string) chakratest.StubTurn {
	return chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c-" + name, Name: name, Args: core.NewRawJSON(json.RawMessage(`{}`))}}}
}

// served is an App behind an HTTP server. deploy waits for release, and says on
// started that it runs.
type served struct {
	client           *hostclient.Client
	url              string
	started, release chan struct{}
}

func serve(t *testing.T, mode string, turns ...chakratest.StubTurn) *served {
	t.Helper()
	d := &served{started: make(chan struct{}, 1), release: make(chan struct{})}
	tools := agent.NewFuncSource()
	if err := tools.AddToolFunc(core.ToolDef{Name: "deploy", InputSchema: map[string]any{"type": "object"}},
		func(ctx context.Context, _ map[string]any) (*core.ToolResult, error) {
			d.started <- struct{}{}
			select {
			case <-d.release:
				return &core.ToolResult{Content: []core.Content{{Type: "text", Text: "deployed"}}}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}); err != nil {
		t.Fatal(err)
	}
	app, err := host.NewApp(&host.Config{Model: host.ModelConfig{BaseURL: "http://unused", Model: "m"}, Approval: &host.ApprovalConfig{Mode: mode}},
		io.Discard, strings.NewReader(""), host.WithProvider(chakratest.NewStubProvider(turns...)),
		host.WithElicitationUI(surfaceAnswers), host.WithToolSource("ops", tools))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(server.Handler(app))
	t.Cleanup(func() { ts.CloseClientConnections(); ts.Close() })
	d.url = ts.URL
	d.client = hostclient.New(ts.URL, hostclient.Options{By: clientLabel})
	return d
}

// plainTerm is a terminal in plain mode.
type plainTerm struct {
	*screen
	keys      *io.PipeWriter
	interrupt chan os.Signal
	ended     chan error
	at        int
}

func (d *served) terminal(t *testing.T) *plainTerm {
	in, keys := io.Pipe()
	p := &plainTerm{screen: &screen{}, keys: keys, interrupt: make(chan os.Signal, 1), ended: make(chan error, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { p.ended <- runPlain(ctx, d.client.Session(""), in, p, false, p.interrupt) }()
	return p
}

func (p *plainTerm) shows(t *testing.T, text string) {
	t.Helper()
	p.at = p.waitFor(t, p.at, text)
}

func (p *plainTerm) ends(t *testing.T) {
	t.Helper()
	select {
	case err := <-p.ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the terminal didn't exit")
	}
}

// A script on stdin runs its lines in order, each after the turn before it.
func TestPlainRunsAScriptInOrder(t *testing.T) {
	d := serve(t, "allow", chakratest.StubTurn{Text: "first answer"}, chakratest.StubTurn{Text: "second answer"})
	out := &screen{}
	if err := runPlain(context.Background(), d.client.Session(""), strings.NewReader("one\n/nonsense\ntwo\n"), out, false, nil); err != nil {
		t.Fatal(err)
	}
	at := 0
	for _, want := range []string{"first answer", "unknown command", "second answer"} {
		at = out.waitFor(t, at, want)
	}
	if n := strings.Count(out.buf.String(), "answer"); n != 2 {
		t.Errorf("%d answers on the screen, want 2:\n%s", n, out.buf.String())
	}
}

// Two terminals share a session. B sees A's message and its approval, answers
// it, and A's prompt goes away.
func TestPlainSharesASession(t *testing.T) {
	d := serve(t, "ask", toolCall("deploy"), chakratest.StubTurn{Text: "all done"})
	a, b := d.terminal(t), d.terminal(t)
	a.shows(t, "> ")
	b.shows(t, "> ")
	io.WriteString(a.keys, "ship it\n")
	b.shows(t, "> ship it")
	a.shows(t, "confirm (y/n): ")
	b.shows(t, "confirm (y/n): ")
	io.WriteString(b.keys, "y\n")
	a.shows(t, "approved on terminal")
	<-d.started
	close(d.release)
	a.shows(t, "all done")
	b.shows(t, "all done")
	a.shows(t, "> ")
	io.WriteString(a.keys, "/quit\n")
	a.ends(t)
	if strings.Contains(a.buf.String(), "> ship it") {
		t.Errorf("A repeats its own message:\n%s", a.buf.String())
	}
}

// A terminal that attaches later shows the conversation once.
func TestPlainShowsThePast(t *testing.T) {
	d := serve(t, "allow", chakratest.StubTurn{Text: "the answer"})
	if _, err := d.client.Session("").Submit(context.Background(), "a question", hostclient.SubmitOptions{}); err != nil {
		t.Fatal(err)
	}
	p := d.terminal(t)
	p.shows(t, "> a question")
	p.shows(t, "the answer")
	p.shows(t, "> ")
	p.keys.Close()
	p.ends(t)
	if n := strings.Count(p.buf.String(), "the answer"); n != 1 {
		t.Errorf("the answer shows %d times", n)
	}
}

// The first Ctrl-C stops the tool call and the turn goes on. With no call to
// stop, it ends the turn.
func TestPlainInterrupts(t *testing.T) {
	d := serve(t, "allow", toolCall("deploy"), chakratest.StubTurn{Text: "stopped, moving on"})
	p := d.terminal(t)
	p.shows(t, "> ")
	p.interrupt <- os.Interrupt
	p.shows(t, "nothing to interrupt")
	p.shows(t, "> ")
	io.WriteString(p.keys, "ship it\n")
	<-d.started
	p.interrupt <- os.Interrupt
	// The two come on different connections, in either order.
	p.waitFor(t, p.at, "interrupting tool call")
	p.waitFor(t, p.at, "stopped, moving on")
}

// Another client cancels the turn while its approval waits. The next line is
// then a message and not an answer, and it doesn't have to wait.
func TestPlainDropsTheAskOfACancelledTurn(t *testing.T) {
	d := serve(t, "ask", toolCall("deploy"), chakratest.StubTurn{Text: "hello again"})
	p := d.terminal(t)
	p.shows(t, "> ")
	io.WriteString(p.keys, "ship it\n")
	p.shows(t, "confirm (y/n): ")
	if ok, err := d.client.Session("").Cancel(context.Background(), ""); !ok || err != nil {
		t.Fatalf("cancel = %v, %v", ok, err)
	}
	p.shows(t, "turn cancelled")
	start := time.Now()
	p.shows(t, "> ")
	if d := time.Since(start); d > endGrace/2 {
		t.Errorf("the prompt took %v to come back", d)
	}
	io.WriteString(p.keys, "hello\n")
	p.shows(t, "hello again")
}

// The input ends while an approval waits, so nobody can answer it.
func TestPlainCancelsAnAskWhenTheInputEnds(t *testing.T) {
	d := serve(t, "ask", toolCall("deploy"), chakratest.StubTurn{Text: "not shipped"})
	out := &screen{}
	if err := runPlain(context.Background(), d.client.Session(""), strings.NewReader("ship it\n"), out, false, nil); err != nil {
		t.Fatal(err)
	}
	out.waitFor(t, 0, "not shipped")
	if len(d.started) != 0 {
		t.Error("the call ran without an approval")
	}
}

func TestPlainSaysWhyTheServerRefused(t *testing.T) {
	d := serve(t, "allow")
	in, _ := io.Pipe()
	err := runPlain(context.Background(), d.client.Session("nope"), in, &screen{}, false, nil)
	if err == nil || !strings.Contains(err.Error(), "nope") {
		t.Errorf("err = %v", err)
	}
}
