package connection

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/panyam/mcpkit/core"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/provider"
)

// A reasoning model on an endpoint that stores nothing has to get its
// encrypted reasoning back on the second step (#598). The other tests use a
// fake, which takes any body. These two check that a real endpoint takes it.
// They cost a cent or less each. See `make responses-live`.

// TestDatabricksLiveTwoStepToolTurn needs a workspace: its URL in
// CHAKRA_DATABRICKS_URL, a token in CHAKRA_DATABRICKS_TOKEN, and a GPT
// reasoning model in CHAKRA_DATABRICKS_MODEL, such as system.ai.gpt-5-5.
func TestDatabricksLiveTwoStepToolTurn(t *testing.T) {
	workspace, token, model := os.Getenv("CHAKRA_DATABRICKS_URL"), os.Getenv("CHAKRA_DATABRICKS_TOKEN"), os.Getenv("CHAKRA_DATABRICKS_MODEL")
	if workspace == "" || token == "" || model == "" {
		t.Skip("CHAKRA_DATABRICKS_URL, CHAKRA_DATABRICKS_TOKEN and CHAKRA_DATABRICKS_MODEL are not all set")
	}
	rec := recordTo(t, workspace)
	p, err := Build(Config{Type: TypeDatabricks, API: "openai-responses", BaseURL: rec.URL, Model: model, APIKey: token, ReasoningEffort: "medium"})
	if err != nil {
		t.Fatal(err)
	}
	twoStepToolTurn(t, p, rec)
}

// TestOpenAILiveTwoStepToolTurnWithNoStore runs the same turn on OpenAI, which
// takes the same request. It shows that the test works without a workspace.
// Set CHAKRA_RESPONSES_MODEL, such as gpt-5.5. The key is OPENAI_API_KEY.
func TestOpenAILiveTwoStepToolTurnWithNoStore(t *testing.T) {
	model := os.Getenv("CHAKRA_RESPONSES_MODEL")
	if model == "" {
		t.Skip("CHAKRA_RESPONSES_MODEL is not set")
	}
	rec := recordTo(t, "https://api.openai.com")
	p, err := provider.NewResponses(provider.ResponsesConfig{BaseURL: rec.URL + "/v1", Model: model, APIKey: os.Getenv("OPENAI_API_KEY"), ReasoningEffort: "medium", NoStore: true})
	if err != nil {
		t.Fatal(err)
	}
	twoStepToolTurn(t, p, rec)
}

// twoStepToolTurn runs a turn that needs a tool's answer, and checks that the
// second request held the first one's reasoning.
func twoStepToolTurn(t *testing.T, p agent.Provider, rec *recorder) {
	t.Helper()
	r, err := agent.NewRunner(agent.RunnerConfig{Provider: p, Tools: lockerTool{}, MaxSteps: 4})
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Run(context.Background(), []agent.Message{{Role: agent.RoleUser, Text: "Alice is taller than Bob, and Carol is shorter than Bob. Work out who is tallest, look up that person's locker with the tool, and reply with the locker code."}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("answer %q, usage %+v", res.Text, res.Usage)
	if !strings.Contains(res.Text, "QX-7718") {
		t.Errorf("answer %q lacks the code that only the tool knows", res.Text)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.bodies) < 2 {
		t.Fatalf("%d requests, want at least 2", len(rec.bodies))
	}
	var second struct {
		Store   *bool    `json:"store"`
		Include []string `json:"include"`
		Input   []struct {
			Type      string `json:"type"`
			ID        string `json:"id"`
			Encrypted string `json:"encrypted_content"`
		} `json:"input"`
	}
	if err := json.Unmarshal(rec.bodies[1], &second); err != nil {
		t.Fatal(err)
	}
	if second.Store == nil || *second.Store || len(second.Include) == 0 {
		t.Errorf("store = %v, include = %v", second.Store, second.Include)
	}
	for _, item := range second.Input {
		if item.Type == "reasoning" && item.ID != "" && item.Encrypted != "" {
			return
		}
	}
	t.Error("the second request held no encrypted reasoning with an id, so the turn proves nothing about it")
}

// lockerTool is a tool source with one tool, "locker_code".
type lockerTool struct{}

func (lockerTool) Tools(context.Context) ([]core.ToolDef, error) {
	return []core.ToolDef{{Name: "locker_code", Description: "Returns a person's locker code.", InputSchema: map[string]any{
		"type": "object", "properties": map[string]any{"person": map[string]any{"type": "string"}}, "required": []string{"person"},
	}}}, nil
}

func (lockerTool) Call(_ context.Context, _ string, args map[string]any) (*core.ToolResult, error) {
	text := "no such person"
	if who, _ := args["person"].(string); strings.EqualFold(who, "alice") {
		text = "QX-7718"
	}
	return &core.ToolResult{Content: []core.Content{{Type: "text", Text: text}}}, nil
}

// recorder is a local proxy to a real endpoint that keeps each request body.
type recorder struct {
	*httptest.Server
	mu     sync.Mutex
	bodies [][]byte
}

func recordTo(t *testing.T, target string) *recorder {
	t.Helper()
	u, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	rec := &recorder{}
	proxy := &httputil.ReverseProxy{FlushInterval: -1, Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(u) }}
	rec.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		rec.mu.Lock()
		rec.bodies = append(rec.bodies, b)
		rec.mu.Unlock()
		r.Body = io.NopCloser(strings.NewReader(string(b)))
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(rec.Close)
	return rec
}
