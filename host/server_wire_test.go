package host

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/panyam/mcpkit/client"
	"github.com/panyam/mcpkit/core"
	"github.com/panyam/mcpkit/server"
)

// methodLog records the JSON-RPC methods a server receives.
type methodLog struct {
	mu      sync.Mutex
	methods []string
}

func (l *methodLog) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			body, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(body))
			var msg struct {
				Method string `json:"method"`
			}
			if json.Unmarshal(body, &msg) == nil && msg.Method != "" {
				l.mu.Lock()
				l.methods = append(l.methods, msg.Method)
				l.mu.Unlock()
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (l *methodLog) saw(method string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, m := range l.methods {
		if m == method {
			return true
		}
	}
	return false
}

// TestServerWireSetsTheClientMode boots the host against a server with each
// wire setting and checks the handshake the server saw. The env var asks for
// the other wire each time, so the setting has to beat it.
func TestServerWireSetsTheClientMode(t *testing.T) {
	for _, tc := range []struct {
		wire, env      string
		wantInitialize bool
	}{
		{wire: "legacy", env: "stateless", wantInitialize: true},
		{wire: "stateless", env: "legacy", wantInitialize: false},
	} {
		t.Run(tc.wire, func(t *testing.T) {
			t.Setenv(client.ClientModeEnvVar, tc.env)
			srv := server.NewServer(core.ServerInfo{Name: "wire", Version: "0.1.0"})
			srv.Register(core.TypedTool[struct{}, core.ToolResponse]("ping", "answers pong",
				func(core.ToolContext, struct{}) (core.ToolResponse, error) { return core.TextResult("pong"), nil }))
			var log methodLog
			ts := httptest.NewServer(log.wrap(srv.Handler(server.WithStreamableHTTP(true))))
			t.Cleanup(ts.Close)

			cfg := &Config{
				Model:   ModelConfig{BaseURL: "http://unused", Model: "stub"},
				Servers: []ServerConfig{{ID: "wire", URL: ts.URL + "/mcp", Required: true, Wire: tc.wire}},
			}
			app, err := NewApp(cfg, io.Discard, strings.NewReader(""))
			if err != nil {
				t.Fatal(err)
			}
			defer app.Close()
			if got := log.saw("initialize"); got != tc.wantInitialize {
				t.Fatalf("wire %q: server saw initialize = %v, want %v (methods %v)", tc.wire, got, tc.wantInitialize, log.methods)
			}
		})
	}
}

func TestServerWireRejectsAnUnknownValue(t *testing.T) {
	cfg := &Config{
		Model:   ModelConfig{BaseURL: "http://unused", Model: "stub"},
		Servers: []ServerConfig{{ID: "s", URL: "http://x", Wire: "stateful"}},
	}
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), `wire "stateful"`) {
		t.Fatalf("Validate() = %v, want a wire error", err)
	}
}
