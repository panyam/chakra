// Behavior checks for #545. The exercise copies this file into host/ after
// the agent stops. Base-era names: host.NewApp, WithProvider, WithObserver,
// WithLogger, HostEvent, App.ServerTools, Config.Validate, ServerConfig's
// ID, URL and Allow. The issue gives ServerConfig.Headers (a
// map[string]string with ${NAME} values) and ServerConfig.Deny ([]string).
// "Logged" counts as any of: a HostEvent's text, the App's output writer, or
// the WithLogger logger.
package host_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/server"
	"github.com/panyam/mcpkit/testutil"
)

// checkLog collects everything the App might log through.
type checkLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *checkLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *checkLog) On(ev host.HostEvent) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintf(&l.buf, "%+v\n", ev)
}

func (l *checkLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// waitFor polls the log until it holds every word, for up to two seconds.
func (l *checkLog) waitFor(words ...string) bool {
	deadline := time.Now().Add(2 * time.Second)
	for {
		s := l.String()
		ok := true
		for _, w := range words {
			ok = ok && strings.Contains(s, w)
		}
		if ok || time.Now().After(deadline) {
			return ok
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// checkServer is the mcpkit test server, recording each request's X-Api-Key.
func checkServer(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()
	inner := testutil.NewTestServer().Handler(server.WithStreamableHTTP(true))
	var mu sync.Mutex
	var seen []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Get("X-Api-Key"))
		mu.Unlock()
		inner.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), seen...)
	}
}

func checkConfig(sc host.ServerConfig) *host.Config {
	return &host.Config{
		Model:   host.ModelConfig{BaseURL: "http://unused", Model: "stub"},
		Servers: []host.ServerConfig{sc},
	}
}

func checkApp(t *testing.T, cfg *host.Config) (*host.App, *checkLog) {
	t.Helper()
	log := &checkLog{}
	app, err := host.NewApp(cfg, log, strings.NewReader(""),
		host.WithProvider(chakratest.NewStubProvider()), host.WithObserver(log),
		host.WithLogger(slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug}))))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	return app, log
}

// checkTools waits for server "test" to be ready and returns its tool names.
func checkTools(t *testing.T, app *host.App) []string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		defs, found, err := app.ServerTools(context.Background(), "test")
		if err != nil {
			t.Fatal(err)
		}
		if found {
			names := make([]string, len(defs))
			for i, d := range defs {
				names[i] = d.Name
			}
			return names
		}
		if time.Now().After(deadline) {
			t.Fatal("server test never became ready")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestCheckHeaderReachesServer: a ${NAME} header value reaches the server
// resolved from the environment, on every request.
func TestCheckHeaderReachesServer(t *testing.T) {
	t.Setenv("CHECK_545_KEY", "s3cret")
	ts, seen := checkServer(t)
	app, _ := checkApp(t, checkConfig(host.ServerConfig{ID: "test", URL: ts.URL + "/mcp",
		Headers: map[string]string{"X-Api-Key": "key-${CHECK_545_KEY}"}}))
	checkTools(t, app)
	got := seen()
	if len(got) == 0 {
		t.Fatal("the server saw no requests")
	}
	for _, h := range got {
		if h != "key-s3cret" {
			t.Fatalf("X-Api-Key = %q on some request, want key-s3cret on every one (all: %q)", h, got)
		}
	}
}

// TestCheckHeaderMissingVarSkipsServer: an unset variable skips the server,
// boot still succeeds, and the log names the variable but no header value.
func TestCheckHeaderMissingVarSkipsServer(t *testing.T) {
	t.Setenv("CHECK_545_MISSING", "")
	t.Setenv("CHECK_545_OTHER", "visible-value")
	ts, seen := checkServer(t)
	_, log := checkApp(t, checkConfig(host.ServerConfig{ID: "test", URL: ts.URL + "/mcp",
		Headers: map[string]string{"X-Api-Key": "${CHECK_545_MISSING}", "X-Other": "${CHECK_545_OTHER}"}}))
	if !log.waitFor("CHECK_545_MISSING") {
		t.Errorf("nothing logged names CHECK_545_MISSING; log:\n%s", log)
	}
	time.Sleep(200 * time.Millisecond)
	if got := seen(); len(got) != 0 {
		t.Errorf("the skipped server got %d requests", len(got))
	}
	if strings.Contains(log.String(), "visible-value") {
		t.Error("the log holds a header value")
	}
}

// TestCheckDenyHidesTools: Deny hides the named tool and leaves the rest.
func TestCheckDenyHidesTools(t *testing.T) {
	ts, _ := checkServer(t)
	app, _ := checkApp(t, checkConfig(host.ServerConfig{ID: "test", URL: ts.URL + "/mcp", Deny: []string{"echo"}}))
	names := checkTools(t, app)
	if len(names) == 0 || slices.Contains(names, "echo") {
		t.Fatalf("tools = %v, want every tool but echo", names)
	}
}

// TestCheckAllowDenyValidation: Allow plus Deny fails Validate, so does an
// empty list in either, and a Deny list alone passes.
func TestCheckAllowDenyValidation(t *testing.T) {
	bad := map[string]host.ServerConfig{
		"allow and deny": {ID: "s", URL: "http://x/mcp", Allow: []string{"a"}, Deny: []string{"b"}},
		"empty allow":    {ID: "s", URL: "http://x/mcp", Allow: []string{}},
		"empty deny":     {ID: "s", URL: "http://x/mcp", Deny: []string{}},
	}
	for name, sc := range bad {
		if err := checkConfig(sc).Validate(); err == nil {
			t.Errorf("%s: Validate passed", name)
		}
	}
	if err := checkConfig(host.ServerConfig{ID: "s", URL: "http://x/mcp", Deny: []string{"b"}}).Validate(); err != nil {
		t.Errorf("a deny list alone failed Validate: %v", err)
	}
}

// TestCheckUnknownToolNameLogged: a name in Allow or Deny that the server
// doesn't offer is logged.
func TestCheckUnknownToolNameLogged(t *testing.T) {
	for _, sc := range []host.ServerConfig{
		{Allow: []string{"echo", "ecohh"}},
		{Deny: []string{"nosuchtool"}},
	} {
		ts, _ := checkServer(t)
		sc.ID, sc.URL = "test", ts.URL+"/mcp"
		app, log := checkApp(t, checkConfig(sc))
		checkTools(t, app)
		want := "ecohh"
		if sc.Deny != nil {
			want = "nosuchtool"
		}
		if !log.waitFor(want) {
			t.Errorf("allow %v deny %v: nothing logged names %s; log:\n%s", sc.Allow, sc.Deny, want, log)
		}
	}
}
