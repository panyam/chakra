package host

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/server"
	"github.com/panyam/mcpkit/testutil"
)

// delayedServer serves mcpkit's test server, whose tool is echo, after
// holding every request until ready closes. A request still held after
// giveUp gets a 503. The client can't abort a connect in flight when the
// App closes, so a server that held requests forever would hang Close.
func delayedServer(t *testing.T, ready <-chan struct{}, giveUp time.Duration) *httptest.Server {
	t.Helper()
	h := testutil.NewTestServer().Handler(server.WithStreamableHTTP(true))
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-ready:
		case <-time.After(giveUp):
			http.Error(w, "still starting", http.StatusServiceUnavailable)
			return
		case <-r.Context().Done():
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts
}

func offered(req agent.ProviderRequest) []string {
	var names []string
	for _, d := range req.Tools {
		names = append(names, d.Name)
	}
	return names
}

func TestATurnWaitsForAServerStillConnecting(t *testing.T) {
	ready := make(chan struct{})
	ts := delayedServer(t, ready, 10*time.Second)
	cfg := testConfig(ts.URL)
	cfg.TurnWaitServersSec = 5
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "hi"})

	start := time.Now()
	app, err := NewApp(cfg, io.Discard, strings.NewReader(""), WithProvider(stub))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if d := time.Since(start); d > 300*time.Millisecond {
		t.Fatalf("NewApp took %v; with the wait on the turn it should not wait for servers", d)
	}
	time.AfterFunc(500*time.Millisecond, func() { close(ready) })

	if err := app.RunTurn(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if got := offered(stub.Requests()[0]); !slices.Contains(got, "echo") {
		t.Fatalf("first model call offered %v, want the slow server's echo", got)
	}
}

func TestATurnRunsWithoutAServerThatNeverConnects(t *testing.T) {
	ts := delayedServer(t, make(chan struct{}), 3*time.Second)
	cfg := testConfig(ts.URL)
	cfg.TurnWaitServersSec = 1
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "hi"}, chakratest.StubTurn{Text: "again"})

	start := time.Now()
	app, err := NewApp(cfg, io.Discard, strings.NewReader(""), WithProvider(stub))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if d := time.Since(start); d > 300*time.Millisecond {
		t.Fatalf("NewApp took %v; a hanging server should not hold up boot", d)
	}

	start = time.Now()
	if err := app.RunTurn(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < 900*time.Millisecond || d > 3*time.Second {
		t.Errorf("first turn took %v, want about the 1s wait", d)
	}
	if got := offered(stub.Requests()[0]); slices.Contains(got, "echo") {
		t.Errorf("first model call offered %v, want no echo from the hanging server", got)
	}
}

func TestTheTurnWaitCostsNothingOnceServersSettled(t *testing.T) {
	ts := startTestServer(t)
	cfg := testConfig(ts.URL)
	cfg.Servers = append(cfg.Servers, ServerConfig{ID: "down", URL: "http://127.0.0.1:1/mcp"})
	cfg.TurnWaitServersSec = 5
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "hi"}, chakratest.StubTurn{Text: "again"})
	app, err := NewApp(cfg, io.Discard, strings.NewReader(""), WithProvider(stub))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.RunTurn(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := app.RunTurn(context.Background(), "again"); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Errorf("second turn took %v; settled servers should add no wait", d)
	}
}

func TestANegativeTurnWaitFailsValidate(t *testing.T) {
	cfg := testConfig("http://unused")
	cfg.TurnWaitServersSec = -1
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "turnWaitServersSec") {
		t.Fatalf("Validate = %v, want a turnWaitServersSec error", err)
	}
}
