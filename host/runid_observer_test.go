package host

import (
	"context"
	"io"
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
