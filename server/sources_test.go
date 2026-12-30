package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/server/gen/go/chakra/web/v1/webv1connect"
	"github.com/panyam/chakra/store"
)

var (
	apiSource = Source{ID: "/w/api", Name: "api", Detail: "/w/api", Branch: "main"}
	appSource = Source{ID: "/w/app", Name: "app", Detail: "/w/app"}
)

// sourced is a coding profile over st that offers have, and records the
// sources of each build.
func sourced(st agent.RunStore, built *[][]string, have ...Source) Profile {
	p := (&recordingProfile{}).profile(st)
	build := p.Build
	p.Sources = func(context.Context) []Source { return have }
	p.Build = func(ctx context.Context, spec SessionSpec) (*host.App, error) {
		*built = append(*built, spec.Sources)
		return build(ctx, spec)
	}
	return p
}

func sourceServer(t *testing.T, st agent.RunStore, opts ...Option) webv1connect.HostServiceClient {
	t.Helper()
	mgr := NewSessionManagerWithStore(persistedFactory(t, st), st)
	srv := httptest.NewServer(HandlerWithSessions(mgr, opts...))
	t.Cleanup(srv.Close)
	t.Cleanup(mgr.CloseAll)
	return webv1connect.NewHostServiceClient(srv.Client(), srv.URL)
}

func TestCreateSessionPicksItsSources(t *testing.T) {
	for _, c := range []struct {
		name      string
		have      []Source
		ask, want []string
		code      connect.Code // 0 when it is created
	}{
		{"both, in the caller's order", []Source{apiSource, appSource}, []string{"/w/app", "/w/api"}, []string{"/w/app", "/w/api"}, 0},
		{"one of two", []Source{apiSource, appSource}, []string{"/w/app"}, []string{"/w/app"}, 0},
		{"a repeat counts once", []Source{apiSource, appSource}, []string{"/w/app", "/w/app"}, []string{"/w/app"}, 0},
		{"the only one, unasked", []Source{apiSource}, nil, []string{"/w/api"}, 0},
		{"a profile with none", nil, nil, nil, 0},
		{"none of several", []Source{apiSource, appSource}, nil, nil, connect.CodeInvalidArgument},
		{"one it doesn't have", []Source{apiSource}, []string{"/w/api", "/etc"}, nil, connect.CodeInvalidArgument},
		{"one, from a profile with none", nil, []string{"/etc"}, nil, connect.CodeInvalidArgument},
	} {
		t.Run(c.name, func(t *testing.T) {
			var built [][]string
			st := store.NewInMemoryRunStore()
			client := sourceServer(t, st, WithProfile(sourced(st, &built, c.have...)))
			_, err := client.CreateSession(context.Background(), connect.NewRequest(&webv1.CreateSessionRequest{Profile: "coding", SourceIds: c.ask}))
			if c.code != 0 {
				if connect.CodeOf(err) != c.code || len(built) != 0 {
					t.Fatalf("err = %v, built %v, want %v and no build", err, built, c.code)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(built) != 1 || !slices.Equal(built[0], c.want) {
				t.Errorf("built on %v, want %v", built, c.want)
			}
		})
	}
	var built [][]string
	client := sourceServer(t, store.NewInMemoryRunStore(), WithProfile(sourced(nil, &built, apiSource)))
	if _, err := client.CreateSession(context.Background(), connect.NewRequest(&webv1.CreateSessionRequest{SourceIds: []string{"/w/api"}})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("a chat session with a source: err = %v", err)
	}
}

// After a restart a session is rebuilt on what it was created with. When the
// server no longer lists one of them, the session is still in the list and
// opening it says why it can't.
func TestSourcesSurviveARestart(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	var built [][]string
	client := sourceServer(t, st, WithProfile(sourced(st, &built, apiSource, appSource)))
	res, err := client.CreateSession(ctx, connect.NewRequest(&webv1.CreateSessionRequest{Profile: "coding", SourceIds: []string{"/w/app", "/w/api"}}))
	if err != nil {
		t.Fatal(err)
	}
	id := res.Msg.GetSessionId()
	status := func(c webv1connect.HostServiceClient, id string) error {
		_, err := c.GetStatus(ctx, connect.NewRequest(&webv1.GetStatusRequest{SessionId: id}))
		return err
	}
	names := func(c webv1connect.HostServiceClient) string {
		t.Helper()
		var out []string
		for _, s := range find(listSessions(t, ctx, c), id).GetSources() {
			out = append(out, s.GetName())
		}
		return strings.Join(out, " ")
	}
	if got := names(client); got != "app api" {
		t.Errorf("listed with %q before the restart", got)
	}

	built = nil
	again := sourceServer(t, st, WithProfile(sourced(st, &built, apiSource, appSource)))
	if got := names(again); got != "app api" {
		t.Errorf("listed with %q after the restart", got)
	}
	if err := status(again, id); err != nil {
		t.Fatal(err)
	}
	if len(built) != 1 || !slices.Equal(built[0], []string{"/w/app", "/w/api"}) {
		t.Errorf("rebuilt on %v", built)
	}

	built = nil
	fewer := sourceServer(t, st, WithProfile(sourced(st, &built, apiSource)))
	err = status(fewer, id)
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "/w/app") || strings.Contains(err.Error(), "/w/api") {
		t.Errorf("without app: err = %v, want FailedPrecondition naming /w/app", err)
	}
	if got := names(fewer); got != "app api" {
		t.Errorf("without app it is listed with %q", got)
	}
	if err := status(fewer, "coding-nope"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("an unknown session: err = %v, want NotFound", err)
	}
	if len(built) != 0 {
		t.Errorf("built %v for sessions that can't open", built)
	}
}

func TestListProfilesReturnsSourcesToASignedInCaller(t *testing.T) {
	who := func(r *http.Request) (string, error) { return r.Header.Get("X-User"), nil }
	var built [][]string
	prof := WithProfile(sourced(nil, &built, apiSource, appSource))
	for _, c := range []struct {
		name, user string
		opts       []Option
		want       int
	}{
		{"no sign-in needed", "", []Option{prof}, 2},
		{"signed in", "ann", []Option{prof, WithIdentity(who)}, 2},
		{"not signed in", "", []Option{prof, WithIdentity(who)}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			req := connect.NewRequest(&webv1.ListProfilesRequest{})
			req.Header().Set("X-User", c.user)
			res, err := sourceServer(t, store.NewInMemoryRunStore(), c.opts...).ListProfiles(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			got := res.Msg.GetProfiles()[1].GetSources()
			if len(got) != c.want {
				t.Fatalf("sources = %v, want %d", got, c.want)
			}
			if c.want > 0 && (got[0].GetId() != "/w/api" || got[0].GetName() != "api" || got[0].GetDetail() != "/w/api" || got[0].GetBranch() != "main") {
				t.Errorf("first source = %v", got[0])
			}
		})
	}
}

// Chat sessions have the server's folders, and a coding session has its own.
func TestListSessionsGivesChatSessionsTheServersFolders(t *testing.T) {
	st := store.NewInMemoryRunStore()
	var built [][]string
	client := sourceServer(t, st, WithProfile(sourced(st, &built, apiSource)), WithChatSources(Source{ID: "/w/app", Name: "app"}))
	ctx := context.Background()
	for _, profile := range []string{"", "coding"} {
		if _, err := client.CreateSession(ctx, connect.NewRequest(&webv1.CreateSessionRequest{Profile: profile})); err != nil {
			t.Fatal(err)
		}
	}
	resp, err := client.ListSessions(ctx, connect.NewRequest(&webv1.ListSessionsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, s := range resp.Msg.GetSessions() {
		for _, src := range s.GetSources() {
			got[s.GetProfile()] += src.GetId() + " " + src.GetName()
		}
	}
	if len(got) != 2 || got[""] != "/w/app app" || got["coding"] != "/w/api api" {
		t.Errorf("sources = %v", got)
	}
}
