package host

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/client"
	"github.com/panyam/mcpkit/server"
	"github.com/panyam/mcpkit/testutil"
)

// headerServer is a test MCP server that records the X-Api-Key header of
// each request.
func headerServer(t *testing.T) (*httptest.Server, func() []string) {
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

type warnings struct {
	mu   sync.Mutex
	errs []string
}

func (w *warnings) On(ev HostEvent) {
	if ev.Kind == HostSessionWarn {
		w.mu.Lock()
		w.errs = append(w.errs, ev.Err)
		w.mu.Unlock()
	}
}

func (w *warnings) all() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return strings.Join(w.errs, "\n")
}

func TestServerHeadersReachTheServer(t *testing.T) {
	t.Setenv("CHAKRA_TEST_API_KEY", "s3cret")
	ts, seen := headerServer(t)
	cfg := testConfig(ts.URL)
	cfg.Servers[0].Headers = map[string]string{"X-Api-Key": "key-${CHAKRA_TEST_API_KEY}"}
	app, err := NewApp(cfg, &strings.Builder{}, strings.NewReader(""), WithProvider(chakratest.NewStubProvider()))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if s, _ := app.servers.group.State("test"); s != client.StateReady {
		t.Fatalf("server state = %v, want ready", s)
	}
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

func TestServerHeaderWithAMissingVariableSkipsTheServer(t *testing.T) {
	t.Setenv("CHAKRA_TEST_API_KEY", "")
	t.Setenv("CHAKRA_TEST_OTHER", "visible-value")
	ts, seen := headerServer(t)
	cfg := testConfig(ts.URL)
	cfg.Servers[0].Headers = map[string]string{"X-Api-Key": "${CHAKRA_TEST_API_KEY}", "X-Other": "${CHAKRA_TEST_OTHER}"}
	warn := &warnings{}
	app, err := NewApp(cfg, &strings.Builder{}, strings.NewReader(""), WithProvider(chakratest.NewStubProvider()), WithObserver(warn))
	if err != nil {
		t.Fatalf("a skipped optional server failed boot: %v", err)
	}
	defer app.Close()
	if got := seen(); len(got) != 0 {
		t.Fatalf("the skipped server got %d requests", len(got))
	}
	msg := warn.all()
	if !strings.Contains(msg, "CHAKRA_TEST_API_KEY") || !strings.Contains(msg, "test") {
		t.Fatalf("warning %q doesn't name the server and the variable", msg)
	}
	if strings.Contains(msg, "visible-value") {
		t.Fatalf("warning %q leaks a header value", msg)
	}
}

func TestRequiredServerWithAMissingHeaderVariableFailsBoot(t *testing.T) {
	t.Setenv("CHAKRA_TEST_API_KEY", "")
	ts, _ := headerServer(t)
	cfg := testConfig(ts.URL)
	cfg.Servers[0].Required = true
	cfg.Servers[0].Headers = map[string]string{"X-Api-Key": "${CHAKRA_TEST_API_KEY}"}
	_, err := NewApp(cfg, &strings.Builder{}, strings.NewReader(""), WithProvider(chakratest.NewStubProvider()))
	if err == nil || !strings.Contains(err.Error(), "CHAKRA_TEST_API_KEY") {
		t.Fatalf("err = %v, want a boot failure naming CHAKRA_TEST_API_KEY", err)
	}
}

func TestResolveHeadersSubstitutesOnlyTheBracedForm(t *testing.T) {
	env := map[string]string{"A": "1", "B": "2"}
	got, missing := resolveHeaders(map[string]string{"H": "x-${A}-$B-${B}"}, func(k string) string { return env[k] })
	if missing != "" || got["H"] != "x-1-$B-2" {
		t.Fatalf("got %q (missing %q), want x-1-$B-2", got["H"], missing)
	}
}

func TestHeadersOnACommandServerFailValidation(t *testing.T) {
	cfg := &Config{
		Model:   ModelConfig{BaseURL: "http://unused", Model: "stub"},
		Servers: []ServerConfig{{ID: "cmd", Command: "true", Headers: map[string]string{"X": "y"}}},
	}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "headers") {
		t.Fatalf("Validate = %v, want an error about headers", err)
	}
}
