package host

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/store"
)

func TestCursorRoundTrip(t *testing.T) {
	for _, c := range []cursor{
		{run: "r1", seq: 0},
		{run: "r1", seq: 7},
		{run: "r1", seq: 7, epoch: "ab12", k: 3},
		{run: "", seq: 1},
		{run: "user:42:chat", seq: 5},
		{run: "user:42:chat", seq: 5, epoch: "ff00", k: 1},
	} {
		got, err := parseCursor(c.String())
		if err != nil || got != c {
			t.Fatalf("parseCursor(%q) = %+v, %v; want %+v", c.String(), got, err, c)
		}
	}
	for _, bad := range []string{"", "r1", "x:r1", "-1:r1", "1.ab:r1", "1.ab.0:r1", "1..2:r1"} {
		if _, err := parseCursor(bad); !errors.Is(err, ErrCursorExpired) {
			t.Fatalf("parseCursor(%q) error = %v, want ErrCursorExpired", bad, err)
		}
	}
}

// drain reads ch until it has seen n events of kind, or fails after a
// timeout.
func drain(t *testing.T, ch <-chan HostEvent, kind HostEventKind, n int) []HostEvent {
	t.Helper()
	var got []HostEvent
	deadline := time.After(3 * time.Second)
	for seen := 0; seen < n; {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("subscription closed after %d events", len(got))
			}
			got = append(got, ev)
			if ev.Kind == kind {
				seen++
			}
		case <-deadline:
			t.Fatalf("timed out with %d of %d %s events: %v", seen, n, kind, cursorsOf(got))
		}
	}
	return got
}

func cursorsOf(evs []HostEvent) []string {
	out := make([]string, len(evs))
	for i, ev := range evs {
		out[i] = ev.Cursor + " " + eventSig(ev)
	}
	return out
}

// A client drops partway through a turn and reconnects to the same process.
// It gets exactly the events after its cursor, ephemeral ones included, and
// then the next turn live.
func TestSubscribeFrom_ResumesInProcessWithNoGapOrDuplicate(t *testing.T) {
	ctx := context.Background()
	ts := startTestServer(t)
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "t1"}, chakratest.StubTurn{Text: "t2"})
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(stub), WithRunStore(store.NewInMemoryRunStore()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	if err := app.RunTurn(ctx, "a"); err != nil {
		t.Fatal(err)
	}

	subCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	all := drain(t, app.Subscribe(subCtx), HostTurnDone, 1)
	var mid int
	for i, ev := range all {
		if ev.Kind == HostRunnerEvent && ev.RunnerEvent.Text == "t1" {
			mid = i
		}
	}
	if mid == 0 {
		t.Fatalf("no text delta in %v", cursorsOf(all))
	}
	for i, ev := range all {
		if ev.Cursor == "" {
			t.Fatalf("event %d has no cursor: %v", i, cursorsOf(all))
		}
		if i > 0 && ev.Cursor == all[i-1].Cursor {
			t.Fatalf("events %d and %d share cursor %s", i-1, i, ev.Cursor)
		}
	}

	resumed, err := app.SubscribeFrom(subCtx, all[mid].Cursor)
	if err != nil {
		t.Fatal(err)
	}
	got := drain(t, resumed, HostTurnDone, 1)
	if want := cursorsOf(all[mid+1:]); !slices.Equal(cursorsOf(got), want) {
		t.Fatalf("resume after %s\n got %v\nwant %v", all[mid].Cursor, cursorsOf(got), want)
	}
	if err := app.RunTurn(ctx, "b"); err != nil {
		t.Fatal(err)
	}
	live := drain(t, resumed, HostTurnDone, 1)
	if live[0].Kind != HostUserInput || live[0].Message != "b" {
		t.Fatalf("first live event after the replay = %s, want the next turn's input", eventSig(live[0]))
	}
}

// A client saw the first turn end, then the host restarted. Resuming from
// that cursor gives the second turn's persisted events with the cursors the
// client would have seen live.
func TestSubscribeFrom_ResumesAfterRestart(t *testing.T) {
	ctx := context.Background()
	ts := startTestServer(t)
	st := store.NewInMemoryRunStore()
	rec := &recordObserver{}
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "t1"}, chakratest.StubTurn{Text: "t2"})
	first, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(stub), WithRunStore(st), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []string{"a", "b"} {
		if err := first.RunTurn(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	runID := first.RunID()
	first.Close()
	rec.mu.Lock()
	live := slices.Clone(rec.evs)
	rec.mu.Unlock()

	var turnDone, ephemeral int
	for i, ev := range live {
		if ev.Kind == HostTurnDone && turnDone == 0 {
			turnDone = i
		}
		if ev.Kind == HostSessionChanged {
			ephemeral = i
		}
	}
	var wantAfter []string
	for _, ev := range live[turnDone+1:] {
		if s := persistedSigs([]HostEvent{ev}); len(s) > 0 {
			wantAfter = append(wantAfter, ev.Cursor+" "+s[0])
		}
	}

	second, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(chakratest.NewStubProvider()), WithRunStore(st))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(second.Close)
	if err := second.AttachRun(ctx, runID); err != nil {
		t.Fatal(err)
	}
	subCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	ch, err := second.SubscribeFrom(subCtx, live[turnDone].Cursor)
	if err != nil {
		t.Fatal(err)
	}
	if got := cursorsOf(drain(t, ch, HostTurnDone, 1)); !slices.Equal(got, wantAfter) {
		t.Fatalf("resume after restart from %s\n got %v\nwant %v", live[turnDone].Cursor, got, wantAfter)
	}

	// The session-changed event was ephemeral, so it is gone after the
	// restart. Resuming from it starts after the stored event before it.
	ch, err = second.SubscribeFrom(subCtx, live[ephemeral].Cursor)
	if err != nil {
		t.Fatal(err)
	}
	got := drain(t, ch, HostTurnDone, 2)
	if got[0].Kind != HostRunnerEvent {
		t.Fatalf("resume from the ephemeral %s began with %s, want the first turn's runner events", live[ephemeral].Cursor, eventSig(got[0]))
	}
}

func TestSubscribeFrom_CursorItCannotResumeIsExpired(t *testing.T) {
	ctx := context.Background()
	ts := startTestServer(t)
	rec := &recordObserver{}
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "t1"})
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(stub), WithRunStore(store.NewInMemoryRunStore()), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	if err := app.RunTurn(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	runID := app.RunID()
	rec.mu.Lock()
	seen := rec.evs[len(rec.evs)-1].Cursor
	rec.mu.Unlock()

	for _, c := range []string{"1:other-run", "999:" + runID, "garbage"} {
		if _, err := app.SubscribeFrom(ctx, c); !errors.Is(err, ErrCursorExpired) {
			t.Fatalf("SubscribeFrom(%q) error = %v, want ErrCursorExpired", c, err)
		}
	}
	if _, err := app.Fork(ctx, "", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := app.SubscribeFrom(ctx, seen); !errors.Is(err, ErrCursorExpired) {
		t.Fatalf("SubscribeFrom(%q) after a fork error = %v, want ErrCursorExpired", seen, err)
	}
}

// A client resumes in the middle of a turn, after a restart. The first event
// it gets says where the turn began, and a subscription from there replays
// the whole turn from its input. Live and replayed events agree on it.
func TestSubscribeFrom_MidTurnEventsCarryTheTurnStart(t *testing.T) {
	ctx := context.Background()
	ts := startTestServer(t)
	st := store.NewInMemoryRunStore()
	rec := &recordObserver{}
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "t1"}, chakratest.StubTurn{Text: "t2"})
	first, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(stub), WithRunStore(st), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []string{"a", "b"} {
		if err := first.RunTurn(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	runID := first.RunID()
	first.Close()
	rec.mu.Lock()
	live := slices.Clone(rec.evs)
	rec.mu.Unlock()

	// The second turn's text delta is mid-turn.
	mid := -1
	for i, ev := range live {
		if ev.Kind == HostRunnerEvent && ev.RunnerEvent.Text == "t2" {
			mid = i
		}
		if ev.Kind == HostUserInput && ev.TurnStart == "" {
			t.Fatalf("live user input %d has no TurnStart", i)
		}
	}
	if mid < 0 || live[mid].TurnStart == "" {
		t.Fatalf("live mid-turn event = %+v, want a TurnStart", live[mid])
	}

	second, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(chakratest.NewStubProvider()), WithRunStore(st))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(second.Close)
	if err := second.AttachRun(ctx, runID); err != nil {
		t.Fatal(err)
	}
	subCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	ch, err := second.SubscribeFrom(subCtx, live[mid].Cursor)
	if err != nil {
		t.Fatal(err)
	}
	after := drain(t, ch, HostTurnDone, 1)
	if after[0].TurnStart != live[mid].TurnStart {
		t.Fatalf("replayed TurnStart = %q, live = %q", after[0].TurnStart, live[mid].TurnStart)
	}
	ch, err = second.SubscribeFrom(subCtx, after[0].TurnStart)
	if err != nil {
		t.Fatal(err)
	}
	turn := drain(t, ch, HostTurnDone, 1)
	if turn[0].Kind != HostUserInput || turn[0].Message != "b" {
		t.Fatalf("replay from TurnStart began with %s, want the turn's input", eventSig(turn[0]))
	}
	for _, ev := range turn {
		if ev.TurnStart != after[0].TurnStart {
			t.Fatalf("event %s in the turn has TurnStart %q, want %q", eventSig(ev), ev.TurnStart, after[0].TurnStart)
		}
	}
}
