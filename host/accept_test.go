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
	"github.com/panyam/chakra/store"
)

// gatedProvider holds every model call until release closes.
type gatedProvider struct {
	*chakratest.StubProvider
	release chan struct{}
}

func (p gatedProvider) wait(ctx context.Context) error {
	select {
	case <-p.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p gatedProvider) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	if err := p.wait(ctx); err != nil {
		return nil, err
	}
	return p.StubProvider.Stream(ctx, req)
}

func (p gatedProvider) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	if err := p.wait(ctx); err != nil {
		return nil, err
	}
	return p.StubProvider.Generate(ctx, req)
}

func TestAcceptReturnsBeforeTheFirstModelCallEnds(t *testing.T) {
	ts := startTestServer(t)
	rec := &recordObserver{}
	prov := gatedProvider{chakratest.NewStubProvider(chakratest.StubTurn{Text: "hi"}), make(chan struct{})}
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(prov), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	res, err := app.Accept(context.Background(), "hello", TurnOptions{ClientMessageID: "m1"})
	if err != nil || res.Resent || res.Steered {
		t.Fatalf("Accept = %+v, %v; want a fresh turn", res, err)
	}
	if rec.has(HostTurnDone) {
		t.Fatal("the turn finished before its model call was released")
	}
	close(prov.release)
	if !eventually(func() bool { return rec.has(HostTurnDone) }) {
		t.Fatal("timed out waiting for " + "turn-done")
	}
	if got := strings.Join(rec.turnEvents(), " | "); got != "user-input m1 m1 | turn-done m1" {
		t.Errorf("turn events: %s", got)
	}
}

func TestAcceptOfTheSameMessageAgainIsAResend(t *testing.T) {
	ts := startTestServer(t)
	rec := &recordObserver{}
	prov := gatedProvider{chakratest.NewStubProvider(chakratest.StubTurn{Text: "hi"}, chakratest.StubTurn{Text: "unused"}), make(chan struct{})}
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(prov), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	if _, err := app.Accept(context.Background(), "hello", TurnOptions{ClientMessageID: "m1"}); err != nil {
		t.Fatal(err)
	}
	// While the first turn still waits on its model call.
	if res, err := app.Accept(context.Background(), "hello", TurnOptions{ClientMessageID: "m1"}); err != nil || !res.Resent {
		t.Fatalf("resend while running = %+v, %v; want Resent", res, err)
	}
	close(prov.release)
	if !eventually(func() bool { return rec.has(HostTurnDone) }) {
		t.Fatal("timed out waiting for " + "turn-done")
	}
	if res, err := app.Accept(context.Background(), "hello", TurnOptions{ClientMessageID: "m1"}); err != nil || !res.Resent {
		t.Fatalf("resend after the turn = %+v, %v; want Resent", res, err)
	}
	if n := len(prov.Requests()); n != 1 {
		t.Errorf("%d model calls, want 1", n)
	}
}

func TestAcceptRemembersTheMessageAfterAResume(t *testing.T) {
	ts := startTestServer(t)
	st := store.NewInMemoryRunStore()
	rec := &recordObserver{}
	first, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""),
		WithProvider(chakratest.NewStubProvider(chakratest.StubTurn{Text: "hi"})), WithRunStore(st), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.Accept(context.Background(), "hello", TurnOptions{ClientMessageID: "m1"}); err != nil {
		t.Fatal(err)
	}
	if !eventually(func() bool { return rec.has(HostTurnDone) }) {
		t.Fatal("timed out waiting for " + "turn-done")
	}
	runID := first.RunID()
	// Close waits for the background turn, which persists m1 as it ends.
	first.Close()

	stub := chakratest.NewStubProvider()
	second, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(stub), WithRunStore(st))
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if err := second.Resume(context.Background(), runID); err != nil {
		t.Fatal(err)
	}
	if res, err := second.Accept(context.Background(), "hello", TurnOptions{ClientMessageID: "m1"}); err != nil || !res.Resent {
		t.Fatalf("resend after resume = %+v, %v; want Resent", res, err)
	}
	if n := len(stub.Requests()); n != 0 {
		t.Errorf("%d model calls after resume, want 0", n)
	}
}

func TestAcceptRefusesTheSameIDWithOtherInputAtOnce(t *testing.T) {
	ts := startTestServer(t)
	prov := gatedProvider{chakratest.NewStubProvider(chakratest.StubTurn{Text: "hi"}), make(chan struct{})}
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(prov))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	defer close(prov.release)

	if _, err := app.Accept(context.Background(), "hello", TurnOptions{ClientMessageID: "m1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Accept(context.Background(), "goodbye", TurnOptions{ClientMessageID: "m1"}); !errors.Is(err, ErrClientMessageIDReused) {
		t.Fatalf("err = %v, want ErrClientMessageIDReused", err)
	}
}

func TestASecondAcceptSteersIntoTheFirstTurn(t *testing.T) {
	ts := startTestServer(t)
	rec := &recordObserver{}
	prov := gatedProvider{chakratest.NewStubProvider(chakratest.StubTurn{Text: "hi"}), make(chan struct{})}
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(prov), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	if _, err := app.Accept(context.Background(), "fix Sum", TurnOptions{ClientMessageID: "m1"}); err != nil {
		t.Fatal(err)
	}
	res, err := app.Accept(context.Background(), "and Mean", TurnOptions{ClientMessageID: "m2"})
	if err != nil || !res.Steered {
		t.Fatalf("second Accept = %+v, %v; want Steered", res, err)
	}
	close(prov.release)
	if !eventually(func() bool { return rec.has(HostTurnDone) }) {
		t.Fatal("timed out waiting for " + "turn-done")
	}
	reqs := prov.Requests()
	if len(reqs) != 1 {
		t.Fatalf("%d model calls, want 1", len(reqs))
	}
	var sawSteer bool
	for _, m := range reqs[0].Messages {
		sawSteer = sawSteer || (m.Role == agent.RoleUser && m.Text == "and Mean")
	}
	if !sawSteer {
		t.Error("the model call did not see the steer")
	}
}

func TestAcceptedTurnFailureReachesTheObservers(t *testing.T) {
	ts := startTestServer(t)
	rec := &recordObserver{}
	prov := gatedProvider{chakratest.NewStubProvider(chakratest.StubTurn{Text: "hi"}), make(chan struct{})}
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(prov), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	ctx, cancel := context.WithCancel(context.Background())
	if _, err := app.Accept(ctx, "hello", TurnOptions{ClientMessageID: "m1"}); err != nil {
		t.Fatal(err)
	}
	// The caller's request ends. The turn keeps running until CancelTurn.
	cancel()
	time.Sleep(20 * time.Millisecond)
	if rec.has(HostTurnCancelled) || rec.has(HostTurnFailed) {
		t.Fatal("ending the caller's context ended the turn")
	}
	if !app.CancelTurn("m1") {
		t.Fatal("CancelTurn found no running turn")
	}
	if !eventually(func() bool { return rec.has(HostTurnCancelled) }) {
		t.Fatal("timed out waiting for " + "turn-cancelled")
	}
}
