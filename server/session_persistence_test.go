package server

import (
	"context"
	"io"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/store"
)

// persistedFactory returns a SessionManager factory. The factory builds Apps
// with store attached (host.WithRunStore), and a store-backed manager relies
// on that. Each App runs over a fresh StubProvider scripted with one generic
// turn. Each Create/Get build is an independent App with its own provider,
// exactly as agentweb's factory produces per session.
func persistedFactory(t *testing.T, st agent.RunStore) func(context.Context) (*host.App, error) {
	t.Helper()
	return func(context.Context) (*host.App, error) {
		stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "ok", FinishReason: "stop"})
		cfg := &host.Config{Model: host.ModelConfig{BaseURL: "http://stub", Model: "stub-model"}}
		return host.NewApp(cfg, io.Discard, strings.NewReader(""),
			host.WithProvider(stub), host.WithRunStore(st))
	}
}

// TestSessionManager_SurvivesRestart is the persistence acceptance, in the
// shape of a process restart. One manager creates and drives a session. A
// FRESH manager over the same store then rehydrates it with history intact.
// session_id is the run id. The fresh manager's live map never held the id,
// so Get on it resumes the persisted run.
func TestSessionManager_SurvivesRestart(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()

	// Manager #1: create a session and run a turn.
	mgr1 := NewSessionManagerWithStore(persistedFactory(t, st), st)
	id, app1, err := mgr1.Create(ctx)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if id == "" {
		t.Fatal("Create minted an empty session id")
	}
	if app1.RunID() != id {
		t.Fatalf("session id %q != run id %q (session_id must be the run id)", id, app1.RunID())
	}
	if err := app1.RunTurn(ctx, "remember 42"); err != nil {
		t.Fatalf("RunTurn: %v", err)
	}
	mgr1.CloseAll() // the process (and its live App) goes away

	// Manager #2 over the SAME store starts with an empty live map.
	mgr2 := NewSessionManagerWithStore(persistedFactory(t, st), st)
	if _, held := directGet(mgr2, id); held {
		t.Fatalf("fresh manager unexpectedly already holds %q live", id)
	}

	// Get rehydrates it from the store.
	app2, ok := mgr2.Get(ctx, id)
	if !ok {
		t.Fatalf("Get(%q) after restart: not found, want rehydrated", id)
	}

	// The rehydrated App carries the persisted conversation (resumed messages).
	res, err := app2.Dispatch(ctx, "/history")
	if err != nil {
		t.Fatalf("/history on rehydrated session: %v", err)
	}
	if len(res.Messages) != 2 {
		t.Fatalf("rehydrated history has %d messages, want 2: %+v", len(res.Messages), res.Messages)
	}
	if res.Messages[0].Text != "remember 42" {
		t.Fatalf("rehydrated first message = %q, want %q", res.Messages[0].Text, "remember 42")
	}

	// The persisted event stream survived too.
	run, err := st.LoadRun(ctx, agent.LoadRunRequest{RunID: id})
	if err != nil || !run.Found {
		t.Fatalf("LoadRun(%q) = (%+v, %v)", id, run, err)
	}
	if len(run.Run.Events) == 0 {
		t.Fatalf("persisted run %q carried no events", id)
	}
}

// TestSessionManager_ListReturnsPersistedRoster asserts List returns the
// durable roster. A fresh manager's live map never held the run, and List
// still returns it.
func TestSessionManager_ListReturnsPersistedRoster(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()

	mgr1 := NewSessionManagerWithStore(persistedFactory(t, st), st)
	id, _, err := mgr1.Create(ctx)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	mgr1.CloseAll()

	mgr2 := NewSessionManagerWithStore(persistedFactory(t, st), st)
	got := mgr2.List(ctx)
	if !contains(got, id) {
		t.Fatalf("List = %v, want to contain persisted %q the live map never held", got, id)
	}
}

// TestSessionManager_CloseKeepsRun asserts Close evicts the live App but leaves
// the run in the store, so a later Get rehydrates the session.
func TestSessionManager_CloseKeepsRun(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()

	mgr := NewSessionManagerWithStore(persistedFactory(t, st), st)
	id, app, err := mgr.Create(ctx)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := app.RunTurn(ctx, "hi"); err != nil {
		t.Fatalf("RunTurn: %v", err)
	}
	if !mgr.Close(id) {
		t.Fatal("Close returned false for a live session")
	}

	// The App is gone from the live cache, but the run persists, so Get
	// rehydrates it.
	app2, ok := mgr.Get(ctx, id)
	if !ok {
		t.Fatal("Get after Close: run should rehydrate, got not-found")
	}
	res, err := app2.Dispatch(ctx, "/history")
	if err != nil {
		t.Fatalf("/history after Close+rehydrate: %v", err)
	}
	if len(res.Messages) != 2 {
		t.Fatalf("rehydrated history has %d messages, want 2", len(res.Messages))
	}
}

// TestSessionManager_UnknownRunWithStoreNotFound asserts an unknown session id
// is not found, and doesn't crash, even when a store is configured. The store
// has no such run to resume, so Get reports app state and not an error.
func TestSessionManager_UnknownRunWithStoreNotFound(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()

	mgr := NewSessionManagerWithStore(persistedFactory(t, st), st)
	if _, ok := mgr.Get(ctx, "no-such-run"); ok {
		t.Fatal("Get(unknown) with a store should be not-found")
	}
}

// directGet reads the live cache WITHOUT triggering rehydration, so a test can
// assert whether an id is held live independent of the store-backed Get path.
func directGet(m *SessionManager, id string) (*host.App, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	app, ok := m.sessions[resolve(id)]
	return app, ok
}
