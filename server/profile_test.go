package server

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/server/gen/go/chakra/web/v1/webv1connect"
)

func modelApp(t *testing.T, model string) *host.App {
	t.Helper()
	cfg := &host.Config{Model: host.ModelConfig{BaseURL: "http://stub", Model: model}}
	app, err := host.NewApp(cfg, io.Discard, strings.NewReader(""), host.WithProvider(chakratest.NewStubProvider()))
	if err != nil {
		t.Fatal(err)
	}
	return app
}

func profileServer(t *testing.T, opts ...Option) (*httptest.Server, webv1connect.HostServiceClient) {
	t.Helper()
	mgr := NewSessionManager(func(context.Context) (*host.App, error) { return modelApp(t, "chat-model"), nil })
	mgr.SetDefault(modelApp(t, "chat-model"))
	t.Cleanup(mgr.CloseAll)
	srv := httptest.NewServer(HandlerWithSessions(mgr, opts...))
	t.Cleanup(srv.Close)
	return srv, webv1connect.NewHostServiceClient(srv.Client(), srv.URL)
}

var codingProfile = func(t *testing.T) Profile {
	return Profile{Name: "coding", Path: "/code/", Build: func(context.Context, SessionSpec) (*host.App, error) { return modelApp(t, "coding-model"), nil }}
}

// A CreateSession naming a profile gets that profile's App, and the session
// joins the same roster as chat sessions (#178).
func TestCreateSessionBuildsTheNamedProfile(t *testing.T) {
	_, client := profileServer(t, WithProfile(codingProfile(t)))
	ctx := context.Background()

	created, err := client.CreateSession(ctx, connect.NewRequest(&webv1.CreateSessionRequest{Profile: "coding"}))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.GetSessionId()
	st, err := client.GetStatus(ctx, connect.NewRequest(&webv1.GetStatusRequest{SessionId: id}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(st.Msg.GetModelLabel(), "coding-model") {
		t.Errorf("coding session's model label = %q", st.Msg.GetModelLabel())
	}
	chat, err := client.CreateSession(ctx, connect.NewRequest(&webv1.CreateSessionRequest{Profile: "chat"}))
	if err != nil {
		t.Fatal(err)
	}
	st, _ = client.GetStatus(ctx, connect.NewRequest(&webv1.GetStatusRequest{SessionId: chat.Msg.GetSessionId()}))
	if !strings.Contains(st.Msg.GetModelLabel(), "chat-model") {
		t.Errorf("profile chat built %q, want the default factory's", st.Msg.GetModelLabel())
	}
	list, err := client.ListSessions(ctx, connect.NewRequest(&webv1.ListSessionsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if ids := sessionIDs(list.Msg); !slices.Contains(ids, id) || !slices.Contains(ids, chat.Msg.GetSessionId()) {
		t.Errorf("ListSessions = %v, want both the coding and the chat session", ids)
	}
}

func TestCreateSessionRefusesAnUnknownOrFailingProfile(t *testing.T) {
	failing := Profile{Name: "broken", Build: func(context.Context, SessionSpec) (*host.App, error) { return nil, errors.New("needs OPENAI_API_KEY") }}
	_, client := profileServer(t, WithProfile(codingProfile(t)), WithProfile(failing))
	ctx := context.Background()

	_, err := client.CreateSession(ctx, connect.NewRequest(&webv1.CreateSessionRequest{Profile: "review"}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "have chat, coding, broken") {
		t.Errorf("unknown profile: err = %v, want InvalidArgument listing the profiles", err)
	}
	_, err = client.CreateSession(ctx, connect.NewRequest(&webv1.CreateSessionRequest{Profile: "broken"}))
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "needs OPENAI_API_KEY") {
		t.Errorf("failing profile: err = %v, want FailedPrecondition with the build's reason", err)
	}
}

// The key in a provider would reach a server that has no use for it, and the
// session would run on another model than the one asked for.
func TestCreateSessionRefusesAProviderItWontUse(t *testing.T) {
	app := func(context.Context) (*host.App, error) {
		return host.NewApp(&host.Config{Model: host.ModelConfig{BaseURL: "http://unused", Model: "m"}}, io.Discard, strings.NewReader(""),
			host.WithProvider(chakratest.NewStubProvider()))
	}
	mgr := NewSessionManager(app)
	defer mgr.CloseAll()
	srv := httptest.NewServer(HandlerWithSessions(mgr, WithProfile(Profile{
		Name: "coding", Build: func(ctx context.Context, _ SessionSpec) (*host.App, error) { return app(ctx) },
	})))
	defer srv.Close()
	client := webv1connect.NewHostServiceClient(srv.Client(), srv.URL)
	for _, profile := range []string{"", "coding"} {
		_, err := client.CreateSession(context.Background(), connect.NewRequest(&webv1.CreateSessionRequest{
			Profile: profile, Provider: &webv1.ProviderSpec{Type: "openai", ApiKey: "sk-secret"},
		}))
		if connect.CodeOf(err) != connect.CodeInvalidArgument || strings.Contains(err.Error(), "sk-secret") {
			t.Errorf("profile %q: err = %v, want InvalidArgument without the key", profile, err)
		}
	}
	if n := len(mgr.Sessions(context.Background())); n != 0 {
		t.Errorf("%d sessions were made", n)
	}
}
