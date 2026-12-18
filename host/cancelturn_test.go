package host

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
)

// waitExt offers a tool, wait, that signals started and then blocks until
// the turn is cancelled or the test closes release.
type waitExt struct {
	BaseExtension
	started chan struct{}
	release chan struct{}
}

func newWaitExt() waitExt {
	return waitExt{started: make(chan struct{}, 4), release: make(chan struct{})}
}

func (waitExt) Name() string { return "wait" }
func (e waitExt) Tools() (agent.ToolSource, error) {
	fs := agent.NewFuncSource()
	type in struct{}
	err := agent.AddFunc(fs, "wait", "", func(ctx context.Context, _ in) (string, error) {
		e.started <- struct{}{}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-e.release:
			return "released", nil
		}
	}, agent.ReadOnly())
	return fs, err
}

func waitCall() chakratest.StubTurn {
	return chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "w1", Name: "wait", Args: core.NewRawJSON(json.RawMessage(`{}`))}}}
}

func waitStarted(t *testing.T, ext waitExt) {
	t.Helper()
	select {
	case <-ext.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the wait tool never started")
	}
}

func submitAsync(app *App, input, id string) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := app.Submit(context.Background(), input, TurnOptions{ClientMessageID: id})
		done <- err
	}()
	return done
}

func turnErr(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("the turn never ended")
		return nil
	}
}

func TestCancelTurnEndsTheRunningTurn(t *testing.T) {
	ts := startTestServer(t)
	rec := &recordObserver{}
	ext := newWaitExt()
	stub := chakratest.NewStubProvider(waitCall(), chakratest.StubTurn{Text: "unused"}, chakratest.StubTurn{Text: "next"})
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(stub), WithExtension(ext), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	done := submitAsync(app, "slow job", "m1")
	waitStarted(t, ext)
	if !app.CancelTurn("m1") {
		t.Fatal("CancelTurn(m1) = false during turn m1")
	}
	if err := turnErr(t, done); !errors.Is(err, ErrTurnCancelled) {
		t.Fatalf("Submit returned %v, want ErrTurnCancelled", err)
	}
	if got := strings.Join(rec.turnEvents(), " | "); got != "user-input m1 m1 | turn-cancelled m1" {
		t.Errorf("turn events: %s", got)
	}

	// The cancelled turn is rolled back like a failed one.
	if err := app.RunTurn(context.Background(), "next"); err != nil {
		t.Fatal(err)
	}
	reqs := stub.Requests()
	for _, m := range reqs[len(reqs)-1].Messages {
		if m.Text == "slow job" {
			t.Error("the cancelled turn's message is still in history")
		}
	}
}

func TestALateCancelLeavesTheNextTurnAlone(t *testing.T) {
	ts := startTestServer(t)
	rec := &recordObserver{}
	ext := newWaitExt()
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "first"}, waitCall(), chakratest.StubTurn{Text: "second"})
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(stub), WithExtension(ext), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	if _, err := app.Submit(context.Background(), "one", TurnOptions{ClientMessageID: "m1"}); err != nil {
		t.Fatal(err)
	}
	done := submitAsync(app, "two", "m2")
	waitStarted(t, ext)
	if app.CancelTurn("m1") {
		t.Error("CancelTurn(m1) = true after m1 ended")
	}
	close(ext.release)
	if err := turnErr(t, done); err != nil {
		t.Fatalf("turn m2: %v", err)
	}
	if got := strings.Join(rec.turnEvents(), " | "); got != "user-input m1 m1 | turn-done m1 | user-input m2 m2 | turn-done m2" {
		t.Errorf("turn events: %s", got)
	}
}

func TestCancelTurnWithNoIDStopsWhateverRuns(t *testing.T) {
	ts := startTestServer(t)
	rec := &recordObserver{}
	ext := newWaitExt()
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""),
		WithProvider(chakratest.NewStubProvider(waitCall(), chakratest.StubTurn{Text: "unused"})), WithExtension(ext), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	done := submitAsync(app, "slow", "")
	waitStarted(t, ext)
	if !app.CancelTurn("") {
		t.Fatal(`CancelTurn("") = false during a turn`)
	}
	if err := turnErr(t, done); !errors.Is(err, ErrTurnCancelled) {
		t.Fatalf("Submit returned %v, want ErrTurnCancelled", err)
	}
	if !rec.has(HostTurnCancelled) || rec.has(HostTurnFailed) {
		t.Errorf("event kinds: %v", rec.kinds())
	}
}

func TestCancelTurnWithNothingRunningDoesNothing(t *testing.T) {
	ts := startTestServer(t)
	rec := &recordObserver{}
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""),
		WithProvider(chakratest.NewStubProvider()), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	if app.CancelTurn("") || app.CancelTurn("m1") {
		t.Error("CancelTurn = true with no turn running")
	}
	if rec.has(HostTurnCancelled) {
		t.Errorf("event kinds: %v", rec.kinds())
	}
}

func TestClosingTheAppStopsARunningTurn(t *testing.T) {
	ts := startTestServer(t)
	ext := newWaitExt()
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""),
		WithProvider(chakratest.NewStubProvider(waitCall(), chakratest.StubTurn{Text: "unused"})), WithExtension(ext))
	if err != nil {
		t.Fatal(err)
	}
	done := submitAsync(app, "slow", "m1")
	waitStarted(t, ext)
	app.Close()
	if err := turnErr(t, done); err == nil || errors.Is(err, ErrTurnCancelled) {
		t.Fatalf("Submit returned %v, want a failure that isn't a user cancel", err)
	}
}
