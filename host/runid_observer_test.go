package host

import (
	"context"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/store"
)

// runIDObserver calls back into the App from On, as an observer shared by
// several sessions would, to learn which run each event belongs to.
type runIDObserver struct {
	app atomic.Pointer[App]
	mu  sync.Mutex
	ids []string
}

func (o *runIDObserver) On(ev HostEvent) {
	a := o.app.Load()
	if a == nil {
		return
	}
	id := a.RunID()
	o.mu.Lock()
	o.ids = append(o.ids, string(ev.Kind)+" "+id)
	o.mu.Unlock()
}

func TestAnObserverCanCallRunIDFromOn(t *testing.T) {
	ts := startTestServer(t)
	obs := &runIDObserver{}
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "one"}, chakratest.StubTurn{Text: "two"})
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(stub),
		WithRunStore(store.NewInMemoryRunStore()), WithObserver(obs))
	if err != nil {
		t.Fatal(err)
	}
	obs.app.Store(app)

	done := make(chan error, 1)
	go func() {
		if err := app.RunTurn(context.Background(), "first"); err != nil {
			done <- err
			return
		}
		done <- app.RunTurn(context.Background(), "second")
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		// Close would wait on the hung turn, so the App is left open.
		t.Fatal("the turn hung: RunID deadlocked inside On")
	}
	defer app.Close()

	runID := app.RunID()
	obs.mu.Lock()
	defer obs.mu.Unlock()
	last := obs.ids[len(obs.ids)-1]
	if last != string(HostTurnDone)+" "+runID {
		t.Errorf("last event %q, want turn-done with run %q", last, runID)
	}
}

func TestEveryEventCarriesTheRunID(t *testing.T) {
	ts := startTestServer(t)
	rec := &recordObserver{}
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "one"}, chakratest.StubTurn{Text: "two"})
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(stub),
		WithRunStore(store.NewInMemoryRunStore()), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	for _, in := range []string{"first", "second"} {
		if err := app.RunTurn(context.Background(), in); err != nil {
			t.Fatal(err)
		}
	}
	runID := app.RunID()
	if runID == "" {
		t.Fatal("no run was created")
	}

	rec.mu.Lock()
	defer rec.mu.Unlock()
	// Server-state events can arrive before the first turn, with no run yet.
	// The first turn's user input is emitted before the run exists too, and
	// the session-changed event that follows announces the run.
	first := slices.IndexFunc(rec.evs, func(ev HostEvent) bool { return ev.Kind == HostUserInput })
	if first < 0 {
		t.Fatal("no user-input event")
	}
	if id := rec.evs[first].RunID; id != "" {
		t.Errorf("the first user-input event has run %q, want none", id)
	}
	sawChange := false
	for _, ev := range rec.evs[first+1:] {
		if ev.Kind == HostSessionChanged {
			sawChange = true
		}
		if ev.RunID != runID {
			t.Errorf("%s event has run %q, want %q", ev.Kind, ev.RunID, runID)
		}
	}
	if !sawChange {
		t.Error("no session-changed event announced the new run")
	}
}
