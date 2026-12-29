package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"connectrpc.com/connect"
	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/server/gen/go/chakra/web/v1/webv1connect"
	"github.com/panyam/chakra/store"
	"github.com/panyam/mcpkit/core"
)

// headerIdentity names the caller from an X-User header, standing in for a
// token check.
func headerIdentity(r *http.Request) (string, error) {
	return r.Header.Get("X-User"), nil
}

// userClient is a HostService client that signs every call as user, or
// sends no user when user is "".
func userClient(srv *httptest.Server, user string) webv1connect.HostServiceClient {
	as := connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			if user != "" {
				req.Header().Set("X-User", user)
			}
			return next(ctx, req)
		}
	})
	return webv1connect.NewHostServiceClient(srv.Client(), srv.URL, connect.WithInterceptors(as, streamAs(user)))
}

// streamAs signs Watch, which unary interceptors don't see.
func streamAs(user string) connect.Interceptor { return streamUser(user) }

type streamUser string

func (u streamUser) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc { return next }
func (u streamUser) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return func(ctx context.Context, spec connect.Spec) connect.StreamingClientConn {
		conn := next(ctx, spec)
		if u != "" {
			conn.RequestHeader().Set("X-User", string(u))
		}
		return conn
	}
}
func (u streamUser) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

func identityServer(t *testing.T, mgr *SessionManager, opts ...Option) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(HandlerWithSessions(mgr, append([]Option{WithIdentity(headerIdentity)}, opts...)...))
	t.Cleanup(srv.Close)
	t.Cleanup(mgr.CloseAll)
	return srv
}

func watchCode(ctx context.Context, c webv1connect.HostServiceClient, id string) connect.Code {
	stream, err := c.Watch(ctx, connect.NewRequest(&webv1.WatchRequest{SessionId: id}))
	if err != nil {
		return connect.CodeOf(err)
	}
	defer stream.Close()
	for stream.Receive() {
		return 0
	}
	return connect.CodeOf(stream.Err())
}

func TestIdentity_AnotherUserCantReachASession(t *testing.T) {
	ctx := context.Background()
	turn := chakratest.StubTurn{Text: "ok", FinishReason: "stop"}
	mgr := NewSessionManager(func(context.Context) (*host.App, error) { return stubApp(t, turn, turn), nil })
	srv := identityServer(t, mgr)
	alice, bob := userClient(srv, "alice"), userClient(srv, "bob")

	id := mustCreate(t, ctx, alice)
	if _, err := alice.Submit(ctx, connect.NewRequest(&webv1.SubmitRequest{SessionId: id, Input: "hi"})); err != nil {
		t.Fatalf("alice submits to her own session: %v", err)
	}

	denied := connect.CodePermissionDenied
	calls := map[string]func() error{
		"Submit": func() error {
			_, err := bob.Submit(ctx, connect.NewRequest(&webv1.SubmitRequest{SessionId: id, Input: "hi"}))
			return err
		},
		"Dispatch": func() error {
			_, err := bob.Dispatch(ctx, connect.NewRequest(&webv1.DispatchRequest{SessionId: id, Line: "/help"}))
			return err
		},
		"RespondToAsk": func() error {
			_, err := bob.RespondToAsk(ctx, connect.NewRequest(&webv1.RespondToAskRequest{SessionId: id, AskId: 1}))
			return err
		},
		"GetStatus": func() error {
			_, err := bob.GetStatus(ctx, connect.NewRequest(&webv1.GetStatusRequest{SessionId: id}))
			return err
		},
		"ListRuns": func() error {
			_, err := bob.ListRuns(ctx, connect.NewRequest(&webv1.ListRunsRequest{SessionId: id}))
			return err
		},
		"WriteProcess": func() error {
			_, err := bob.WriteProcess(ctx, connect.NewRequest(&webv1.WriteProcessRequest{SessionId: id}))
			return err
		},
		"InterruptToolCalls": func() error {
			_, err := bob.InterruptToolCalls(ctx, connect.NewRequest(&webv1.InterruptToolCallsRequest{SessionId: id}))
			return err
		},
		"ListEvents": func() error {
			_, err := bob.ListEvents(ctx, connect.NewRequest(&webv1.ListEventsRequest{SessionId: id}))
			return err
		},
		"GetToolResult": func() error {
			_, err := bob.GetToolResult(ctx, connect.NewRequest(&webv1.GetToolResultRequest{SessionId: id, Ref: "res:ab12"}))
			return err
		},
		"ListCommands": func() error {
			_, err := bob.ListCommands(ctx, connect.NewRequest(&webv1.ListCommandsRequest{SessionId: id}))
			return err
		},
		"CompleteCommand": func() error {
			_, err := bob.CompleteCommand(ctx, connect.NewRequest(&webv1.CompleteCommandRequest{SessionId: id, Name: "sessions"}))
			return err
		},
		"UpdateSession": func() error {
			_, err := updateSession(ctx, bob, id, &webv1.Session{Title: "mine"}, "title")
			return err
		},
		"DeleteSession": func() error {
			_, err := bob.DeleteSession(ctx, connect.NewRequest(&webv1.DeleteSessionRequest{SessionId: id}))
			return err
		},
		"CloseSession": func() error {
			_, err := bob.CloseSession(ctx, connect.NewRequest(&webv1.CloseSessionRequest{SessionId: id}))
			return err
		},
	}
	for name, call := range calls {
		if got := connect.CodeOf(call()); got != denied {
			t.Errorf("bob's %s on alice's session = %v, want %v", name, got, denied)
		}
	}
	if got := watchCode(ctx, bob, id); got != denied {
		t.Errorf("bob's Watch on alice's session = %v, want %v", got, denied)
	}
	if got := watchCode(ctx, alice, id); got != 0 {
		t.Errorf("alice's Watch on her own session = %v, want a frame", got)
	}

	bobs := mustCreate(t, ctx, bob)
	if got := roster(t, ctx, bob); !slices.Equal(got, []string{bobs}) {
		t.Errorf("bob's roster = %v, want only %q", got, bobs)
	}
	res, err := alice.ListSessions(ctx, connect.NewRequest(&webv1.ListSessionsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if s := res.Msg.GetSessions(); len(s) != 1 || s[0].GetSessionId() != id || s[0].GetOwner() != "alice" {
		t.Errorf("alice's roster = %v, want only %q owned by alice", s, id)
	}
	if _, err := alice.CloseSession(ctx, connect.NewRequest(&webv1.CloseSessionRequest{SessionId: id})); err != nil {
		t.Errorf("alice closes her own session: %v", err)
	}
}

func TestIdentity_NoUserIsUnauthenticated(t *testing.T) {
	ctx := context.Background()
	mgr := NewSessionManager(func(context.Context) (*host.App, error) { return stubApp(t), nil })
	mgr.SetDefault(stubApp(t))
	srv := identityServer(t, mgr)
	nobody, alice := userClient(srv, ""), userClient(srv, "alice")

	if _, err := nobody.CreateSession(ctx, connect.NewRequest(&webv1.CreateSessionRequest{})); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Errorf("CreateSession with no user = %v, want Unauthenticated", connect.CodeOf(err))
	}
	if _, err := nobody.ListSessions(ctx, connect.NewRequest(&webv1.ListSessionsRequest{})); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Errorf("ListSessions with no user = %v, want Unauthenticated", connect.CodeOf(err))
	}
	id := mustCreate(t, ctx, alice)
	if _, err := nobody.GetStatus(ctx, connect.NewRequest(&webv1.GetStatusRequest{SessionId: id})); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Errorf("GetStatus with no user = %v, want Unauthenticated", connect.CodeOf(err))
	}
	// The default session has no owner, so nobody reaches it.
	if _, err := alice.GetStatus(ctx, connect.NewRequest(&webv1.GetStatusRequest{})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("GetStatus on the default session = %v, want NotFound", connect.CodeOf(err))
	}
	if _, err := alice.GetStatus(ctx, connect.NewRequest(&webv1.GetStatusRequest{SessionId: DefaultSessionID})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("GetStatus on the default session by id = %v, want PermissionDenied", connect.CodeOf(err))
	}
	// ListProfiles needs no user, so a page can draw its picker first.
	if _, err := nobody.ListProfiles(ctx, connect.NewRequest(&webv1.ListProfilesRequest{})); err != nil {
		t.Errorf("ListProfiles with no user: %v", err)
	}
}

// A HostService mounted without HostService.Handler never sees the identity, so it
// must refuse rather than skip the owner check.
func TestIdentity_RefusesWhenMountedWithoutTheHandler(t *testing.T) {
	ctx := context.Background()
	mgr := NewSessionManager(func(context.Context) (*host.App, error) { return stubApp(t), nil })
	t.Cleanup(mgr.CloseAll)
	svc := NewHostServiceWithSessions(mgr, WithIdentity(headerIdentity))
	path, h := webv1connect.NewHostServiceHandler(svc)
	mux := http.NewServeMux()
	mux.Handle(path, h)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	if _, err := userClient(srv, "alice").CreateSession(ctx, connect.NewRequest(&webv1.CreateSessionRequest{})); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("CreateSession on a bare mount = %v, want Unauthenticated", connect.CodeOf(err))
	}
}

func TestIdentity_ErrorReachesTheCaller(t *testing.T) {
	ctx := context.Background()
	mgr := NewSessionManager(func(context.Context) (*host.App, error) { return stubApp(t), nil })
	srv := httptest.NewServer(HandlerWithSessions(mgr, WithIdentity(func(*http.Request) (string, error) {
		return "", errors.New("token expired")
	})))
	t.Cleanup(srv.Close)
	_, err := userClient(srv, "alice").CreateSession(ctx, connect.NewRequest(&webv1.CreateSessionRequest{}))
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Code() != connect.CodeUnauthenticated || ce.Message() != "token expired" {
		t.Fatalf("CreateSession = %v, want Unauthenticated: token expired", err)
	}
}

// With a store, host commands work on the store. The owner's scope keeps
// /resume and /sessions inside it, and the owner survives a restart.
func TestIdentity_StoreKeepsUsersRunsApart(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	srv := identityServer(t, NewSessionManagerWithStore(persistedFactory(t, st), st))
	alice, bob := userClient(srv, "alice"), userClient(srv, "bob")

	a := mustCreate(t, ctx, alice)
	if _, err := alice.Submit(ctx, connect.NewRequest(&webv1.SubmitRequest{SessionId: a, Input: "alice's secret"})); err != nil {
		t.Fatal(err)
	}
	b := mustCreate(t, ctx, bob)

	if _, err := bob.Dispatch(ctx, connect.NewRequest(&webv1.DispatchRequest{SessionId: b, Line: "/resume " + a})); err == nil {
		t.Error("bob's session resumed alice's run")
	}
	if ids := runIDs(t, ctx, bob, b); slices.Contains(ids, a) {
		t.Errorf("bob's ListRuns shows alice's run: %v", ids)
	}

	restarted := identityServer(t, NewSessionManagerWithStore(persistedFactory(t, st), st))
	alice, bob = userClient(restarted, "alice"), userClient(restarted, "bob")
	if _, err := bob.GetStatus(ctx, connect.NewRequest(&webv1.GetStatusRequest{SessionId: a})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("after a restart, bob's GetStatus on alice's session = %v, want PermissionDenied", connect.CodeOf(err))
	}
	if _, err := alice.GetStatus(ctx, connect.NewRequest(&webv1.GetStatusRequest{SessionId: a})); err != nil {
		t.Errorf("after a restart, alice's GetStatus on her session: %v", err)
	}
	if got := roster(t, ctx, alice); !slices.Equal(got, []string{a}) {
		t.Errorf("after a restart, alice's roster = %v, want [%s]", got, a)
	}
}

// A private session's ListRuns and /resume used to reach every run in
// the store, and so every other session's id.
func TestPrivateSessions_SeeOnlyTheirOwnRuns(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	mgr := NewSessionManagerWithStore(persistedFactory(t, st), st)
	srv := httptest.NewServer(HandlerWithSessions(mgr, WithPrivateSessions()))
	t.Cleanup(srv.Close)
	t.Cleanup(mgr.CloseAll)
	c := webv1connect.NewHostServiceClient(srv.Client(), srv.URL)

	a, b := mustCreate(t, ctx, c), mustCreate(t, ctx, c)
	if ids := runIDs(t, ctx, c, a); !slices.Equal(ids, []string{a}) {
		t.Errorf("session A's ListRuns = %v, want only [%s]", ids, a)
	}
	if _, err := c.Dispatch(ctx, connect.NewRequest(&webv1.DispatchRequest{SessionId: a, Line: "/resume " + b})); err == nil {
		t.Error("session A resumed session B's run")
	}
}

func runIDs(t *testing.T, ctx context.Context, c webv1connect.HostServiceClient, id string) []string {
	t.Helper()
	res, err := c.ListRuns(ctx, connect.NewRequest(&webv1.ListRunsRequest{SessionId: id}))
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	var runs []agent.RunInfo
	if err := json.Unmarshal(res.Msg.GetRuns(), &runs); err != nil {
		t.Fatal(err)
	}
	ids := make([]string, len(runs))
	for i, r := range runs {
		ids[i] = r.ID
	}
	return ids
}

type stubValidator struct{ claims *core.Claims }

func (v stubValidator) Validate(r *http.Request) error {
	if r.Header.Get("Authorization") != "Bearer good" {
		return errors.New("bad token")
	}
	return nil
}
func (v stubValidator) Claims(*http.Request) *core.Claims { return v.claims }

func TestIdentityFromValidator(t *testing.T) {
	id := IdentityFromValidator(stubValidator{claims: &core.Claims{Subject: "u1", Tenant: "acme"}})
	r := httptest.NewRequest("POST", "/", nil)
	if _, err := id(r); err == nil {
		t.Error("a request without the token was named")
	}
	r.Header.Set("Authorization", "Bearer good")
	if sub, err := id(r); err != nil || sub != "acme/u1" {
		t.Errorf("subject = %q, %v, want acme/u1", sub, err)
	}
}

func TestSubjectFromTellsTheFactoryWhoseSessionItBuilds(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	var mu sync.Mutex
	var built []string
	factory := func(fctx context.Context) (*host.App, error) {
		sub, ok := SubjectFrom(fctx)
		if !ok {
			sub = "(none)"
		}
		mu.Lock()
		built = append(built, sub)
		mu.Unlock()
		return persistedFactory(t, st)(fctx)
	}
	srv := identityServer(t, NewSessionManagerWithStore(factory, st))
	a := mustCreate(t, ctx, userClient(srv, "alice"))
	mustCreate(t, ctx, userClient(srv, "bob"))

	restarted := identityServer(t, NewSessionManagerWithStore(factory, st))
	if _, err := userClient(restarted, "alice").GetStatus(ctx, connect.NewRequest(&webv1.GetStatusRequest{SessionId: a})); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"alice", "bob", "alice"}; !slices.Equal(built, want) {
		t.Errorf("the factory built for %v, want %v (create alice, create bob, reload alice)", built, want)
	}
}

func TestSubjectFromWithoutIdentity(t *testing.T) {
	if sub, ok := SubjectFrom(context.Background()); ok || sub != "" {
		t.Errorf("SubjectFrom on a bare context = %q, %v", sub, ok)
	}
}
