package host

import (
	"context"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/store"
	gocurrent "github.com/panyam/gocurrent"
)

// TestEventLog_BoundedEvicts pins the bounded-log semantics behind
// Config.MaxEventLogRetention. Past the retention window the oldest entries
// evict. Len keeps counting the absolute offset space. ReadFrom(0) degrades
// to the retained suffix, and it never panics or renumbers.
func TestEventLog_BoundedEvicts(t *testing.T) {
	a := &App{events: &eventSpine{log: gocurrent.NewBoundedQueue[HostEvent](3)}}
	for i := 0; i < 5; i++ {
		a.emit(HostEvent{Kind: HostSessionWarn, Err: strconv.Itoa(i)})
	}
	if got := a.events.log.Len(); got != 5 {
		t.Fatalf("Len = %d, want 5 (absolute offset space keeps counting past eviction)", got)
	}
	evs, _ := a.events.log.ReadFrom(0)
	got := make([]string, len(evs))
	for i := range evs {
		got[i] = evs[i].Err
	}
	if want := []string{"2", "3", "4"}; !equalStrings(got, want) {
		t.Fatalf("retained window = %v, want %v (oldest evicted)", got, want)
	}
}

// TestSubscribe_ReplayThenLive is the E3 async-seam acceptance. A consumer
// attaches after events were emitted. It replays them from offset 0 and then
// receives live events until ctx is cancelled. A web Watch RPC drains this
// stream onto the wire.
func TestSubscribe_ReplayThenLive(t *testing.T) {
	a := &App{events: &eventSpine{log: gocurrent.NewQueue[HostEvent]()}}
	a.emit(HostEvent{Kind: HostSessionWarn, Err: "0"})
	a.emit(HostEvent{Kind: HostSessionWarn, Err: "1"})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := a.Subscribe(ctx)

	// Backlog replays from offset 0.
	if got := recvErr(t, ch); got != "0" {
		t.Fatalf("replay[0] = %q, want %q", got, "0")
	}
	if got := recvErr(t, ch); got != "1" {
		t.Fatalf("replay[1] = %q, want %q", got, "1")
	}

	// A live event after Subscribe is delivered too.
	a.emit(HostEvent{Kind: HostSessionWarn, Err: "2"})
	if got := recvErr(t, ch); got != "2" {
		t.Fatalf("live = %q, want %q", got, "2")
	}

	// Cancelling ctx closes the channel and stops the drain goroutine.
	cancel()
	select {
	case _, ok := <-ch:
		if ok {
			// One buffered event may drain before close; read until closed.
			select {
			case _, ok := <-ch:
				if ok {
					t.Fatal("channel not closed after ctx cancel")
				}
			case <-time.After(time.Second):
				t.Fatal("channel not closed after ctx cancel")
			}
		}
	case <-time.After(time.Second):
		t.Fatal("channel not closed after ctx cancel")
	}
}

// TestSubscribe_LocalObserverAndSubscriberSeeSameStream pins that Subscribe is a
// faithful second view of the one substrate. A synchronous local Observer and
// an async Subscribe consumer receive the identical event sequence. So a TUI
// (Observer) and a browser (Subscribe) on one App see the same turns.
func TestSubscribe_LocalObserverAndSubscriberSeeSameStream(t *testing.T) {
	rec := &recordObserver{}
	a := &App{events: &eventSpine{log: gocurrent.NewQueue[HostEvent](), observers: []Observer{rec}}}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := a.Subscribe(ctx)

	want := []HostEventKind{HostRunnerEvent, HostTurnDone, HostSessionWarn}
	for _, k := range want {
		a.emit(HostEvent{Kind: k})
	}

	for i, k := range want {
		select {
		case ev := <-ch:
			if ev.Kind != k {
				t.Fatalf("subscriber[%d] = %q, want %q", i, ev.Kind, k)
			}
		case <-time.After(time.Second):
			t.Fatalf("subscriber timed out at %d", i)
		}
	}
	if got := rec.kinds(); len(got) != len(want) {
		t.Fatalf("observer saw %d events, want %d", len(got), len(want))
	}
}

// TestSubscribe_NoStoreReplaysRetainedWindow is acceptance (c). Without a
// RunStore, Subscribe replays the current retained window and then follows
// live. With a bounded log the window is the un-evicted suffix.
func TestSubscribe_NoStoreReplaysRetainedWindow(t *testing.T) {
	a := &App{events: &eventSpine{log: gocurrent.NewBoundedQueue[HostEvent](2)}}
	a.emit(HostEvent{Kind: HostSessionWarn, Err: "0"}) // evicted before Subscribe
	a.emit(HostEvent{Kind: HostSessionWarn, Err: "1"})
	a.emit(HostEvent{Kind: HostSessionWarn, Err: "2"})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := a.Subscribe(ctx)

	if got := recvErr(t, ch); got != "1" {
		t.Fatalf("first replayed = %q, want %q (0 evicted)", got, "1")
	}
	if got := recvErr(t, ch); got != "2" {
		t.Fatalf("second replayed = %q, want %q", got, "2")
	}
	a.emit(HostEvent{Kind: HostSessionWarn, Err: "3"}) // live
	if got := recvErr(t, ch); got != "3" {
		t.Fatalf("live = %q, want %q", got, "3")
	}
}

// TestSubscribe_DeepReplayAfterEviction is the headline acceptance (b). With a
// small retention, the early turns evict from the in-memory Queue. A
// subscriber that attaches afterward still replays the FULL conversation, with
// no duplicated and no missing turn. Replay stitches deep history from the
// RunStore with the live tail. The test also exercises the NewApp
// bounded-queue wiring.
func TestSubscribe_DeepReplayAfterEviction(t *testing.T) {
	ctx := context.Background()
	ts := startTestServer(t)
	st := store.NewInMemoryRunStore()
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{Text: "t1"},
		chakratest.StubTurn{Text: "t2"},
		chakratest.StubTurn{Text: "t3"},
	)
	cfg := testConfig(ts.URL)
	cfg.MaxEventLogRetention = 4 // small enough that the first turns evict
	app, err := NewApp(cfg, io.Discard, strings.NewReader(""), WithProvider(stub), WithRunStore(st))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)

	for _, in := range []string{"a", "b", "c"} {
		if err := app.RunTurn(ctx, in); err != nil {
			t.Fatal(err)
		}
	}

	// Eviction really happened: the log counted more than the window, and the
	// retained window is capped, so the early turns are gone from the Queue.
	if n := app.events.log.Len(); n <= 4 {
		t.Fatalf("expected the log to exceed the retention window, Len = %d", n)
	}
	if evs, _ := app.events.log.ReadFrom(0); len(evs) > 4 {
		t.Fatalf("retained window = %d entries, want <= 4 (evicting)", len(evs))
	}

	subCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	ch := app.Subscribe(subCtx)

	text, turnEnds := collectReplay(t, ch, 3)
	if turnEnds != 3 {
		t.Fatalf("replayed %d turn-ends, want 3 (no missing turn)", turnEnds)
	}
	if text != "t1t2t3" {
		t.Fatalf("replayed text deltas = %q, want %q (in order, no dup, no gap)", text, "t1t2t3")
	}
}

// TestPersistedOffsetAdvancesAtTurnEnd is acceptance (d). persistedOffset is
// zero before any persisted turn. It advances once the turn's events are in
// the RunStore, and it never exceeds the event log's length.
func TestPersistedOffsetAdvancesAtTurnEnd(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "answer"})
	ts := startTestServer(t)
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(stub), WithRunStore(st))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)

	if got := app.events.persisted.Load(); got != 0 {
		t.Fatalf("persistedOffset before any turn = %d, want 0", got)
	}
	if err := app.RunTurn(ctx, "hi"); err != nil {
		t.Fatal(err)
	}
	off := app.events.persisted.Load()
	if off == 0 {
		t.Fatal("persistedOffset did not advance after a persisted turn")
	}
	if n := int64(app.events.log.Len()); off > n {
		t.Fatalf("persistedOffset = %d exceeds event log length %d", off, n)
	}
}

// collectReplay drains the subscription, tallying replayed text deltas and
// turn-ends, until wantTurnEnds turn-ends are seen or a timeout fires. Only
// runner events matter here; the non-runner tail (HostTurnDone) is ignored.
func collectReplay(t *testing.T, ch <-chan HostEvent, wantTurnEnds int) (text string, turnEnds int) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for turnEnds < wantTurnEnds {
		select {
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if ev.Kind != HostRunnerEvent {
				continue
			}
			switch ev.RunnerEvent.Kind {
			case agent.EventTextDelta:
				text += ev.RunnerEvent.Text
			case agent.EventTurnEnd:
				turnEnds++
			}
		case <-deadline:
			t.Fatalf("timed out draining subscription: text=%q turnEnds=%d", text, turnEnds)
		}
	}
	return
}

func recvErr(t *testing.T, ch <-chan HostEvent) string {
	t.Helper()
	select {
	case ev := <-ch:
		return ev.Err
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for a subscription event")
		return ""
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A surface that attaches while a turn waits on the model gets its replay at
// once. Subscribe used to take the turn lock, so it waited for the whole turn.
func TestSubscribe_DuringATurnReplaysWithoutWaiting(t *testing.T) {
	ts := startTestServer(t)
	st := store.NewInMemoryRunStore()
	prov := gatedProvider{chakratest.NewStubProvider(chakratest.StubTurn{Text: "hi"}), make(chan struct{})}
	rec := &recordObserver{}
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(prov), WithRunStore(st), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)

	done := make(chan error, 1)
	go func() { done <- app.RunTurn(context.Background(), "hello") }()
	t.Cleanup(func() { close(prov.release); <-done })
	deadline := time.Now().Add(2 * time.Second)
	for !rec.has(HostUserInput) {
		if time.Now().After(deadline) {
			t.Fatal("the turn never started")
		}
		time.Sleep(5 * time.Millisecond)
	}

	subCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sawInput := make(chan struct{})
	go func() {
		for ev := range app.Subscribe(subCtx) {
			if ev.Kind == HostUserInput {
				close(sawInput)
				return
			}
		}
	}()
	select {
	case <-sawInput:
	case <-time.After(time.Second):
		t.Fatal("Subscribe waited for the running turn to finish")
	}
}
