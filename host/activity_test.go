package host

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
)

// An observer reads the activity as each event arrives, which is when a
// client that lists sessions on an event would read it too.
func TestActivityFollowsATurnThroughItsApproval(t *testing.T) {
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "do_it"}}, FinishReason: "tool_calls"},
		chakratest.StubTurn{Text: "done", FinishReason: "stop"},
	)
	var app *App
	at := map[HostEventKind]Activity{}
	asked := make(chan int, 1)
	watch := observerFunc(func(ev HostEvent) {
		if app == nil {
			return
		}
		if _, ok := at[ev.Kind]; !ok {
			at[ev.Kind] = app.Activity()
		}
	})
	ui := func(ctx context.Context, _ core.ElicitationRequest) (core.ElicitationResult, error) {
		asked <- 1
		<-ctx.Done()
		return core.ElicitationResult{}, ctx.Err()
	}
	app, err := NewApp(&Config{Model: ModelConfig{BaseURL: "http://stub", Model: "m"}, Approval: &ApprovalConfig{Mode: "ask"}},
		io.Discard, strings.NewReader(""), WithProvider(stub), WithElicitationUI(ui), WithObserver(watch))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if got := app.Activity(); got != ActivityIdle {
		t.Fatalf("before any turn: %q", got)
	}

	done := make(chan error, 1)
	go func() { done <- app.RunTurn(context.Background(), "go") }()
	select {
	case <-asked:
	case <-time.After(5 * time.Second):
		t.Fatal("the turn never asked")
	}
	if got := app.Activity(); got != ActivityWaiting {
		t.Errorf("while it asks: %q, want waiting", got)
	}
	if err := app.RespondToAsk(waitAskOffset(t, app), core.ElicitationResult{Action: "accept", Content: map[string]any{"confirm": true}}, "test"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := app.Activity(); got != ActivityIdle {
		t.Errorf("after the turn: %q", got)
	}
	want := map[HostEventKind]Activity{HostUserInput: ActivityRunning, HostElicitRequest: ActivityWaiting, HostElicitResolved: ActivityRunning}
	for k, w := range want {
		if at[k] != w {
			t.Errorf("at %s: %q, want %q", k, at[k], w)
		}
	}
}

func TestActivityIsIdleAfterACancelledAsk(t *testing.T) {
	a := newAskApp()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := a.barrierElicit(func(ctx context.Context, _ core.ElicitationRequest) (core.ElicitationResult, error) {
			<-ctx.Done()
			return core.ElicitationResult{}, ctx.Err()
		})(ctx, core.ElicitationRequest{Message: "approve?"})
		done <- err
	}()
	waitAskOffset(t, a)
	if got := a.Activity(); got != ActivityWaiting {
		t.Errorf("while it asks: %q, want waiting", got)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if got := a.Activity(); got != ActivityIdle {
		t.Errorf("after the cancel: %q, want idle", got)
	}
}

type observerFunc func(HostEvent)

func (f observerFunc) On(ev HostEvent) { f(ev) }
