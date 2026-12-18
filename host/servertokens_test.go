package host

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/client"
	"github.com/panyam/mcpkit/core"
	"github.com/panyam/mcpkit/server"
	"github.com/panyam/mcpkit/testutil"
)

// bearerRecorder is an MCP server that refuses a request with no bearer token
// and records each token it saw.
type bearerRecorder struct {
	mu   sync.Mutex
	seen map[string]bool
}

func startBearerRecorder(t *testing.T) (*httptest.Server, *bearerRecorder) {
	t.Helper()
	rec := &bearerRecorder{seen: map[string]bool{}}
	inner := testutil.NewTestServer().Handler(server.WithStreamableHTTP(true))
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || tok == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		rec.mu.Lock()
		rec.seen[tok] = true
		rec.mu.Unlock()
		inner.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts, rec
}

func (r *bearerRecorder) saw(tok string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.seen[tok]
}

type staticToken string

func (s staticToken) Token() (string, error) { return string(s), nil }

func tokenFor(id, tok string) func(string) core.TokenSource {
	return func(serverID string) core.TokenSource {
		if serverID != id {
			return nil
		}
		return staticToken(tok)
	}
}

func TestEachAppSendsItsOwnServerToken(t *testing.T) {
	ts, rec := startBearerRecorder(t)
	cfg := testConfig(ts.URL)
	var out strings.Builder
	for _, tok := range []string{"alice-token", "bob-token"} {
		app, err := NewApp(cfg, &out, strings.NewReader(""),
			WithProvider(chakratest.NewStubProvider()), WithServerTokens(tokenFor("test", tok)))
		if err != nil {
			t.Fatal(err)
		}
		if s, _ := app.servers.group.State("test"); s != client.StateReady {
			t.Errorf("%s: server state %v, want ready", tok, s)
		}
		app.Close()
	}
	for _, tok := range []string{"alice-token", "bob-token"} {
		if !rec.saw(tok) {
			t.Errorf("the server never saw %s", tok)
		}
	}
}

func TestAServerTokenReplacesTheAuthConfig(t *testing.T) {
	ts, rec := startBearerRecorder(t)
	t.Setenv("AC_ST_BEARER", "env-token")
	cfg := testConfig(ts.URL)
	cfg.Servers[0].Auth = &AuthConfig{Type: "bearer", TokenEnv: "AC_ST_BEARER"}
	app, err := NewApp(cfg, &strings.Builder{}, strings.NewReader(""),
		WithProvider(chakratest.NewStubProvider()), WithServerTokens(tokenFor("test", "alice-token")))
	if err != nil {
		t.Fatal(err)
	}
	app.Close()
	if !rec.saw("alice-token") || rec.saw("env-token") {
		t.Errorf("want only alice-token on the wire, saw alice-token=%v env-token=%v", rec.saw("alice-token"), rec.saw("env-token"))
	}
}

func TestANilServerTokenLeavesTheAuthConfig(t *testing.T) {
	ts, rec := startBearerRecorder(t)
	t.Setenv("AC_ST_BEARER", "env-token")
	cfg := testConfig(ts.URL)
	cfg.Servers[0].Auth = &AuthConfig{Type: "bearer", TokenEnv: "AC_ST_BEARER"}
	app, err := NewApp(cfg, &strings.Builder{}, strings.NewReader(""),
		WithProvider(chakratest.NewStubProvider()), WithServerTokens(tokenFor("other", "alice-token")))
	if err != nil {
		t.Fatal(err)
	}
	app.Close()
	if !rec.saw("env-token") {
		t.Error("a server with no token source must keep its bearer AuthConfig")
	}
}
