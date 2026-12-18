package connection

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/provider"
	"github.com/panyam/mcpkit/core"
)

func TestResolveBaseURL(t *testing.T) {
	if u, _ := ResolveBaseURL(Config{Type: "lmstudio"}); u != "http://localhost:1234/v1" {
		t.Fatalf("lmstudio base = %q", u)
	}
	if u, _ := ResolveBaseURL(Config{Type: "lmstudio", BaseURL: "http://x/v1"}); u != "http://x/v1" {
		t.Fatalf("BaseURL should override type, got %q", u)
	}
	if _, err := ResolveBaseURL(Config{Model: "m"}); err == nil {
		t.Fatal("no type and no baseUrl should error")
	}
	if u, _ := ResolveBaseURL(Config{Type: "gemini"}); u != "https://generativelanguage.googleapis.com/v1beta/openai" {
		t.Fatalf("gemini base = %q", u)
	}
	if u, _ := ResolveBaseURL(Config{Type: "anthropic"}); u != "https://api.anthropic.com" {
		t.Fatalf("anthropic base = %q", u)
	}
	if u, _ := ResolveBaseURL(Config{Type: "openrouter"}); u != "https://openrouter.ai/api/v1" {
		t.Fatalf("openrouter base = %q", u)
	}
	if u, _ := ResolveBaseURL(Config{Type: "vllm"}); u != "http://localhost:8000/v1" {
		t.Fatalf("vllm base = %q", u)
	}
	if u, _ := ResolveBaseURL(Config{Type: "litellm"}); u != "http://localhost:4000/v1" {
		t.Fatalf("litellm base = %q", u)
	}
	// a router connection can override the preset base (hosted litellm)
	if u, _ := ResolveBaseURL(Config{Type: "litellm", BaseURL: "https://gw.example/v1"}); u != "https://gw.example/v1" {
		t.Fatalf("litellm BaseURL override = %q", u)
	}
}

// TestThinkingHintWrapsProvider pins that a ThinkingHint on a connection makes
// Build wrap the provider in the inline-reasoning parser, and
// that no hint leaves it unwrapped.
func TestThinkingHintWrapsProvider(t *testing.T) {
	plain, err := Build(Config{Type: "lmstudio", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := plain.(*provider.OpenAI); !ok {
		t.Fatalf("no hint should be the bare provider, got %T", plain)
	}
	hinted, err := Build(Config{
		Type: "lmstudio", Model: "m",
		ThinkingHint: &ThinkingHint{OpenTag: "<think>", CloseTag: "</think>"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := hinted.(*provider.OpenAI); ok {
		t.Fatal("a ThinkingHint should wrap the provider, but got the bare *provider.OpenAI")
	}
}

// TestRouterPresets_BuildOpenAIWire pins that the router types build the
// OpenAI-wire provider (they are gateways, not a native provider).
func TestRouterPresets_BuildOpenAIWire(t *testing.T) {
	for _, typ := range []string{"openrouter", "litellm"} {
		p, err := Build(Config{Type: typ, Model: "m"})
		if err != nil {
			t.Fatalf("%s build: %v", typ, err)
		}
		if _, ok := p.(*provider.OpenAI); !ok {
			t.Fatalf("%s built %T, want *provider.OpenAI", typ, p)
		}
	}
}

// TestBuildProviderType pins that only "anthropic" routes to
// the native Messages-API provider; every other type (gemini included) builds
// the OpenAI-wire provider.
func TestBuildProviderType(t *testing.T) {
	anth, err := Build(Config{Type: "anthropic", Model: "claude-sonnet-5"})
	if err != nil {
		t.Fatalf("anthropic build: %v", err)
	}
	if _, ok := anth.(*provider.Anthropic); !ok {
		t.Fatalf("anthropic type built %T, want *provider.Anthropic", anth)
	}
	gem, err := Build(Config{Type: "gemini", Model: "gemini-2.5-flash"})
	if err != nil {
		t.Fatalf("gemini build: %v", err)
	}
	if _, ok := gem.(*provider.OpenAI); !ok {
		t.Fatalf("gemini type built %T, want *provider.OpenAI", gem)
	}
	native, err := Build(Config{Type: "gemini-native", Model: "gemini-3.5-flash-lite"})
	if err != nil {
		t.Fatalf("gemini-native build: %v", err)
	}
	if _, ok := native.(*provider.Gemini); !ok {
		t.Fatalf("gemini-native type built %T, want *provider.Gemini", native)
	}
	if base, _ := ResolveBaseURL(Config{Type: "gemini-native"}); base != provider.DefaultGeminiBaseURL {
		t.Fatalf("gemini-native base = %q", base)
	}
}

// TestBuildEmbedder pins that openai/gemini connections build an OpenAI-wire
// embedder and anthropic (no embeddings API) is rejected.
func TestBuildEmbedder(t *testing.T) {
	for _, typ := range []string{"openai", "gemini", "lmstudio"} {
		e, err := BuildEmbedder(Config{Type: typ, Model: "embed-model", Dim: 1536}, nil)
		if err != nil {
			t.Fatalf("%s embedder: %v", typ, err)
		}
		if _, ok := e.(*provider.OpenAIEmbedder); !ok {
			t.Fatalf("%s built %T, want *provider.OpenAIEmbedder", typ, e)
		}
	}
	for _, typ := range []string{"anthropic", "gemini-native"} {
		if _, err := BuildEmbedder(Config{Type: typ, Model: "m"}, nil); err == nil {
			t.Fatalf("%s embedder should error", typ)
		}
	}
}

// "responseSchema": false on a connection makes the built provider ask for
// json_object rather than json_schema, so the structured finalize can run on
// DeepSeek (#215). As a control, a connection without it still sends
// json_schema.
func TestResponseSchemaFalseSendsJSONObject(t *testing.T) {
	var format string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ResponseFormat struct {
				Type string `json:"type"`
			} `json:"response_format"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		format = body.ResponseFormat.Type
		fmt.Fprint(w, `{"choices":[{"message":{"content":"{}"},"finish_reason":"stop"}]}`)
	}))
	defer ts.Close()

	for _, tc := range []struct{ conn, want string }{
		{`{"baseUrl": "` + ts.URL + `", "model": "deepseek-chat", "responseSchema": false}`, "json_object"},
		{`{"baseUrl": "` + ts.URL + `", "model": "gpt-4.1-mini"}`, "json_schema"},
	} {
		var conn Config
		if err := json.Unmarshal([]byte(tc.conn), &conn); err != nil {
			t.Fatal(err)
		}
		p, err := Build(conn)
		if err != nil {
			t.Fatal(err)
		}
		format = ""
		if _, err := p.Generate(context.Background(), agent.ProviderRequest{
			Messages:       []agent.Message{{Role: agent.RoleUser, Text: "hi"}},
			ResponseSchema: core.NewRawJSON(json.RawMessage(`{"type":"object"}`)),
		}); err != nil {
			t.Fatal(err)
		}
		if format != tc.want {
			t.Errorf("%s sent response_format %q, want %q", tc.conn, format, tc.want)
		}
	}
}

func TestCost(t *testing.T) {
	cachedRate := 0.25
	usage := &agent.Usage{InputTokens: 1_000_000, CachedInputTokens: 400_000, OutputTokens: 100_000}
	cases := []struct {
		name   string
		price  *Price
		usage  *agent.Usage
		want   float64
		wantOK bool
	}{
		{"cached tokens at the cached rate", &Price{Input: 2, CachedInput: &cachedRate, Output: 10}, usage, 0.6*2 + 0.4*0.25 + 0.1*10, true},
		{"cached tokens at the input rate when no cached rate", &Price{Input: 2, Output: 10}, usage, 1*2 + 0.1*10, true},
		{"no price is unknown", nil, usage, 0, false},
		{"no usage is unknown", &Price{Input: 2, Output: 10}, nil, 0, false},
		{"cached above input is capped", &Price{Input: 1, CachedInput: &cachedRate, Output: 0}, &agent.Usage{InputTokens: 100, CachedInputTokens: 500}, 100 * 0.25 / 1e6, true},
	}
	for _, c := range cases {
		got, ok := Config{Price: c.price}.Cost(c.usage)
		if ok != c.wantOK || math.Abs(got-c.want) > 1e-12 {
			t.Errorf("%s: Cost = %v, %v; want %v, %v", c.name, got, ok, c.want, c.wantOK)
		}
	}
}

func TestPriceLoadsFromJSON(t *testing.T) {
	var conn Config
	if err := json.Unmarshal([]byte(`{"type":"openai-responses","model":"gpt-5.5","price":{"input":1.25,"cachedInput":0.125,"output":10}}`), &conn); err != nil {
		t.Fatal(err)
	}
	if conn.Price == nil || conn.Price.Input != 1.25 || conn.Price.CachedInput == nil || *conn.Price.CachedInput != 0.125 || conn.Price.Output != 10 {
		t.Errorf("price = %+v", conn.Price)
	}
}

// A key set on the connection reaches the endpoint and wins over APIKeyEnv,
// and it never appears when the connection is marshalled into a config.
func TestBuildAPIKeyInHand(t *testing.T) {
	t.Setenv("SOME_KEY_ENV", "from-env")
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		http.Error(w, "no", http.StatusTeapot)
	}))
	defer srv.Close()

	conn := Config{BaseURL: srv.URL, Model: "m", APIKey: "in-hand", APIKeyEnv: "SOME_KEY_ENV"}
	p, err := Build(conn)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	_, _ = p.Generate(context.Background(), agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "hi"}}})
	if got != "Bearer in-hand" {
		t.Fatalf("Authorization = %q, want the in-hand key", got)
	}

	b, err := json.Marshal(conn)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "in-hand") {
		t.Fatalf("marshalled connection carries the key: %s", b)
	}
}

// An anthropic connection's maxTokens reaches the request as max_tokens, and
// a connection without it keeps the provider's default (#264).
func TestBuildAnthropicMaxTokens(t *testing.T) {
	var got []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			MaxTokens int `json:"max_tokens"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		got = append(got, body.MaxTokens)
		http.Error(w, "no", http.StatusTeapot)
	}))
	defer srv.Close()

	var conn Config
	if err := json.Unmarshal([]byte(`{"type":"anthropic","baseUrl":"`+srv.URL+`","model":"m","maxTokens":64000}`), &conn); err != nil {
		t.Fatal(err)
	}
	for _, c := range []Config{conn, {Type: "anthropic", BaseURL: srv.URL, Model: "m"}} {
		p, err := Build(c)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		_, _ = p.Generate(context.Background(), agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "hi"}}})
	}
	if len(got) != 2 || got[0] != 64000 || got[1] != 4096 {
		t.Fatalf("max_tokens sent = %v, want [64000 4096]", got)
	}
}

// A binary that links Anthropic's SDK builds "anthropic" connections its own
// way (#274). Every other type keeps the default, and the builder gets the
// key and base URL already resolved, so it doesn't repeat that logic.
func TestTypesOverrideOneType(t *testing.T) {
	t.Setenv("CH_TEST_KEY", "sekrit")
	var seen []Config
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "from the override"})
	types := Types{"anthropic": func(c Config) (agent.Provider, error) {
		seen = append(seen, c)
		return stub, nil
	}}

	p, err := types.Build(Config{Type: "anthropic", Model: "claude-sonnet-5-5", APIKeyEnv: "CH_TEST_KEY", MaxTokens: 64000})
	if err != nil {
		t.Fatal(err)
	}
	if p != stub || len(seen) != 1 {
		t.Fatalf("anthropic built %T, override called %d times", p, len(seen))
	}
	if c := seen[0]; c.APIKey != "sekrit" || c.BaseURL != "https://api.anthropic.com" || c.MaxTokens != 64000 {
		t.Errorf("the override got %+v, want the key and base URL resolved", c)
	}

	p, err = types.Build(Config{Type: "ollama", Model: "qwen"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.(*provider.OpenAI); !ok || len(seen) != 1 {
		t.Errorf("ollama built %T, override called %d times", p, len(seen))
	}

	p, err = types.Build(Config{Type: "anthropic", Model: "m", ThinkingHint: &ThinkingHint{OpenTag: "<think>", CloseTag: "</think>"}})
	if err != nil {
		t.Fatal(err)
	}
	if p == stub {
		t.Errorf("a ThinkingHint wasn't applied over the override")
	}

	if p, err := (Types{}).Build(Config{Type: "anthropic", Model: "m"}); err != nil {
		t.Fatal(err)
	} else if _, ok := p.(*provider.Anthropic); !ok {
		t.Errorf("control: with no override, anthropic built %T", p)
	}
}

// An embedder connection with its key in hand sends that key, as Build does,
// and it wins over APIKeyEnv.
func TestBuildEmbedderAPIKeyInHand(t *testing.T) {
	t.Setenv("SOME_KEY_ENV", "from-env")
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		http.Error(w, "no", http.StatusTeapot)
	}))
	defer srv.Close()

	e, err := BuildEmbedder(Config{BaseURL: srv.URL, Model: "m", APIKey: "in-hand", APIKeyEnv: "SOME_KEY_ENV"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = e.Embed(context.Background(), []string{"hi"})
	if got != "Bearer in-hand" {
		t.Fatalf("Authorization = %q, want the in-hand key", got)
	}
}

// A local connection's maxTokens reaches the request, and with none set the
// preset's default does (provider.DefaultLocalMaxTokens).
func TestLocalConnectionsCapEachReply(t *testing.T) {
	var sent []int
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			MaxTokens int `json:"max_tokens"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		sent = append(sent, body.MaxTokens)
		fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer ts.Close()
	for _, c := range []Config{
		{Type: "llamacpp", BaseURL: ts.URL},
		{Type: "llamacpp", BaseURL: ts.URL, MaxTokens: 777},
		{Type: "ollama", BaseURL: ts.URL, Model: "qwen2.5-coder:14b", MaxTokens: 778},
		{Type: "vllm", BaseURL: ts.URL, Model: "Qwen/Qwen3-14B"},
		{Type: "vllm", BaseURL: ts.URL, Model: "Qwen/Qwen3-14B", MaxTokens: 779},
	} {
		p, err := Build(c)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Generate(context.Background(), agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "q"}}}); err != nil {
			t.Fatal(err)
		}
	}
	if fmt.Sprint(sent) != fmt.Sprint([]int{provider.DefaultLocalMaxTokens, 777, 778, provider.DefaultLocalMaxTokens, 779}) {
		t.Errorf("max_tokens sent %v", sent)
	}
}

// Gemini's OpenAI endpoint thinks only when the request sets
// reasoning_effort, so a connection's reasoningEffort reaches the plain
// OpenAI wire too. A connection without one sends nothing.
func TestReasoningEffortReachesTheOpenAIWire(t *testing.T) {
	var effort *string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ReasoningEffort *string `json:"reasoning_effort"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		effort = body.ReasoningEffort
		fmt.Fprint(w, `{"choices":[{"message":{"content":"17"},"finish_reason":"stop"}]}`)
	}))
	defer ts.Close()
	for _, tc := range []struct{ conn, want string }{
		{`{"type": "gemini", "baseUrl": "` + ts.URL + `", "model": "gemini-3.5-flash-lite", "reasoningEffort": "medium"}`, "medium"},
		{`{"type": "gemini", "baseUrl": "` + ts.URL + `", "model": "gemini-3.5-flash-lite"}`, ""},
	} {
		var conn Config
		if err := json.Unmarshal([]byte(tc.conn), &conn); err != nil {
			t.Fatal(err)
		}
		p, err := Build(conn)
		if err != nil {
			t.Fatal(err)
		}
		effort = nil
		if _, err := p.Generate(context.Background(), agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "hi"}}}); err != nil {
			t.Fatal(err)
		}
		got := ""
		if effort != nil {
			got = *effort
		}
		if got != tc.want || (tc.want == "" && effort != nil) {
			t.Errorf("%s sent reasoning_effort %v, want %q", tc.conn, effort, tc.want)
		}
	}
}

// Gemini and OpenAI connections take a per-request effort, and a
// connection to another OpenAI-compatible server or a local one takes none
// (#375).
func TestEachConnectionTypeReportsItsEffortLevels(t *testing.T) {
	for _, tc := range []struct {
		typ  string
		want []string
	}{
		{"gemini", GeminiEfforts},
		{"gemini-native", provider.GeminiThinkingLevels},
		{"openai", provider.ResponsesEfforts},
		{"openai-responses", provider.ResponsesEfforts},
		{"deepseek", nil},
		{"llamacpp", nil},
		{"vllm", nil},
		{"anthropic", nil},
	} {
		p, err := Build(Config{Type: tc.typ, BaseURL: "http://127.0.0.1:1", Model: "m", APIKey: "k"})
		if err != nil {
			t.Fatalf("%s: %v", tc.typ, err)
		}
		if got := agent.CapabilitiesOf(p).Effort; !slices.Equal(got, tc.want) {
			t.Errorf("%s: Capabilities.Effort = %v, want %v", tc.typ, got, tc.want)
		}
	}
}

// A gemini connection sends a thought signature with every tool call it
// replays, so a resumed history doesn't fail with Gemini's 400. An openai
// connection sends none, since OpenAI may refuse the field.
func TestGeminiConnectionsSignReplayedToolCalls(t *testing.T) {
	var sent bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				ToolCalls []struct {
					ExtraContent *struct {
						Google struct {
							ThoughtSignature string `json:"thought_signature"`
						} `json:"google"`
					} `json:"extra_content"`
				} `json:"tool_calls"`
			} `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		sent = false
		for _, m := range body.Messages {
			for _, tc := range m.ToolCalls {
				if tc.ExtraContent != nil && tc.ExtraContent.Google.ThoughtSignature != "" {
					sent = true
				}
			}
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"5"},"finish_reason":"stop"}]}`)
	}))
	defer ts.Close()
	msgs := []agent.Message{
		{Role: agent.RoleUser, Text: "What is 2 + 3?"},
		{Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{{ID: "c1", Name: "calc", Args: core.NewRawJSON(json.RawMessage(`{"expr":"2+3"}`))}}},
		{Role: agent.RoleTool, ToolCallID: "c1", Text: "5"},
	}
	for _, tc := range []struct {
		typ  string
		want bool
	}{{"gemini", true}, {"openai", false}} {
		p, err := Build(Config{Type: tc.typ, BaseURL: ts.URL, Model: "m"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Generate(context.Background(), agent.ProviderRequest{Messages: msgs}); err != nil {
			t.Fatal(err)
		}
		if sent != tc.want {
			t.Errorf("%s: signature sent = %v, want %v", tc.typ, sent, tc.want)
		}
	}
}

// Gemini's OpenAI endpoint answers 400 to a seed field, so a gemini
// connection reports no seed and sends none. think.Consensus then runs its
// draws unseeded instead of failing every one (#410).
func TestGeminiConnectionsSendNoSeed(t *testing.T) {
	var seeded bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]json.RawMessage
		json.NewDecoder(r.Body).Decode(&body)
		_, seeded = body["seed"]
		fmt.Fprint(w, `{"choices":[{"message":{"content":"hi"},"finish_reason":"stop"}]}`)
	}))
	defer ts.Close()
	seed := 1
	for _, tc := range []struct {
		typ  string
		want bool
	}{{"gemini", false}, {"openai", true}} {
		p, err := Build(Config{Type: tc.typ, BaseURL: ts.URL, Model: "m"})
		if err != nil {
			t.Fatal(err)
		}
		if got := agent.CapabilitiesOf(p).Seed; got != tc.want {
			t.Errorf("%s: Capabilities.Seed = %v, want %v", tc.typ, got, tc.want)
		}
		if _, err := p.Generate(context.Background(), agent.ProviderRequest{Seed: &seed, Messages: []agent.Message{{Role: agent.RoleUser, Text: "hi"}}}); err != nil {
			t.Fatal(err)
		}
		if seeded != tc.want {
			t.Errorf("%s: seed sent = %v, want %v", tc.typ, seeded, tc.want)
		}
	}
}

// A llamacpp connection's reasoningEffort switches Qwen3's built-in thinking
// through the chat template: none turns it off, any other level on, and no
// level leaves the template's default (#385).
func TestLocalEffortSwitchesTheTemplatesThinking(t *testing.T) {
	var kwargs json.RawMessage
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]json.RawMessage
		json.NewDecoder(r.Body).Decode(&body)
		kwargs = body["chat_template_kwargs"]
		fmt.Fprint(w, `{"choices":[{"message":{"content":"hi"},"finish_reason":"stop"}]}`)
	}))
	defer ts.Close()
	for _, tc := range []struct{ typ, effort, want string }{
		{"llamacpp", "none", `{"enable_thinking":false}`},
		{"llamacpp", "high", `{"enable_thinking":true}`},
		{"llamacpp", "", ``},
		{"vllm", "none", `{"enable_thinking":false}`},
		{"vllm", "high", `{"enable_thinking":true}`},
		{"vllm", "", ``},
	} {
		kwargs = nil
		p, err := Build(Config{Type: tc.typ, BaseURL: ts.URL, Model: "Qwen/Qwen3-14B", ReasoningEffort: tc.effort})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Generate(context.Background(), agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "hi"}}}); err != nil {
			t.Fatal(err)
		}
		if got := string(kwargs); got != tc.want {
			t.Errorf("%s with effort %q sent chat_template_kwargs %s, want %s", tc.typ, tc.effort, got, tc.want)
		}
	}
}

// Gemini's OpenAI endpoint answers 400 to logprobs and top_logprobs too, so
// a gemini connection reports no logprobs and sends none (#18).
func TestGeminiConnectionsSendNoLogprobs(t *testing.T) {
	var asked bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]json.RawMessage
		json.NewDecoder(r.Body).Decode(&body)
		_, asked = body["logprobs"]
		fmt.Fprint(w, `{"choices":[{"message":{"content":"hi"},"finish_reason":"stop"}]}`)
	}))
	defer ts.Close()
	for _, tc := range []struct {
		typ  string
		want bool
	}{{"gemini", false}, {"llamacpp", true}} {
		p, err := Build(Config{Type: tc.typ, BaseURL: ts.URL, Model: "m"})
		if err != nil {
			t.Fatal(err)
		}
		if got := agent.CapabilitiesOf(p).Logprobs; got != tc.want {
			t.Errorf("%s: Capabilities.Logprobs = %v, want %v", tc.typ, got, tc.want)
		}
		req := agent.ProviderRequest{Logprobs: &agent.LogprobsRequest{TopK: 2}, Messages: []agent.Message{{Role: agent.RoleUser, Text: "hi"}}}
		if _, err := p.Generate(context.Background(), req); err != nil {
			t.Fatal(err)
		}
		if asked != tc.want {
			t.Errorf("%s: logprobs sent = %v, want %v", tc.typ, asked, tc.want)
		}
	}
}

// A text-only model sets "images": false, and a model that hears audio sets
// "audio": true, on every OpenAI-wire type (#489).
func TestImagesAndAudioReachTheProvider(t *testing.T) {
	no, yes := false, true
	for _, typ := range []string{"openai", "gemini", "llamacpp", "vllm", "ollama"} {
		for _, tc := range []struct {
			images *bool
			audio  bool
			want   []string
		}{
			{nil, false, []string{agent.PartImage}},
			{&yes, true, []string{agent.PartImage, agent.PartAudio}},
			{&no, false, nil},
			{&no, true, []string{agent.PartAudio}},
		} {
			p, err := Build(Config{Type: typ, BaseURL: "http://x", Model: "m", Images: tc.images, Audio: tc.audio})
			if err != nil {
				t.Fatal(err)
			}
			if got := agent.CapabilitiesOf(p).Media; !slices.Equal(got, tc.want) {
				t.Errorf("%s images=%v audio=%v: Media = %v, want %v", typ, tc.images != nil && *tc.images, tc.audio, got, tc.want)
			}
		}
	}
}

// A gemini-native connection sends its key as x-goog-api-key, its maxTokens
// as maxOutputTokens and its reasoningEffort as the thinking level. "none"
// asks for no thought summaries and sends no level.
func TestGeminiNativeConnectionSendsItsSettings(t *testing.T) {
	var got []map[string]any
	var keys []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		got = append(got, body)
		keys = append(keys, r.Header.Get("x-goog-api-key"))
		io.WriteString(w, `{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)
	}))
	defer ts.Close()
	for _, effort := range []string{"low", "none"} {
		p, err := Build(Config{Type: "gemini-native", BaseURL: ts.URL, Model: "m", APIKey: "k", MaxTokens: 64, ReasoningEffort: effort})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Generate(context.Background(), agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "hi"}}}); err != nil {
			t.Fatal(err)
		}
	}
	gen := func(i int) map[string]any { m, _ := got[i]["generationConfig"].(map[string]any); return m }
	if keys[0] != "k" || gen(0)["maxOutputTokens"] != float64(64) {
		t.Errorf("key %q, generationConfig %v", keys[0], gen(0))
	}
	if tc, _ := gen(0)["thinkingConfig"].(map[string]any); tc["thinkingLevel"] != "low" || tc["includeThoughts"] != true {
		t.Errorf("effort low sent thinkingConfig %v", tc)
	}
	if tc := gen(1)["thinkingConfig"]; tc != nil {
		t.Errorf("effort none sent thinkingConfig %v", tc)
	}
}
