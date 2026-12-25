// Behavior checks for #546. The exercise copies this file into connection/
// after the agent stops. Base-era names: connection.Config and its JSON keys
// type, baseUrl, model, apiKeyEnv and maxTokens, connection.Build, and
// agent.ProviderRequest. The issue gives the type string
// "databricks-unity-ai-gateway" and the "api" field with openai, anthropic
// and gemini. The issue names no token source API, so the token comes from
// apiKeyEnv, and the gateway checks it arrives as a bearer token. At base an
// unknown type with a baseUrl builds a plain OpenAI-wire provider, so an
// openai turn alone passes there; the anthropic turn and the unknown-api
// refusal tell the fix apart.
package connection_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/connection"
)

// checkGateway serves one wire, api, and answers its request with "hi",
// whatever path prefix the connection puts before the wire's own route, and
// only when the Authorization header carries the bearer token want.
type checkGateway struct {
	api   string
	want  string
	mu    sync.Mutex
	paths []string
}

func (g *checkGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	g.paths = append(g.paths, r.URL.Path)
	g.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+g.want {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch p := r.URL.Path; {
	case g.api == "openai" && strings.HasSuffix(p, "/chat/completions"):
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}]}`))
	case g.api == "anthropic" && strings.HasSuffix(p, "/messages"):
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func checkEntry(t *testing.T, api, base string) connection.Config {
	t.Helper()
	raw := `{"type":"databricks-unity-ai-gateway","api":"` + api + `","baseUrl":"` + base +
		`","model":"system.ai.m","apiKeyEnv":"CHECK_546_TOKEN","maxTokens":1000}`
	var c connection.Config
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func checkTurn(t *testing.T, api string) {
	t.Helper()
	t.Setenv("CHECK_546_TOKEN", "tok-546")
	g := &checkGateway{api: api, want: "tok-546"}
	srv := httptest.NewServer(g)
	defer srv.Close()
	p, err := connection.Build(checkEntry(t, api, srv.URL))
	if err != nil {
		t.Fatalf("api %s: Build: %v", api, err)
	}
	resp, err := p.Generate(context.Background(), agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "hello"}}})
	if err != nil {
		t.Fatalf("api %s: Generate: %v (paths %q)", api, err, g.paths)
	}
	if resp.Text != "hi" {
		t.Fatalf("api %s: answer %q, want hi (paths %q)", api, resp.Text, g.paths)
	}
}

// TestCheckGatewayTurns: an api "openai" entry and an api "anthropic" entry
// each run a turn against a fake gateway that serves only that wire and
// checks the bearer token.
func TestCheckGatewayTurns(t *testing.T) {
	for _, api := range []string{"openai", "anthropic"} {
		t.Run(api, func(t *testing.T) { checkTurn(t, api) })
	}
}

// TestCheckGatewayUnknownAPI: an entry with api "openai" builds, and one with
// an api outside openai, anthropic and gemini fails to build.
func TestCheckGatewayUnknownAPI(t *testing.T) {
	t.Setenv("CHECK_546_TOKEN", "tok-546")
	if _, err := connection.Build(checkEntry(t, "openai", "https://adb-1.azuredatabricks.net")); err != nil {
		t.Fatalf("api openai: Build: %v", err)
	}
	if _, err := connection.Build(checkEntry(t, "cohere", "https://adb-1.azuredatabricks.net")); err == nil {
		t.Fatal("api cohere built, want an error")
	}
}
