package web

import (
	"context"
	"encoding/json"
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
	"github.com/panyam/mcpkit/core"
)

// recObserver records the HostEvent kinds delivered to a local Observer, so a
// test can assert a web Watch client sees the same stream.
type recObserver struct {
	mu    sync.Mutex
	kinds []host.HostEventKind
}

func (r *recObserver) On(ev host.HostEvent) {
	r.mu.Lock()
	r.kinds = append(r.kinds, ev.Kind)
	r.mu.Unlock()
}

func (r *recObserver) snapshot() []host.HostEventKind {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]host.HostEventKind(nil), r.kinds...)
}

// watcher drives a Watch stream in the background and records frames, so a test
// can wait for a given kind and inspect payloads.
type watcher struct {
	mu     sync.Mutex
	frames []*webv1.Frame
	// ready closes when the server's ready frame, the first one, arrives.
	ready chan struct{}
}

// readyWait is how long a Watch may take to send its ready frame.
const readyWait = 5 * time.Second

func startWatch(t *testing.T, ctx context.Context, client webv1connect.HostServiceClient) *watcher {
	t.Helper()
	stream, err := client.Watch(ctx, connect.NewRequest(&webv1.WatchRequest{}))
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	return record(t, stream)
}

// record collects stream's frames in the background. It returns once the
// server's ready frame has arrived, so a Watch that never opens fails here
// with its own message rather than later in waitForKind (#419).
func record(t *testing.T, stream *connect.ServerStreamForClient[webv1.Frame]) *watcher {
	t.Helper()
	w := &watcher{ready: make(chan struct{})}
	go func() {
		first := true
		for stream.Receive() {
			f := stream.Msg()
			w.mu.Lock()
			w.frames = append(w.frames, f)
			w.mu.Unlock()
			if first {
				first = false
				close(w.ready)
			}
		}
	}()
	select {
	case <-w.ready:
	case <-time.After(readyWait):
		t.Fatalf("Watch returned, but its ready frame didn't arrive in %v (stream err: %v)", readyWait, stream.Err())
	}
	return w
}

func (w *watcher) kinds() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]string, len(w.frames))
	for i, f := range w.frames {
		out[i] = f.GetKind()
	}
	return out
}

// waitForKind polls the recorded frames until a frame of kind appears or the
// deadline passes. It returns the frame it found.
func (w *watcher) waitForKind(t *testing.T, kind string) *webv1.Frame {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		w.mu.Lock()
		for _, f := range w.frames {
			if f.GetKind() == kind {
				w.mu.Unlock()
				return f
			}
		}
		w.mu.Unlock()
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("no frame of kind %q arrived; the watch opened and then saw %v", kind, w.kinds())
	return nil
}

func contains(kinds []string, want string) bool {
	for _, k := range kinds {
		if k == want {
			return true
		}
	}
	return false
}

// TestBridge_WatchReplaysAndSubmitRunsTurn is the E3 acceptance. A Connect
// client Submits a turn, and the turn runs on the shared App. A later Watch
// client replays that turn's events from offset 0, then sees a subsequent turn
// live. The local Observer receives the same stream.
func TestBridge_WatchReplaysAndSubmitRunsTurn(t *testing.T) {
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{Text: "first", FinishReason: "stop"},
		chakratest.StubTurn{Text: "second", FinishReason: "stop"},
	)
	rec := &recObserver{}
	cfg := &host.Config{Model: host.ModelConfig{BaseURL: "http://stub", Model: "stub-model"}}
	app, err := host.NewApp(cfg, io.Discard, strings.NewReader(""),
		host.WithProvider(stub), host.WithObserver(rec))
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	defer app.Close()

	srv := httptest.NewServer(Handler(app))
	defer srv.Close()
	client := webv1connect.NewHostServiceClient(srv.Client(), srv.URL)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Turn 1 runs over the wire BEFORE any Watch client connects.
	if _, err := client.Submit(ctx, connect.NewRequest(&webv1.SubmitRequest{Input: "hi"})); err != nil {
		t.Fatalf("Submit#1: %v", err)
	}

	// A Watch attached now replays turn 1's events from offset 0.
	w := startWatch(t, ctx, client)
	w.waitForKind(t, string(host.HostTurnDone))

	// Turn 2 runs while Watch is live.
	if _, err := client.Submit(ctx, connect.NewRequest(&webv1.SubmitRequest{Input: "again"})); err != nil {
		t.Fatalf("Submit#2: %v", err)
	}

	// The Watch stream must show two finished turns (one replayed, one live).
	deadline := time.Now().Add(3 * time.Second)
	var doneCount int
	for time.Now().Before(deadline) {
		doneCount = 0
		for _, k := range w.kinds() {
			if k == string(host.HostTurnDone) {
				doneCount++
			}
		}
		if doneCount >= 2 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if doneCount < 2 {
		t.Fatalf("Watch saw %d turn-done frames, want >= 2 (replay + live); frames=%v", doneCount, w.kinds())
	}

	// The local Observer and the Watch client saw the same stream. Each kind in
	// the Observer's record also appears on the wire.
	for _, k := range rec.snapshot() {
		if !contains(w.kinds(), string(k)) {
			t.Fatalf("local Observer saw %q but Watch did not; watch=%v", k, w.kinds())
		}
	}

	// GetStatus is a trivial query over the wire.
	st, err := client.GetStatus(ctx, connect.NewRequest(&webv1.GetStatusRequest{}))
	if err != nil {
		t.Fatalf("GetStatus: %v", err)
	}
	if st.Msg.GetModelLabel() != "stub-model" {
		t.Fatalf("GetStatus model = %q, want stub-model", st.Msg.GetModelLabel())
	}
}

// TestBridge_RespondToAskWinsOverWire is the multi-surface ask acceptance. A
// turn gates a tool call in approval "ask" mode, and the local UI blocks. A
// RespondToAsk over the wire wins the ask, so the turn proceeds. The resolved
// frame names the web surface, and the local UI is cancelled.
func TestBridge_RespondToAskWinsOverWire(t *testing.T) {
	// Turn 1 emits a tool call (gated by approval ask); turn 2 finishes.
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "do_it"}}, FinishReason: "tool_calls"},
		chakratest.StubTurn{Text: "done", FinishReason: "stop"},
	)

	// The local elicitation UI blocks forever, so only a remote responder can win.
	localCancelled := make(chan struct{})
	blockingUI := func(ctx context.Context, _ core.ElicitationRequest) (core.ElicitationResult, error) {
		<-ctx.Done()
		close(localCancelled)
		return core.ElicitationResult{}, ctx.Err()
	}

	cfg := &host.Config{
		Model:    host.ModelConfig{BaseURL: "http://stub", Model: "stub-model"},
		Approval: &host.ApprovalConfig{Mode: "ask"},
	}
	app, err := host.NewApp(cfg, io.Discard, strings.NewReader(""),
		host.WithProvider(stub), host.WithElicitationUI(blockingUI))
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	defer app.Close()

	srv := httptest.NewServer(Handler(app))
	defer srv.Close()
	client := webv1connect.NewHostServiceClient(srv.Client(), srv.URL)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	w := startWatch(t, ctx, client)

	// Submit runs on its own goroutine because it blocks until the ask resolves.
	submitErr := make(chan error, 1)
	go func() {
		_, err := client.Submit(ctx, connect.NewRequest(&webv1.SubmitRequest{Input: "please act"}))
		submitErr <- err
	}()

	// The ask broadcasts as an elicit-request frame carrying the AskID.
	frame := w.waitForKind(t, string(host.HostElicitRequest))
	var reqEv host.HostEvent
	if err := json.Unmarshal(frame.GetPayload(), &reqEv); err != nil {
		t.Fatalf("decode elicit-request frame: %v", err)
	}
	if reqEv.AskID == 0 {
		t.Fatalf("elicit-request frame carried no AskID: %s", frame.GetPayload())
	}

	// The web surface answers first (confirm=true), winning the ask.
	result, _ := json.Marshal(core.ElicitationResult{Action: "accept", Content: map[string]any{"confirm": true}})
	if _, err := client.RespondToAsk(ctx, connect.NewRequest(&webv1.RespondToAskRequest{
		AskId:  reqEv.AskID,
		Result: result,
		By:     "web",
	})); err != nil {
		t.Fatalf("RespondToAsk: %v", err)
	}

	// The resolved frame names the winning surface.
	resolved := w.waitForKind(t, string(host.HostElicitResolved))
	var resEv host.HostEvent
	if err := json.Unmarshal(resolved.GetPayload(), &resEv); err != nil {
		t.Fatalf("decode elicit-resolved frame: %v", err)
	}
	if resEv.By != "web" {
		t.Fatalf("ask resolved By = %q, want web", resEv.By)
	}

	// The local UI, still blocking, is cancelled because the web surface won.
	select {
	case <-localCancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("local elicitation UI was not cancelled after the web surface won")
	}

	// The turn completes now that the ask is answered.
	select {
	case err := <-submitErr:
		if err != nil {
			t.Fatalf("Submit after ask: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Submit did not finish after the ask was answered")
	}
}
