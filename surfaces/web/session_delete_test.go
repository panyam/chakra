package web

import (
	"context"
	"errors"
	"net/http/httptest"
	"slices"
	"testing"

	"connectrpc.com/connect"
	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/store"
	webv1 "github.com/panyam/chakra/surfaces/web/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/surfaces/web/gen/go/chakra/web/v1/webv1connect"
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

// Over the RPC, a deleted session is gone from the owner's roster and from
// every call, including on a restarted server over the same store. Another
// user can't delete it.
func TestDeleteSession_RemovesTheSessionForItsOwner(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	srv := identityServer(t, NewSessionManagerWithStore(persistedFactory(t, st), st))
	alice, bob := userClient(srv, "alice"), userClient(srv, "bob")
	a := mustCreate(t, ctx, alice)
	keep := mustCreate(t, ctx, alice)
	if _, err := alice.Submit(ctx, connect.NewRequest(&webv1.SubmitRequest{SessionId: a, Input: "hi"})); err != nil {
		t.Fatal(err)
	}

	if _, err := bob.DeleteSession(ctx, connect.NewRequest(&webv1.DeleteSessionRequest{SessionId: a})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("bob deleting alice's session = %v, want PermissionDenied", err)
	}
	if _, err := alice.DeleteSession(ctx, connect.NewRequest(&webv1.DeleteSessionRequest{SessionId: a})); err != nil {
		t.Fatalf("alice deleting her session: %v", err)
	}
	if _, err := alice.GetStatus(ctx, connect.NewRequest(&webv1.GetStatusRequest{SessionId: a})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("GetStatus on the deleted session = %v, want NotFound", err)
	}
	if _, err := alice.DeleteSession(ctx, connect.NewRequest(&webv1.DeleteSessionRequest{SessionId: a})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("a second delete = %v, want NotFound", err)
	}
	if got := roster(t, ctx, alice); !slices.Equal(got, []string{keep}) {
		t.Errorf("alice's roster = %v, want [%s]", got, keep)
	}

	restarted := identityServer(t, NewSessionManagerWithStore(persistedFactory(t, st), st))
	alice = userClient(restarted, "alice")
	if got := roster(t, ctx, alice); !slices.Equal(got, []string{keep}) {
		t.Errorf("after a restart, alice's roster = %v, want [%s]", got, keep)
	}
	if _, err := alice.GetStatus(ctx, connect.NewRequest(&webv1.GetStatusRequest{SessionId: a})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("after a restart, GetStatus on the deleted session = %v, want NotFound", err)
	}
}

func TestDeleteSession_Codes(t *testing.T) {
	ctx := context.Background()
	client := func(st agent.RunStore) webv1connect.HostServiceClient {
		mgr := NewSessionManagerWithStore(persistedFactory(t, st), st)
		srv := httptest.NewServer(HandlerWithSessions(mgr))
		t.Cleanup(srv.Close)
		t.Cleanup(mgr.CloseAll)
		return webv1connect.NewHostServiceClient(srv.Client(), srv.URL)
	}
	deletes := client(store.NewInMemoryRunStore())
	cant := client(keepOnly{store.NewInMemoryRunStore()})
	id := mustCreate(t, ctx, cant)

	for _, tc := range []struct {
		name string
		c    webv1connect.HostServiceClient
		id   string
		want connect.Code
	}{
		{"the default session", deletes, "", connect.CodeInvalidArgument},
		{"an unknown session", deletes, "no-such-run", connect.CodeNotFound},
		{"a store that can't delete", cant, id, connect.CodeUnimplemented},
	} {
		_, err := tc.c.DeleteSession(ctx, connect.NewRequest(&webv1.DeleteSessionRequest{SessionId: tc.id}))
		if connect.CodeOf(err) != tc.want {
			t.Errorf("%s: DeleteSession = %v, want %v", tc.name, err, tc.want)
		}
	}
}
