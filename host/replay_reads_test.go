package host

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/store"
)

// countingStore counts the events a session reads from its store, and the
// whole-run loads.
type countingStore struct {
	*store.InMemoryRunStore
	events, loads atomic.Int64
}

func (s *countingStore) LoadRun(ctx context.Context, req agent.LoadRunRequest) (agent.LoadRunResponse, error) {
	s.loads.Add(1)
	return s.InMemoryRunStore.LoadRun(ctx, req)
}

func (s *countingStore) ListRunEvents(ctx context.Context, req agent.ListRunEventsRequest) (agent.ListRunEventsResponse, error) {
	resp, err := s.InMemoryRunStore.ListRunEvents(ctx, req)
	s.events.Add(int64(len(resp.Events)))
	return resp, err
}

// longSession runs turns turns against st, closes that App, and returns a new
// one attached to the same run, with the events the first one showed live.
func longSession(t *testing.T, st agent.RunStore, turns int) (*App, []HostEvent) {
	t.Helper()
	ctx := context.Background()
	ts := startTestServer(t)
	rec := &recordObserver{}
	stub := make([]chakratest.StubTurn, turns)
	for i := range stub {
		stub[i] = chakratest.StubTurn{Text: fmt.Sprintf("answer %d", i)}
	}
	first, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(chakratest.NewStubProvider(stub...)), WithRunStore(st), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	for i := range turns {
		if err := first.RunTurn(ctx, fmt.Sprintf("question %d", i)); err != nil {
			t.Fatal(err)
		}
	}
	runID := first.RunID()
	first.Close()
	second, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(chakratest.NewStubProvider(chakratest.StubTurn{Text: "live answer"})), WithRunStore(st))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(second.Close)
	if err := second.AttachRun(ctx, runID); err != nil {
		t.Fatal(err)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return second, slices.Clone(rec.evs)
}

// A client that resumes near the end of a long run costs a few events, not
// the whole run. What it gets is the same either way.
func TestSubscribeFrom_NearTheEndReadsAFewEvents(t *testing.T) {
	st := &countingStore{InMemoryRunStore: store.NewInMemoryRunStore()}
	app, live := longSession(t, st, 60)
	mid := -1
	for i, ev := range live {
		if ev.Kind == HostRunnerEvent && ev.RunnerEvent.Text == "answer 58" {
			mid = i
		}
	}
	st.loads.Store(0)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := app.SubscribeFrom(ctx, live[mid].Cursor)
	if err != nil {
		t.Fatal(err)
	}
	got := drain(t, ch, HostTurnDone, 2)
	if got[0].TurnStart != live[mid].TurnStart {
		t.Errorf("first event's TurnStart = %q, want %q", got[0].TurnStart, live[mid].TurnStart)
	}
	if !slices.Equal(cursorsOf(got), cursorsOf(live[mid+1:])) {
		t.Errorf("resumed with %v, want %v", cursorsOf(got), cursorsOf(live[mid+1:]))
	}
	for _, ev := range got[len(got)-1:] {
		if ev.Result == nil || ev.Result.Text != "answer 59" {
			t.Errorf("the last turn-done's Result = %+v", ev.Result)
		}
	}
	if n := st.loads.Load(); n != 0 {
		t.Errorf("%d whole-run loads, want 0", n)
	}
	if n := st.events.Load(); n > 100 || n == 0 {
		t.Errorf("read %d of the run's %d events, want at most 100", n, len(live))
	}
}

// A turn longer than one backward page still gets its start.
func TestSubscribeFrom_FindsTheStartOfALongTurn(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	app, _ := longSession(t, st, 2)
	runID := app.RunID()
	input, _ := framingEvent(HostEvent{Kind: HostUserInput, Message: "long"})
	done, _ := framingEvent(HostEvent{Kind: HostTurnDone})
	evs := []agent.Event{input}
	for range 500 {
		evs = append(evs, agent.Event{Kind: agent.EventTextDelta, Text: "x"})
	}
	evs = append(evs, agent.Event{Kind: agent.EventTurnEnd, Result: &agent.TurnResult{Text: "long answer"}}, done)
	if _, err := st.AppendEvents(ctx, agent.AppendEventsRequest{RunID: runID, Events: evs}); err != nil {
		t.Fatal(err)
	}
	if err := app.AttachRun(ctx, runID); err != nil {
		t.Fatal(err)
	}
	info, err := st.LoadRun(ctx, agent.LoadRunRequest{RunID: runID})
	if err != nil {
		t.Fatal(err)
	}
	total, before := len(info.Run.Events), len(info.Run.Events)-len(evs)
	for _, tc := range []struct {
		name string
		from int
	}{{"late in the turn", total - 3}, {"after the turn-end", total - 1}} {
		subCtx, cancel := context.WithCancel(ctx)
		ch, err := app.SubscribeFrom(subCtx, cursor{run: runID, seq: tc.from}.String())
		if err != nil {
			t.Fatal(err)
		}
		got := drain(t, ch, HostTurnDone, 1)
		cancel()
		last := got[len(got)-1]
		if want := (cursor{run: runID, seq: before}).String(); last.TurnStart != want {
			t.Errorf("%s: TurnStart = %q, want %q", tc.name, last.TurnStart, want)
		}
		if last.Result == nil || last.Result.Text != "long answer" {
			t.Errorf("%s: turn-done's Result = %+v", tc.name, last.Result)
		}
	}
}
