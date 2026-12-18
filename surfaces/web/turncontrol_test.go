package web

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
	webv1 "github.com/panyam/chakra/surfaces/web/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/surfaces/web/gen/go/chakra/web/v1/webv1connect"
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
	t.Cleanup(func() {
		srv.Close()
		app.Close()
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
