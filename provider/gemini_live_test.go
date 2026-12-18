package provider

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/panyam/mcpkit/core"

	agent "github.com/panyam/chakra"
)

// liveGemini builds the native provider for a live test, or skips it. Each
// test spends a fraction of a cent. Run them with:
//
//	CHAKRA_GEMINI_MODEL=gemini-3.5-flash-lite go test -run GeminiLive -v ./provider/
//
// The key comes from GEMINI_API_KEY.
func liveGemini(t *testing.T, cfg GeminiConfig) *Gemini {
	t.Helper()
	cfg.Model = os.Getenv("CHAKRA_GEMINI_MODEL")
	if cfg.Model == "" {
		t.Skip("CHAKRA_GEMINI_MODEL is not set")
	}
	cfg.APIKey = os.Getenv("GEMINI_API_KEY")
	p, err := NewGemini(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// A thinking model signs its tool calls, and refuses the next request unless
// each signature comes back. This turn needs two tool steps, the second
// built on the first's result, so it fails if the signatures don't
// round-trip.
func TestGeminiLiveToolLoopChains(t *testing.T) {
	p := liveGemini(t, GeminiConfig{})
	src := agent.NewFuncSource()
	var calls []string
	if err := agent.AddFunc(src, "lookup.code", "Returns the secret code for a name.", func(_ context.Context, in struct {
		Name string `json:"name"`
	}) (string, error) {
		calls = append(calls, "lookup:"+in.Name)
		return "code-" + strings.ToLower(in.Name) + "-41", nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := agent.AddFunc(src, "verify", "Checks a secret code and returns the vault it opens.", func(_ context.Context, in struct {
		Code string `json:"code"`
	}) (string, error) {
		calls = append(calls, "verify:"+in.Code)
		if in.Code == "code-ada-41" {
			return "vault 7", nil
		}
		return "no vault", nil
	}); err != nil {
		t.Fatal(err)
	}
	r, err := agent.NewRunner(agent.RunnerConfig{Provider: p, Tools: src, MaxSteps: 6})
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Run(context.Background(), []agent.Message{{Role: agent.RoleUser, Text: "Look up Ada's secret code, then verify it, and tell me which vault it opens."}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("calls %v, answer %q, usage %+v", calls, res.Text, res.Usage)
	if len(calls) < 2 || !strings.Contains(res.Text, "7") {
		t.Fatalf("calls %v, answer %q: want a lookup, then a verify, then vault 7", calls, res.Text)
	}
}

func TestGeminiLiveStructuredTurn(t *testing.T) {
	p := liveGemini(t, GeminiConfig{})
	r, err := agent.NewRunner(agent.RunnerConfig{
		Provider:       p,
		ResponseSchema: core.NewRawJSON(json.RawMessage(`{"type":"object","properties":{"city":{"type":"string","minLength":1},"population_millions":{"type":"number","minimum":0}},"required":["city","population_millions"]}`)),
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Run(context.Background(), []agent.Message{{Role: agent.RoleUser, Text: "Name the largest city in Japan and its population in millions."}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("structured %s, usage %+v", res.Structured.Raw(), res.Usage)
	if res.StructuredError != "" {
		t.Fatalf("structured error: %s", res.StructuredError)
	}
	var got struct {
		City string  `json:"city"`
		Pop  float64 `json:"population_millions"`
	}
	if err := json.Unmarshal(res.Structured.Raw(), &got); err != nil || got.City == "" {
		t.Fatalf("structured = %s (%v)", res.Structured.Raw(), err)
	}
}

// With a thinking level set, the stream carries thought summaries as
// reasoning, and usage counts the thinking. Not every model sends summaries:
// gemini-3.5-flash-lite thinks and sends none. So this test runs on
// CHAKRA_GEMINI_THINKING_MODEL, gemini-3.5-flash by default.
func TestGeminiLiveReasoningStreams(t *testing.T) {
	liveGemini(t, GeminiConfig{})
	model := os.Getenv("CHAKRA_GEMINI_THINKING_MODEL")
	if model == "" {
		model = "gemini-3.5-flash"
	}
	p, err := NewGemini(GeminiConfig{Model: model, APIKey: os.Getenv("GEMINI_API_KEY"), Effort: agent.EffortHigh})
	if err != nil {
		t.Fatal(err)
	}
	s, err := p.Stream(context.Background(), agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "A bat and a ball cost $1.10. The bat costs $1 more than the ball. What does the ball cost? Answer in one line."}}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	res := drain(t, s)
	t.Logf("reasoning %d chars, answer %q, finish %q, usage %+v", len(res.Reasoning), res.Text, res.FinishReason, res.Usage)
	if res.Reasoning == "" || res.FinishReason != "stop" || res.Usage == nil || res.Usage.ReasoningTokens == 0 {
		t.Fatalf("want reasoning, a stop and reasoning tokens: %+v", res)
	}
	if !strings.Contains(res.Text, "0.05") && !strings.Contains(res.Text, "5 cents") {
		t.Errorf("answer %q", res.Text)
	}
}
