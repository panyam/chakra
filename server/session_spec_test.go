package server

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/store"
)

// specRecorder is a factory that remembers every SessionSpec it was given.
type specRecorder struct {
	mu    sync.Mutex
	st    agent.RunStore
	specs []SessionSpec
}

func (r *specRecorder) build(_ context.Context, s SessionSpec) (*host.App, error) {
	r.mu.Lock()
	r.specs = append(r.specs, s)
	r.mu.Unlock()
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "ok", FinishReason: "stop"})
	cfg := &host.Config{Model: host.ModelConfig{BaseURL: "http://stub", Model: "stub-model"}}
	opts := []host.AppOption{host.WithProvider(stub)}
	if r.st != nil {
		opts = append(opts, host.WithRunStore(r.st))
	}
	return host.NewApp(cfg, io.Discard, strings.NewReader(""), opts...)
}

func (r *specRecorder) last(t *testing.T) SessionSpec {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.specs) == 0 {
		t.Fatal("factory was never called")
	}
	return r.specs[len(r.specs)-1]
}

func TestFactoryGetsTheSessionIDAndLabelsAfterARestart(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()

	first := &specRecorder{st: st}
	mgr1 := NewSessionManagerFor(first.build, st)
	id, _, err := mgr1.CreateWith(ctx, CreateRequest{Labels: map[string]string{"scenario": "a"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := first.last(t); got.ID != id || got.Labels["scenario"] != "a" {
		t.Fatalf("Create's factory got %+v, want id %q and scenario a", got, id)
	}
	mgr1.CloseAll()

	second := &specRecorder{st: st}
	mgr2 := NewSessionManagerFor(second.build, st)
	if _, ok := mgr2.Get(ctx, id); !ok {
		t.Fatal("Get after the restart did not find the session")
	}
	got := second.last(t)
	if got.ID != id {
		t.Fatalf("rehydrating factory got id %q, want %q", got.ID, id)
	}
	if len(got.Labels) != 1 || got.Labels["scenario"] != "a" {
		t.Fatalf("rehydrating factory got labels %v, want only scenario=a", got.Labels)
	}
}

func TestCreateWithPutsTheLabelsOnTheRun(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	rec := &specRecorder{st: st}
	mgr := NewSessionManagerFor(rec.build, st)
	id, _, err := mgr.CreateWith(ctx, CreateRequest{Labels: map[string]string{"scenario": "a"}})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := st.LoadRun(ctx, agent.LoadRunRequest{RunID: id})
	if err != nil || !resp.Found {
		t.Fatalf("LoadRun: found=%v err=%v", resp.Found, err)
	}
	if resp.Run.Labels["scenario"] != "a" {
		t.Fatalf("run labels = %v, want scenario=a", resp.Run.Labels)
	}
	info, _ := mgr.Info(ctx, id)
	if info.Labels["scenario"] != "a" {
		t.Fatalf("Info labels = %v, want scenario=a", info.Labels)
	}
}

func TestCreateWithWithoutAStoreStillPassesTheLabels(t *testing.T) {
	rec := &specRecorder{}
	mgr := NewSessionManagerFor(rec.build, nil)
	id, _, err := mgr.CreateWith(context.Background(), CreateRequest{Labels: map[string]string{"scenario": "b"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := rec.last(t); got.ID != id || got.Labels["scenario"] != "b" {
		t.Fatalf("factory got %+v", got)
	}
	if info, _ := mgr.Info(context.Background(), id); info.Labels["scenario"] != "b" {
		t.Fatalf("Info labels = %v", info.Labels)
	}
}

func TestCreateWithRefusesAReservedLabel(t *testing.T) {
	for _, name := range []string{LabelOwner, LabelTitle, LabelSession, host.LabelClientMessages, host.LabelExtensionPrefix + "locks"} {
		rec := &specRecorder{}
		mgr := NewSessionManagerFor(rec.build, store.NewInMemoryRunStore())
		_, _, err := mgr.CreateWith(context.Background(), CreateRequest{Labels: map[string]string{name: "x"}})
		if !errors.Is(err, ErrReservedLabel) || !strings.Contains(err.Error(), name) {
			t.Errorf("label %q: err = %v, want ErrReservedLabel naming it", name, err)
		}
		if len(rec.specs) != 0 {
			t.Errorf("label %q: factory ran %d times, want 0", name, len(rec.specs))
		}
	}
}
