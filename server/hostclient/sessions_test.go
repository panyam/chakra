package hostclient_test

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/server"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/server/hostclient"
	"github.com/panyam/chakra/store"
)

func sessionsClient(t *testing.T) *hostclient.Client {
	t.Helper()
	st := store.NewInMemoryRunStore()
	mgr := server.NewSessionManagerWithStore(func(context.Context) (*host.App, error) {
		return host.NewApp(&host.Config{Model: host.ModelConfig{BaseURL: "http://stub", Model: "m"}}, io.Discard, strings.NewReader(""),
			host.WithProvider(chakratest.NewStubProvider(chakratest.StubTurn{Text: "ok", FinishReason: "stop"})), host.WithRunStore(st))
	}, st)
	c, stop := hostclient.InProcess(server.HandlerWithSessions(mgr), hostclient.Options{RetryDelay: fast})
	t.Cleanup(func() { stop(); mgr.CloseAll() })
	return c
}

func ids(l []*webv1.Session) (out []string) {
	for _, s := range l {
		out = append(out, s.GetSessionId())
	}
	return out
}

func TestRenameCloseAndDeleteASession(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c := sessionsClient(t)
	a, err := c.CreateSession(ctx, hostclient.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetTitle(ctx, "Lisbon trip"); err != nil {
		t.Fatal(err)
	}
	if err := a.SetTitle(ctx, "two\nlines"); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("a title of two lines = %v, want InvalidArgument", err)
	}
	if err := a.Close(ctx); err != nil {
		t.Fatal(err)
	}
	list, err := c.Sessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Title != "Lisbon trip" || list[0].GetStatus() != webv1.SessionStatus_SESSION_STATUS_IDLE {
		t.Errorf("after Close = %+v, want the renamed session still listed, idle", list)
	}
	if err := a.Delete(ctx); err != nil {
		t.Fatal(err)
	}
	if list, err = c.Sessions(ctx); err != nil || len(list) != 0 {
		t.Errorf("after Delete = %+v, %v, want none", list, err)
	}
	if err := a.Delete(ctx); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("a second Delete = %v, want NotFound", err)
	}
}

func TestListSessionsPageByPage(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c := sessionsClient(t)
	for range 3 {
		if _, err := c.CreateSession(ctx, hostclient.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	all, err := c.Sessions(ctx)
	if err != nil || len(all) != 3 {
		t.Fatalf("Sessions = %v, %v", all, err)
	}
	first, err := c.ListSessions(ctx, hostclient.ListSessionsOptions{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	last, err := c.ListSessions(ctx, hostclient.ListSessionsOptions{Limit: 2, After: first.Next})
	if err != nil {
		t.Fatal(err)
	}
	if got := append(ids(first.Sessions), ids(last.Sessions)...); len(first.Sessions) != 2 || last.Next != "" || !slices.Equal(got, ids(all)) {
		t.Errorf("pages = %v then %v (next %q), want %v", ids(first.Sessions), ids(last.Sessions), last.Next, ids(all))
	}
}

func TestSessionsShowsOneWaitingForApproval(t *testing.T) {
	f := newApp(t, true)
	c, stop := hostclient.InProcess(server.Handler(f.app), hostclient.Options{RetryDelay: fast})
	t.Cleanup(stop)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s := c.Session("")
	remote := follow(t, s, hostclient.EventOptions{})
	go func() { _, _ = s.Submit(ctx, "go", hostclient.SubmitOptions{}) }()
	remote.wait(t, "approval prompt", seen(host.HostElicitRequest))
	list, err := c.Sessions(ctx)
	if err != nil || len(list) != 1 || list[0].GetStatus() != webv1.SessionStatus_SESSION_STATUS_WAITING {
		t.Errorf("Sessions = %+v, %v, want one that waits", list, err)
	}
}
