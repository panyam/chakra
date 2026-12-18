package web

import (
	"context"
	"errors"
	"slices"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/store"
)

// A deleted session is gone from Get and the roster, in this manager and in
// a fresh one over the same store, as after a restart (#544).
func TestSessionManager_DeleteRemovesTheRun(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	mgr := NewSessionManagerWithStore(persistedFactory(t, st), st)
	id, app, err := mgr.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	keep, _, err := mgr.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.RunTurn(ctx, "hi"); err != nil {
		t.Fatal(err)
	}

	if err := mgr.Delete(ctx, id); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, ok := directGet(mgr, id); ok {
		t.Fatal("the live App survived the delete")
	}
	for name, m := range map[string]*SessionManager{"same": mgr, "restarted": NewSessionManagerWithStore(persistedFactory(t, st), st)} {
		if _, ok := m.Get(ctx, id); ok {
			t.Errorf("%s manager: Get found the deleted session", name)
		}
		if ids := m.List(ctx); slices.Contains(ids, id) || !slices.Contains(ids, keep) {
			t.Errorf("%s manager: List = %v, want %s gone and %s kept", name, ids, id, keep)
		}
	}
	if err := mgr.Delete(ctx, id); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("a second Delete = %v, want ErrSessionNotFound", err)
	}
}

func TestSessionManager_DeleteRefusals(t *testing.T) {
	ctx := context.Background()

	mgr := NewSessionManagerWithStore(persistedFactory(t, store.NewInMemoryRunStore()), store.NewInMemoryRunStore())
	if err := mgr.Delete(ctx, ""); !errors.Is(err, ErrDefaultSession) {
		t.Errorf("Delete of the default session = %v", err)
	}
	if err := mgr.Delete(ctx, "no-such-run"); !errors.Is(err, ErrSessionNotFound) {
		t.Errorf("Delete of an unknown session = %v", err)
	}

	// A store that can't delete refuses, and the session stays open.
	st := keepOnly{store.NewInMemoryRunStore()}
	plain := NewSessionManagerWithStore(persistedFactory(t, st), st)
	id, _, err := plain.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := plain.Delete(ctx, id); !errors.Is(err, agent.ErrRunDeleteUnsupported) {
		t.Fatalf("Delete through a store with no DeleteRun = %v", err)
	}
	if _, ok := directGet(plain, id); !ok {
		t.Fatal("a refused delete closed the session")
	}
}

// Without a store, a session lives only in memory, and Delete closes it.
func TestSessionManager_DeleteWithoutAStore(t *testing.T) {
	ctx := context.Background()
	mgr := NewSessionManager(persistedFactory(t, nil))
	id, _, err := mgr.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Delete(ctx, id); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, ok := mgr.Get(ctx, id); ok {
		t.Fatal("the session survived the delete")
	}
}

// keepOnly hides the store's DeleteRun.
type keepOnly struct{ agent.RunStore }

// A store keeps a closed coding session's files, since the session can come
// back. A delete means it can't, so the profile removes them.
func TestSessionManager_DeleteCleansUpAProfileSession(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	rec := &recordingProfile{}
	mgr := NewSessionManagerWithStore(persistedFactory(t, st), st)
	NewHostServiceWithSessions(mgr, WithProfile(rec.profile(st)))
	t.Cleanup(mgr.CloseAll)
	id, err := mgr.CreateProfile(ctx, "coding")
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Delete(ctx, id); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if !slices.Equal(rec.closed, []string{id}) {
		t.Fatalf("profile closed %v, want [%s]", rec.closed, id)
	}
}
