package server

import (
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/server/gen/go/chakra/web/v1/webv1connect"
)

// holdProvider holds each model call until the test releases it or the
// turn is cancelled.
type holdProvider struct {
	*chakratest.StubProvider
	started chan struct{}
	release chan struct{}
}

func newHoldProvider(turns ...chakratest.StubTurn) *holdProvider {
	return &holdProvider{
		StubProvider: chakratest.NewStubProvider(turns...),
		started:      make(chan struct{}, 8),
		release:      make(chan struct{}),
	}
}

func (p *holdProvider) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	p.started <- struct{}{}
	select {
	case <-p.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return p.StubProvider.Stream(ctx, req)
}

func (p *holdProvider) waitStarted(t *testing.T) {
	t.Helper()
	select {
	case <-p.started:
	case <-time.After(5 * time.Second):
		t.Fatal("no model call started")
	}
}

// turnLog records the kind and TurnID of each turn event.
type turnLog struct {
	mu   sync.Mutex
	evs  []string
	ends chan struct{}
}

func newTurnLog() *turnLog { return &turnLog{ends: make(chan struct{}, 8)} }

func (l *turnLog) On(ev host.HostEvent) {
	switch ev.Kind {
	case host.HostUserInput, host.HostTurnDone, host.HostTurnFailed, host.HostTurnCancelled:
	default:
		return
	}
	l.mu.Lock()
	l.evs = append(l.evs, strings.TrimSpace(string(ev.Kind)+" "+ev.TurnID))
	l.mu.Unlock()
	if ev.Kind != host.HostUserInput {
		l.ends <- struct{}{}
	}
}

func (l *turnLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.evs, " | ")
}

func (l *turnLog) waitEnd(t *testing.T) {
	t.Helper()
	select {
	case <-l.ends:
	case <-time.After(5 * time.Second):
		t.Fatalf("no turn ended; events: %s", l)
	}
}

func newTurnServer(t *testing.T, prov agent.Provider) (webv1connect.HostServiceClient, *turnLog) {
	t.Helper()
	log := newTurnLog()
	cfg := &host.Config{Model: host.ModelConfig{BaseURL: "http://stub", Model: "stub-model"}}
	app, err := host.NewApp(cfg, io.Discard, strings.NewReader(""), host.WithProvider(prov), host.WithObserver(log))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(Handler(app))
	// Closing the App first cancels a held turn, so srv.Close never waits on
	// its Submit.
	t.Cleanup(func() {
		app.Close()
		srv.Close()
	})
	return webv1connect.NewHostServiceClient(srv.Client(), srv.URL), log
}

func TestATurnOutlivesADroppedSubmit(t *testing.T) {
	prov := newHoldProvider(chakratest.StubTurn{Text: "done"})
	client, log := newTurnServer(t, prov)

	reqCtx, drop := context.WithCancel(context.Background())
	sent := make(chan error, 1)
	go func() {
		_, err := client.Submit(reqCtx, connect.NewRequest(&webv1.SubmitRequest{Input: "long job"}))
		sent <- err
	}()
	prov.waitStarted(t)
	drop()
	if err := <-sent; err == nil {
		t.Fatal("the dropped Submit returned no error")
	}
	close(prov.release)
	log.waitEnd(t)
	if got := log.String(); !strings.Contains(got, "turn-done") || strings.Contains(got, "turn-failed") {
		t.Errorf("events after the dropped Submit: %s, want the turn to finish", got)
	}
}

func submitRPC(client webv1connect.HostServiceClient, input, id string) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := client.Submit(context.Background(), connect.NewRequest(&webv1.SubmitRequest{Input: input, ClientMessageId: id}))
		done <- err
	}()
	return done
}

func waitErr(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("Submit never returned")
		return nil
	}
}

func TestCancelStopsTheTurnAndWatchSaysSo(t *testing.T) {
	prov := newHoldProvider(chakratest.StubTurn{Text: "unused"})
	client, _ := newTurnServer(t, prov)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	watch, err := client.Watch(ctx, connect.NewRequest(&webv1.WatchRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Close()

	done := submitRPC(client, "long job", "m1")
	prov.waitStarted(t)
	resp, err := client.Cancel(ctx, connect.NewRequest(&webv1.CancelRequest{TurnId: "m1"}))
	if err != nil || !resp.Msg.GetCancelled() {
		t.Fatalf("Cancel: %v, %v", resp, err)
	}
	if err := waitErr(t, done); connect.CodeOf(err) != connect.CodeCanceled {
		t.Errorf("Submit: %v, want Canceled", err)
	}
	for watch.Receive() {
		f := watch.Msg()
		if f.GetKind() == string(host.HostTurnFailed) {
			t.Fatalf("Watch sent turn-failed: %s", f.GetPayload())
		}
		if f.GetKind() == string(host.HostTurnCancelled) {
			if !strings.Contains(string(f.GetPayload()), `"TurnID":"m1"`) {
				t.Errorf("turn-cancelled payload: %s", f.GetPayload())
			}
			return
		}
	}
	t.Fatalf("Watch ended without turn-cancelled: %v", watch.Err())
}

func TestCancellingAFinishedTurnLeavesTheNextOneRunning(t *testing.T) {
	prov := newHoldProvider(chakratest.StubTurn{Text: "one"}, chakratest.StubTurn{Text: "two"})
	client, log := newTurnServer(t, prov)
	ctx := context.Background()

	first := submitRPC(client, "one", "m1")
	prov.waitStarted(t)
	prov.release <- struct{}{}
	if err := waitErr(t, first); err != nil {
		t.Fatal(err)
	}
	second := submitRPC(client, "two", "m2")
	prov.waitStarted(t)
	resp, err := client.Cancel(ctx, connect.NewRequest(&webv1.CancelRequest{TurnId: "m1"}))
	if err != nil || resp.Msg.GetCancelled() {
		t.Fatalf("Cancel(m1) during m2: %v, %v", resp, err)
	}
	close(prov.release)
	if err := waitErr(t, second); err != nil {
		t.Fatalf("turn m2: %v", err)
	}
	if got := log.String(); got != "user-input m1 | turn-done m1 | user-input m2 | turn-done m2" {
		t.Errorf("events: %s", got)
	}
}

func TestCancelWithNothingRunningSucceeds(t *testing.T) {
	client, log := newTurnServer(t, newHoldProvider())
	resp, err := client.Cancel(context.Background(), connect.NewRequest(&webv1.CancelRequest{}))
	if err != nil || resp.Msg.GetCancelled() {
		t.Fatalf("Cancel with nothing running: %v, %v", resp, err)
	}
	if got := log.String(); got != "" {
		t.Errorf("events: %s", got)
	}
}

func TestAResentSubmitRunsOneTurn(t *testing.T) {
	prov := newHoldProvider(chakratest.StubTurn{Text: "done"}, chakratest.StubTurn{Text: "extra"})
	client, log := newTurnServer(t, prov)

	first := submitRPC(client, "job", "m1")
	prov.waitStarted(t)
	resend := submitRPC(client, "job", "m1")
	close(prov.release)
	for _, done := range []<-chan error{first, resend} {
		if err := waitErr(t, done); err != nil {
			t.Fatal(err)
		}
	}
	if got := log.String(); got != "user-input m1 | turn-done m1" {
		t.Errorf("events: %s", got)
	}
	_, err := client.Submit(context.Background(), connect.NewRequest(&webv1.SubmitRequest{Input: "other", ClientMessageId: "m1"}))
	if connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Errorf("m1 with other input: %v, want AlreadyExists", err)
	}
}

func TestGetStatusListsTheTurnFeatures(t *testing.T) {
	client, _ := newTurnServer(t, newHoldProvider())
	resp, err := client.GetStatus(context.Background(), connect.NewRequest(&webv1.GetStatusRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(resp.Msg.GetFeatures(), ","); got != "client-message-id,cancel,interrupt-tool-calls,list-commands,complete-command,list-events,get-tool-result,update-session" {
		t.Errorf("features = %q", got)
	}
}

// A server shutting down cancels every request and waits for the handlers.
// Submit has to return then, while its turn runs on until the App closes.
func TestSubmitReturnsWhenItsRequestEnds(t *testing.T) {
	prov := newHoldProvider(chakratest.StubTurn{Text: "done"})
	log := newTurnLog()
	cfg := &host.Config{Model: host.ModelConfig{BaseURL: "http://stub", Model: "stub-model"}}
	app, err := host.NewApp(cfg, io.Discard, strings.NewReader(""), host.WithProvider(prov), host.WithObserver(log))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	svc := NewHostService(app)

	reqCtx, end := context.WithCancel(context.Background())
	returned := make(chan error, 1)
	go func() {
		_, err := svc.Submit(reqCtx, connect.NewRequest(&webv1.SubmitRequest{Input: "long job"}))
		returned <- err
	}()
	prov.waitStarted(t)
	end()
	select {
	case err := <-returned:
		if connect.CodeOf(err) != connect.CodeCanceled {
			t.Errorf("Submit after its request ended: %v, want Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Submit still blocked after its request ended")
	}
	close(prov.release)
	log.waitEnd(t)
	if got := log.String(); !strings.Contains(got, "turn-done") {
		t.Errorf("events: %s, want the turn to finish", got)
	}
}
