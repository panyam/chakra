package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/server/gen/go/chakra/web/v1/webv1connect"
	"github.com/panyam/chakra/store"
	"github.com/panyam/mcpkit/core"
	"google.golang.org/protobuf/proto"
)

// ListSessions was ListRuns until v0.10.1. ListRunsResponse still has the
// old reply's fields, so it stands for a client from then.
func TestAnOldListSessionsClientReadsAnEmptyReply(t *testing.T) {
	b, err := proto.Marshal(&webv1.ListSessionsResponse{Sessions: []*webv1.Session{{SessionId: "a", Title: "Trip"}}})
	if err != nil {
		t.Fatal(err)
	}
	var old webv1.ListRunsResponse
	if err := proto.Unmarshal(b, &old); err != nil {
		t.Fatal(err)
	}
	if len(old.GetRuns()) != 0 || old.GetHasMore() || old.GetActiveRunId() != "" {
		t.Errorf("an old client reads %v, want nothing", &old)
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
