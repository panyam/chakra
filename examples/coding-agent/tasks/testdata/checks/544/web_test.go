// Behavior checks for #544, for the web surface. Base-era names:
// NewSessionManagerWithStore, HandlerWithSessions, WithIdentity, the
// webv1connect client's CreateSession, ListWebSessions and GetStatus,
// store.NewInMemoryRunStore, host.NewApp and host.WithRunStore. The issue
// gives the DeleteSession RPC on HostService. The checks call it as plain
// Connect JSON at /chakra.web.v1.HostService/DeleteSession with
// {"session_id": ...}, the field every other session RPC uses, so they need
// no generated Go name the fix adds.
package web_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/store"
	"github.com/panyam/chakra/surfaces/web"
	webv1 "github.com/panyam/chakra/surfaces/web/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/surfaces/web/gen/go/chakra/web/v1/webv1connect"
)

func checkFactory(st agent.RunStore) func(context.Context) (*host.App, error) {
	return func(context.Context) (*host.App, error) {
		stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "ok", FinishReason: "stop"})
		cfg := &host.Config{Model: host.ModelConfig{BaseURL: "http://stub", Model: "stub-model"}}
		return host.NewApp(cfg, io.Discard, strings.NewReader(""), host.WithProvider(stub), host.WithRunStore(st))
	}
}

// checkServer serves a store-backed manager over st. A fresh call over the
// same st stands for a restarted server.
func checkServer(t *testing.T, st agent.RunStore, opts ...web.Option) *httptest.Server {
	t.Helper()
	mgr := web.NewSessionManagerWithStore(checkFactory(st), st)
	srv := httptest.NewServer(web.HandlerWithSessions(mgr, opts...))
	t.Cleanup(srv.Close)
	t.Cleanup(mgr.CloseAll)
	return srv
}

func checkHeaderUser(r *http.Request) (string, error) { return r.Header.Get("X-User"), nil }

type checkUser string

func (u checkUser) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		if u != "" {
			req.Header().Set("X-User", string(u))
		}
		return next(ctx, req)
	}
}
func (u checkUser) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}
func (u checkUser) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

func checkClient(srv *httptest.Server, user string) webv1connect.HostServiceClient {
	return webv1connect.NewHostServiceClient(srv.Client(), srv.URL, connect.WithInterceptors(checkUser(user)))
}

func checkCreate(t *testing.T, c webv1connect.HostServiceClient) string {
	t.Helper()
	res, err := c.CreateSession(context.Background(), connect.NewRequest(&webv1.CreateSessionRequest{}))
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return res.Msg.GetSessionId()
}

func checkRoster(t *testing.T, c webv1connect.HostServiceClient) []string {
	t.Helper()
	res, err := c.ListWebSessions(context.Background(), connect.NewRequest(&webv1.ListWebSessionsRequest{}))
	if err != nil {
		t.Fatalf("ListWebSessions: %v", err)
	}
	return res.Msg.GetSessionIds()
}

func checkStatusCode(c webv1connect.HostServiceClient, id string) connect.Code {
	_, err := c.GetStatus(context.Background(), connect.NewRequest(&webv1.GetStatusRequest{SessionId: id}))
	return connect.CodeOf(err)
}

// checkDelete calls DeleteSession as Connect JSON. It returns "" on success,
// or the error's Connect code, such as "permission_denied".
func checkDelete(t *testing.T, srv *httptest.Server, user, id string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"session_id": id})
	req, err := http.NewRequest("POST", srv.URL+"/"+webv1connect.HostServiceName+"/DeleteSession", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if user != "" {
		req.Header.Set("X-User", user)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusOK {
		return ""
	}
	var e struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(raw, &e) != nil || e.Code == "" {
		return "http " + resp.Status + ": " + string(raw)
	}
	return e.Code
}

// TestCheckDeleteSessionRemovesIt: the owner deletes a session through the
// DeleteSession RPC. It leaves ListWebSessions and GetStatus finds nothing,
// on this server and on a restarted one over the same store. The owner's
// other session stays.
func TestCheckDeleteSessionRemovesIt(t *testing.T) {
	st := store.NewInMemoryRunStore()
	srv := checkServer(t, st, web.WithIdentity(checkHeaderUser))
	alice := checkClient(srv, "alice")
	gone, kept := checkCreate(t, alice), checkCreate(t, alice)
	if _, err := alice.Submit(context.Background(), connect.NewRequest(&webv1.SubmitRequest{SessionId: gone, Input: "hi"})); err != nil {
		t.Fatal(err)
	}
	if code := checkDelete(t, srv, "alice", gone); code != "" {
		t.Fatalf("the owner's DeleteSession failed: %s", code)
	}
	restarted := checkServer(t, st, web.WithIdentity(checkHeaderUser))
	for name, s := range map[string]*httptest.Server{"same server": srv, "restarted server": restarted} {
		c := checkClient(s, "alice")
		if got := checkRoster(t, c); slices.Contains(got, gone) || !slices.Contains(got, kept) {
			t.Errorf("%s: roster %v, want %s gone and %s kept", name, got, gone, kept)
		}
		if code := checkStatusCode(c, gone); code != connect.CodeNotFound {
			t.Errorf("%s: GetStatus on the deleted session = %v, want not_found", name, code)
		}
	}
}

// TestCheckDeleteSessionOwnerOnly: under WithIdentity, another user's
// DeleteSession is refused, and the session stays, also after a restart.
func TestCheckDeleteSessionOwnerOnly(t *testing.T) {
	st := store.NewInMemoryRunStore()
	srv := checkServer(t, st, web.WithIdentity(checkHeaderUser))
	id := checkCreate(t, checkClient(srv, "alice"))
	code := checkDelete(t, srv, "bob", id)
	if code == "" {
		t.Fatal("bob deleted alice's session")
	}
	if strings.HasPrefix(code, "http ") || code == "unimplemented" {
		t.Fatalf("bob's DeleteSession failed with %s, not a refusal: the RPC isn't served", code)
	}
	restarted := checkServer(t, st, web.WithIdentity(checkHeaderUser))
	if got := checkRoster(t, checkClient(restarted, "alice")); !slices.Contains(got, id) {
		t.Errorf("after bob's refused delete and a restart, alice's roster %v lacks %s", got, id)
	}
	// The owner can delete it, so the refusal above was about ownership.
	if code := checkDelete(t, srv, "alice", id); code != "" {
		t.Fatalf("the owner's DeleteSession failed: %s", code)
	}
}

// checkKeepOnly is a store with no DeleteRun: it hides every method but
// agent.RunStore's.
type checkKeepOnly struct{ agent.RunStore }

// TestCheckDeleteUnsupportedStore: over a store that can't delete runs,
// DeleteSession returns an error, and the run stays in the roster after a
// restart instead of being silently kept behind a success.
func TestCheckDeleteUnsupportedStore(t *testing.T) {
	st := checkKeepOnly{store.NewInMemoryRunStore()}
	srv := checkServer(t, st)
	c := checkClient(srv, "")
	id := checkCreate(t, c)
	code := checkDelete(t, srv, "", id)
	if code == "" {
		t.Fatal("DeleteSession over a store with no DeleteRun reported success")
	}
	if strings.HasPrefix(code, "http ") || code == "not_found" {
		t.Fatalf("DeleteSession failed with %s: the RPC isn't served, or lost the session", code)
	}
	if got := checkRoster(t, checkClient(checkServer(t, st), "")); !slices.Contains(got, id) {
		t.Errorf("after a refused delete and a restart, the roster %v lacks %s", got, id)
	}
}
