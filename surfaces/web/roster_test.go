package web

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/store"
	webv1 "github.com/panyam/chakra/surfaces/web/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/surfaces/web/gen/go/chakra/web/v1/webv1connect"
)

func TestListProfiles(t *testing.T) {
	mgr := NewSessionManager(nil)
	srv := httptest.NewServer(HandlerWithSessions(mgr,
		WithProfile(Profile{Name: "coding", Path: "/code/", Title: "Coding agent", Description: "Edits files in a workspace", Build: nil}),
		WithProfile(Profile{Name: "copilot"}),
	))
	t.Cleanup(srv.Close)
	c := webv1connect.NewHostServiceClient(srv.Client(), srv.URL)
	res, err := c.ListProfiles(context.Background(), connect.NewRequest(&webv1.ListProfilesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	type row struct{ name, path, title, desc string }
	var got []row
	for _, p := range res.Msg.GetProfiles() {
		got = append(got, row{p.GetName(), p.GetPath(), p.GetTitle(), p.GetDescription()})
	}
	want := []row{
		{"chat", "/", "", ""},
		{"coding", "/code/", "Coding agent", "Edits files in a workspace"},
		{"copilot", "", "", ""},
	}
	if len(got) != len(want) {
		t.Fatalf("profiles = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("profile %d = %v, want %v", i, got[i], want[i])
		}
	}
}

func webSessions(t *testing.T, ctx context.Context, c webv1connect.HostServiceClient) []*webv1.WebSession {
	t.Helper()
	res, err := c.ListWebSessions(ctx, connect.NewRequest(&webv1.ListWebSessionsRequest{}))
	if err != nil {
		t.Fatalf("ListWebSessions: %v", err)
	}
	return res.Msg.GetSessions()
}

func find(sessions []*webv1.WebSession, id string) *webv1.WebSession {
	for _, s := range sessions {
		if s.GetSessionId() == id {
			return s
		}
	}
	return nil
}

func TestRoster_TitleAndTimes(t *testing.T) {
	ctx := context.Background()
	turn := chakratest.StubTurn{Text: "ok", FinishReason: "stop"}
	mgr := NewSessionManager(func(context.Context) (*host.App, error) { return stubApp(t, turn, turn, turn), nil })
	srv := httptest.NewServer(HandlerWithSessions(mgr))
	t.Cleanup(srv.Close)
	t.Cleanup(mgr.CloseAll)
	c := webv1connect.NewHostServiceClient(srv.Client(), srv.URL)

	first, second := mustCreate(t, ctx, c), mustCreate(t, ctx, c)
	fresh := find(webSessions(t, ctx, c), first)
	if fresh.GetTitle() != "" || fresh.GetCreatedAt() == nil || !fresh.GetUpdatedAt().AsTime().Equal(fresh.GetCreatedAt().AsTime()) || fresh.GetOwner() != "" {
		t.Fatalf("a fresh session = %v, want no title, no owner, updated_at at created_at", fresh)
	}

	time.Sleep(10 * time.Millisecond)
	if _, err := c.Submit(ctx, connect.NewRequest(&webv1.SubmitRequest{SessionId: first, Input: "  Plan a trip to Lisbon\nwith a day in Sintra"})); err != nil {
		t.Fatal(err)
	}
	list := webSessions(t, ctx, c)
	if list[0].GetSessionId() != first {
		t.Errorf("roster starts with %s, want %s, the one used last", list[0].GetSessionId(), first)
	}
	got := find(list, first)
	if got.GetTitle() != "Plan a trip to Lisbon" {
		t.Errorf("title = %q, want the first line of the first message", got.GetTitle())
	}
	if !got.GetUpdatedAt().AsTime().After(got.GetCreatedAt().AsTime()) {
		t.Errorf("updated_at %v did not move past created_at %v", got.GetUpdatedAt().AsTime(), got.GetCreatedAt().AsTime())
	}

	long := strings.Repeat("word ", 30)
	if _, err := c.Submit(ctx, connect.NewRequest(&webv1.SubmitRequest{SessionId: second, Input: long})); err != nil {
		t.Fatal(err)
	}
	if title := find(webSessions(t, ctx, c), second).GetTitle(); !strings.HasSuffix(title, "…") || len([]rune(title)) > titleRunes+1 {
		t.Errorf("long title = %q, want at most %d runes and an ellipsis", title, titleRunes)
	}

	if err := mgr.SetTitle(ctx, first, "Lisbon trip"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Submit(ctx, connect.NewRequest(&webv1.SubmitRequest{SessionId: first, Input: "and Porto?"})); err != nil {
		t.Fatal(err)
	}
	if title := find(webSessions(t, ctx, c), first).GetTitle(); title != "Lisbon trip" {
		t.Errorf("title after a host set it and another turn = %q, want Lisbon trip", title)
	}
	if err := mgr.SetTitle(ctx, "nope", "x"); err != ErrSessionNotFound {
		t.Errorf("SetTitle on an unknown session = %v, want ErrSessionNotFound", err)
	}
}

func TestRoster_FieldsSurviveARestart(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	mgr := NewSessionManagerWithStore(persistedFactory(t, st), st)
	srv := identityServer(t, mgr)
	alice := userClient(srv, "alice")

	id := mustCreate(t, ctx, alice)
	if _, err := alice.Submit(ctx, connect.NewRequest(&webv1.SubmitRequest{SessionId: id, Input: "Plan a trip"})); err != nil {
		t.Fatal(err)
	}
	before := find(webSessions(t, ctx, alice), id)
	if err := mgr.SetTitle(ctx, id, "Trip"); err != nil {
		t.Fatal(err)
	}

	restarted := identityServer(t, NewSessionManagerWithStore(persistedFactory(t, st), st))
	after := find(webSessions(t, ctx, userClient(restarted, "alice")), id)
	if after == nil {
		t.Fatal("the session is gone after a restart")
	}
	if after.GetTitle() != "Trip" || after.GetOwner() != "alice" {
		t.Errorf("after a restart: title %q, owner %q, want Trip and alice", after.GetTitle(), after.GetOwner())
	}
	if !after.GetCreatedAt().AsTime().Equal(before.GetCreatedAt().AsTime()) || !after.GetUpdatedAt().AsTime().Equal(before.GetUpdatedAt().AsTime()) {
		t.Errorf("times changed across a restart: %v/%v then %v/%v",
			before.GetCreatedAt().AsTime(), before.GetUpdatedAt().AsTime(), after.GetCreatedAt().AsTime(), after.GetUpdatedAt().AsTime())
	}
}

func TestTitleFrom(t *testing.T) {
	for in, want := range map[string]string{
		"":                "",
		"   \n  ":         "",
		"hello":           "hello",
		"  first\nsecond": "first",
	} {
		if got := titleFrom(in); got != want {
			t.Errorf("titleFrom(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSessionManagerSubmitSetsTheDefaultTitle(t *testing.T) {
	ctx := context.Background()
	turn := chakratest.StubTurn{Text: "ok", FinishReason: "stop"}
	mgr := NewSessionManager(func(context.Context) (*host.App, error) { return stubApp(t, turn), nil })
	t.Cleanup(mgr.CloseAll)
	id, _, err := mgr.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := mgr.Info(ctx, id)

	time.Sleep(10 * time.Millisecond)
	res, err := mgr.Submit(ctx, SubmitRequest{SessionID: id, Input: "Plan a trip to Lisbon\nwith a day in Sintra",
		Options: host.TurnOptions{ClientMessageID: "c-1"}})
	if err != nil || res.Steered {
		t.Fatalf("Submit = %+v, %v; want a turn run", res, err)
	}
	after, _ := mgr.Info(ctx, id)
	if after.Title != "Plan a trip to Lisbon" {
		t.Errorf("title = %q, want the first line of the first message", after.Title)
	}
	if !after.UpdatedAt.After(before.UpdatedAt) {
		t.Errorf("UpdatedAt %v did not move past %v", after.UpdatedAt, before.UpdatedAt)
	}
	if _, err := mgr.Submit(ctx, SubmitRequest{SessionID: "nope", Input: "hi"}); err != ErrSessionNotFound {
		t.Errorf("Submit to an unknown session = %v, want ErrSessionNotFound", err)
	}
}
