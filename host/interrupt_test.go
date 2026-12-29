package host

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
	"github.com/panyam/mcpkit/server"
	"github.com/panyam/mcpkit/testutil"
)

// recordingObserver captures HostEvents and can run a hook on each one, so a
// test can act at an exact point in a turn rather than racing a sleep.
type recordingObserver struct {
	mu     sync.Mutex
	runner []agent.Event
	hook   func(agent.Event)
}

func (o *recordingObserver) On(e HostEvent) {
	if e.Kind != HostRunnerEvent || e.RunnerEvent.Kind == "" {
		return
	}
	o.mu.Lock()
	o.runner = append(o.runner, e.RunnerEvent)
	hook := o.hook
	o.mu.Unlock()
	if hook != nil {
		hook(e.RunnerEvent)
	}
}

func (o *recordingObserver) kinds() []agent.EventKind {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]agent.EventKind, 0, len(o.runner))
	for _, e := range o.runner {
		out = append(out, e.Kind)
	}
	return out
}

func has(kinds []agent.EventKind, want agent.EventKind) bool {
	for _, k := range kinds {
		if k == want {
			return true
		}
	}
	return false
}

// blockingToolServer serves a "block" tool that parks until release is closed
// or its context is cancelled. While it parks, a test can interrupt it
// mid-call and observe that without a sleep-based race.
func blockingToolServer(t *testing.T, release <-chan struct{}) *httptest.Server {
	t.Helper()
	srv := testutil.NewTestServer()
	srv.Register(core.TextTool[struct{}]("block", "Blocks until released or cancelled",
		func(ctx core.ToolContext, _ struct{}) (string, error) {
			select {
			case <-release:
				return "released", nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		},
	))
	ts := httptest.NewServer(srv.Handler(server.WithStreamableHTTP(true)))
	t.Cleanup(ts.Close)
	return ts
}

// TestInterruptToolCallsNoTurnRunning pins the between-turns guard. Imagine a
// control send with nothing draining. It would sit buffered and cancel the
// next turn's first tool call, and agent.TurnRequest.Control warns about this
// explicitly. So RunTurn clears the channel, and this must report false.
func TestInterruptToolCallsNoTurnRunning(t *testing.T) {
	ts := startTestServer(t)
	app, err := NewApp(testConfig(ts.URL), &strings.Builder{}, strings.NewReader(""),
		WithProvider(chakratest.NewStubProvider(chakratest.StubTurn{Text: "hi"})))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	if app.InterruptToolCalls() {
		t.Fatal("InterruptToolCalls must report false with no turn running")
	}
	if err := app.RunTurn(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if app.InterruptToolCalls() {
		t.Fatal("InterruptToolCalls must report false again once the turn has ended")
	}
}

// TestInterruptToolCallsCancelsCallAndTurnContinues is the wiring acceptance.
// App.RunTurn must drive agent.Runner.RunTurn with a live control channel, so
// a surface can cancel one in-flight tool call and still get an answer. Before
// this wiring the host called Runner.Run, which takes no control channel, and
// the only interrupt available was cancelling ctx and losing the whole turn.
//
// The per-call cancellation semantics themselves are covered at the agent
// layer (TestRunTurnControlCancelsOneCallTurnContinues and friends). This test
// asserts the host actually reaches them.
func TestInterruptToolCallsCancelsCallAndTurnContinues(t *testing.T) {
	release := make(chan struct{})
	defer close(release) // unblock the tool if the test fails before cancelling

	ts := blockingToolServer(t, release)
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{
			ID: "c1", Name: "block", Args: core.NewRawJSON(json.RawMessage(`{}`)),
		}}},
		chakratest.StubTurn{Text: "the tool was cancelled, so here is an answer without it"},
	)

	obs := &recordingObserver{}
	interrupted := make(chan bool, 1)
	// Fire the interrupt the moment the tool starts, so the call is provably
	// in flight rather than probably in flight. app is assigned below and read
	// through the closure; the hook cannot run before RunTurn, which is well
	// after NewApp returns.
	var app *App
	obs.hook = func(e agent.Event) {
		if e.Kind == agent.EventToolBegin {
			interrupted <- app.InterruptToolCalls()
		}
	}

	var out strings.Builder
	app, err := NewApp(testConfig(ts.URL), &out, strings.NewReader(""),
		WithProvider(stub), WithObserver(obs))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	done := make(chan error, 1)
	go func() { done <- app.RunTurn(context.Background(), "call the blocking tool") }()

	select {
	case ok := <-interrupted:
		if !ok {
			t.Fatal("InterruptToolCalls reported false while a tool call was in flight")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("tool never started")
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("turn must survive a cancelled tool call, got %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("turn did not finish after the interrupt; events so far: %v", obs.kinds())
	}

	kinds := obs.kinds()
	if !has(kinds, agent.EventToolCancelled) {
		t.Fatalf("expected EventToolCancelled, got %v", kinds)
	}

	// The model is told, and the turn ran on to a second step and answered.
	if n := len(stub.Requests()); n < 2 {
		t.Fatalf("turn stopped after the cancelled call: %d provider requests, want >= 2", n)
	}
	toolMsg := stub.Requests()[1].Messages[2]
	if toolMsg.Role != agent.RoleTool || !strings.Contains(strings.ToLower(toolMsg.Text), "cancel") {
		t.Fatalf("model-visible cancellation missing: %+v", toolMsg)
	}
}

// interruptDuring runs a turn whose first step makes calls, and runs at on
// each runner event. It returns the App, the recorder and the turn's result.
func interruptDuring(t *testing.T, calls []agent.ToolCall, at func(*App, agent.Event)) (*recordingObserver, <-chan error) {
	t.Helper()
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	ts := blockingToolServer(t, release)
	first := chakratest.StubTurn{Text: "no tools"}
	if len(calls) > 0 {
		first = chakratest.StubTurn{ToolCalls: calls}
	}
	obs := &recordingObserver{}
	var app *App
	obs.hook = func(e agent.Event) { at(app, e) }
	app, err := NewApp(testConfig(ts.URL), &strings.Builder{}, strings.NewReader(""),
		WithProvider(chakratest.NewStubProvider(first, chakratest.StubTurn{Text: "answer"})), WithObserver(obs))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	done := make(chan error, 1)
	go func() { done <- app.RunTurn(context.Background(), "go") }()
	return obs, done
}

func finishes(t *testing.T, obs *recordingObserver, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("the turn did not finish; events: %v", obs.kinds())
	}
}

func blockCall(id string) agent.ToolCall {
	return agent.ToolCall{ID: id, Name: "block", Args: core.NewRawJSON(json.RawMessage(`{}`))}
}

// The caller stops the whole turn on false, so a true here would leave the
// user unable to stop a long model reply.
func TestInterruptToolCallsIsFalseWhileTheModelReplies(t *testing.T) {
	got := make(chan bool, 1)
	obs, done := interruptDuring(t, nil, func(a *App, e agent.Event) {
		if e.Kind == agent.EventTurnBegin {
			got <- a.InterruptToolCalls()
		}
	})
	finishes(t, obs, done)
	if <-got {
		t.Error("InterruptToolCalls = true with no tool running")
	}
}

func TestInterruptCallsStopsTheNamedCallOnly(t *testing.T) {
	var mu sync.Mutex
	begun := 0
	var got [][]string
	obs, done := interruptDuring(t, []agent.ToolCall{blockCall("c1"), blockCall("c2")}, func(a *App, e agent.Event) {
		mu.Lock()
		defer mu.Unlock()
		switch e.Kind {
		case agent.EventToolBegin:
			if begun++; begun == 2 {
				got = append(got,
					a.InterruptCalls("another-turn", "c1"),
					a.InterruptCalls("", "c1", "gone"),
					a.InterruptCalls("", "c1"))
			}
		case agent.EventToolCancelled:
			if e.ToolCall.ID == "c1" {
				got = append(got, a.InterruptCalls(""))
			}
		}
	})
	finishes(t, obs, done)
	want := [][]string{nil, {"c1"}, nil, {"c2"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("stopped calls = %v, want %v: another turn's id, c1, c1 again, then every running call", got, want)
	}
	var order []string
	for _, e := range obs.runner {
		if e.Kind == agent.EventToolCancelled {
			order = append(order, e.ToolCall.ID)
		}
	}
	if !reflect.DeepEqual(order, []string{"c1", "c2"}) {
		t.Errorf("cancelled = %v, want c1 then c2", order)
	}
}
