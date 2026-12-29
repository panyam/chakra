package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/server/gen/go/chakra/web/v1/webv1connect"
	"github.com/panyam/chakra/store"
	"github.com/panyam/mcpkit/core"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

// Until v0.10.1 ListSessions returned a session's runs, in fields 1 to 3. A
// client from then must find nothing in those fields of the new reply.
func TestListSessionsReplyLeavesTheOldFieldsEmpty(t *testing.T) {
	b, err := proto.Marshal(&webv1.ListSessionsResponse{Sessions: []*webv1.Session{{SessionId: "a", Title: "Trip"}}, NextPageToken: "next"})
	if err != nil {
		t.Fatal(err)
	}
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			t.Fatal(protowire.ParseError(n))
		}
		if num <= 3 {
			t.Errorf("the reply uses field %d", num)
		}
		b = b[n+protowire.ConsumeFieldValue(num, typ, b[n:]):]
	}
}

func TestListRunsInPages(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	app, err := persistedFactory(t, st)(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	srv := httptest.NewServer(Handler(app))
	t.Cleanup(srv.Close)
	c := webv1connect.NewHostServiceClient(srv.Client(), srv.URL)
	if _, err := c.Submit(ctx, connect.NewRequest(&webv1.SubmitRequest{Input: "hi"})); err != nil {
		t.Fatal(err)
	}
	parent := app.RunID()
	if _, err := st.SetRunLabels(ctx, agent.SetRunLabelsRequest{RunID: parent, Labels: map[string]string{"team": "maps"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ForkRun(ctx, agent.ForkRunRequest{RunID: parent, NewRunID: "fork", AtMessage: 1}); err != nil {
		t.Fatal(err)
	}
	for i := range agent.DefaultListRunsLimit {
		if _, err := st.CreateRun(ctx, agent.CreateRunRequest{RunID: fmt.Sprintf("run-%03d", i)}); err != nil {
			t.Fatal(err)
		}
	}

	got := map[string]*webv1.RunInfo{}
	pages, cursor := 0, ""
	for ; pages < 5 && (pages == 0 || cursor != ""); pages++ {
		res, err := c.ListRuns(ctx, connect.NewRequest(&webv1.ListRunsRequest{Cursor: cursor}))
		if err != nil {
			t.Fatal(err)
		}
		if res.Msg.GetActiveRunId() != parent {
			t.Errorf("active run = %q, want %q", res.Msg.GetActiveRunId(), parent)
		}
		for _, r := range res.Msg.GetRuns() {
			got[r.GetRunId()] = r
		}
		cursor = res.Msg.GetNextCursor()
	}
	if want := agent.DefaultListRunsLimit + 2; pages != 2 || len(got) != want {
		t.Fatalf("%d pages with %d runs, want 2 with %d", pages, len(got), want)
	}
	if p := got[parent]; p.GetMessageCount() != 2 || p.GetLabels()["team"] != "maps" || p.GetCreatedAt() == nil || p.GetUpdatedAt() == nil {
		t.Errorf("the session's run = %v, want 2 messages, its label and its times", p)
	}
	if f := got["fork"]; f.GetParentId() != parent || f.GetForkPoint() != 1 {
		t.Errorf("the fork = %v, want one message copied from %s", f, parent)
	}
}

func TestListSessionsShowsWhatEachSessionIsDoing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := store.NewInMemoryRunStore()
	if _, err := st.CreateRun(ctx, agent.CreateRunRequest{RunID: "from-last-week"}); err != nil {
		t.Fatal(err)
	}
	mgr := NewSessionManagerWithStore(func(context.Context) (*host.App, error) { return askGatedApp(t), nil }, st)
	mgr.SetDefault(askGatedApp(t))
	srv := httptest.NewServer(HandlerWithSessions(mgr))
	t.Cleanup(srv.Close)
	t.Cleanup(mgr.CloseAll)
	c := webv1connect.NewHostServiceClient(srv.Client(), srv.URL)
	check := func(when string, want webv1.SessionStatus) {
		t.Helper()
		list := listSessions(t, ctx, c)
		if got := find(list, DefaultSessionID).GetStatus(); got != want {
			t.Errorf("%s: %v, want %v", when, got, want)
		}
		if got := find(list, "from-last-week").GetStatus(); got != webv1.SessionStatus_SESSION_STATUS_IDLE {
			t.Errorf("%s: a session that isn't loaded is %v, want idle", when, got)
		}
	}
	check("before a turn", webv1.SessionStatus_SESSION_STATUS_IDLE)

	w := startWatch(t, ctx, c)
	done := make(chan error, 1)
	go func() {
		_, err := c.Submit(ctx, connect.NewRequest(&webv1.SubmitRequest{Input: "go"}))
		done <- err
	}()
	ask := w.waitForKind(t, string(host.HostElicitRequest))
	check("while it asks", webv1.SessionStatus_SESSION_STATUS_WAITING)
	var ev host.HostEvent
	if err := json.Unmarshal(ask.GetPayload(), &ev); err != nil {
		t.Fatal(err)
	}
	yes, _ := json.Marshal(core.ElicitationResult{Action: "accept", Content: map[string]any{"confirm": true}})
	if _, err := c.RespondToAsk(ctx, connect.NewRequest(&webv1.RespondToAskRequest{AskId: ev.AskID, Result: yes, By: "test"})); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	check("after the turn", webv1.SessionStatus_SESSION_STATUS_IDLE)
}

func TestListSessionsShowsARunningTurn(t *testing.T) {
	ctx := context.Background()
	prov := newHoldProvider(chakratest.StubTurn{Text: "ok", FinishReason: "stop"})
	app, err := host.NewApp(&host.Config{Model: host.ModelConfig{BaseURL: "http://stub", Model: "stub-model"}},
		io.Discard, strings.NewReader(""), host.WithProvider(prov))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	srv := httptest.NewServer(Handler(app))
	t.Cleanup(srv.Close)
	c := webv1connect.NewHostServiceClient(srv.Client(), srv.URL)
	done := make(chan error, 1)
	go func() {
		_, err := c.Submit(ctx, connect.NewRequest(&webv1.SubmitRequest{Input: "go"}))
		done <- err
	}()
	prov.waitStarted(t)
	if got := listSessions(t, ctx, c)[0].GetStatus(); got != webv1.SessionStatus_SESSION_STATUS_RUNNING {
		t.Errorf("during a turn: %v, want running", got)
	}
	close(prov.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestListSessionsInPages(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	srv := identityServer(t, NewSessionManagerWithStore(persistedFactory(t, st), st))
	alice, bob := userClient(srv, "alice"), userClient(srv, "bob")
	for range 5 {
		mustCreate(t, ctx, alice)
		mustCreate(t, ctx, bob)
	}
	all := sessionIDs(&webv1.ListSessionsResponse{Sessions: listSessions(t, ctx, alice)})
	if len(all) != 5 {
		t.Fatalf("with no page size, alice gets %d sessions, want her 5", len(all))
	}

	var paged []string
	var sizes []int
	token := ""
	for range 10 {
		res, err := alice.ListSessions(ctx, connect.NewRequest(&webv1.ListSessionsRequest{PageSize: 2, PageToken: token}))
		if err != nil {
			t.Fatal(err)
		}
		paged = append(paged, sessionIDs(res.Msg)...)
		sizes = append(sizes, len(res.Msg.GetSessions()))
		if token = res.Msg.GetNextPageToken(); token == "" {
			break
		}
	}
	if !slices.Equal(paged, all) || !slices.Equal(sizes, []int{2, 2, 1}) {
		t.Errorf("pages of %v = %v, want %v", sizes, paged, all)
	}

	for name, req := range map[string]*webv1.ListSessionsRequest{
		"a bad token":     {PageSize: 2, PageToken: "nonsense"},
		"a negative size": {PageSize: -1},
	} {
		if _, err := alice.ListSessions(ctx, connect.NewRequest(req)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s = %v, want InvalidArgument", name, err)
		}
	}
}

// Sessions can share a time, and some have none. A page boundary between
// them must not skip or repeat one.
func TestPageOfBreaksTiesByID(t *testing.T) {
	now := time.Now()
	infos := []SessionInfo{{ID: "a", UpdatedAt: now}, {ID: "b", UpdatedAt: now}, {ID: "c", UpdatedAt: now.Add(-time.Nanosecond)}, {ID: "d"}, {ID: "e"}}
	var got []string
	token := ""
	for range 10 {
		page, next, err := pageOf(infos, 1, token)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range page {
			got = append(got, i.ID)
		}
		if token = next; token == "" {
			break
		}
	}
	if want := []string{"a", "b", "c", "d", "e"}; !slices.Equal(got, want) {
		t.Errorf("one at a time = %v, want %v", got, want)
	}

	_, token, _ = pageOf(infos, 2, "")
	infos[2].UpdatedAt = now.Add(time.Minute)
	moved := []SessionInfo{infos[2], infos[0], infos[1], infos[3], infos[4]}
	page, _, _ := pageOf(moved, 2, token)
	if len(page) != 2 || page[0].ID != "d" || page[1].ID != "e" {
		t.Errorf("after c moved to the front, page 2 = %v, want d and e", page)
	}
}
