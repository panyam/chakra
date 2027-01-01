package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/panyam/mcpkit/core"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
)

// recordingServer answers every chat completion with "ok" and keeps the
// last request body and how many requests arrived.
func recordingServer(t *testing.T) (*httptest.Server, *json.RawMessage, *atomic.Int32) {
	t.Helper()
	var body json.RawMessage
	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		json.NewDecoder(r.Body).Decode(&body)
		w.Write([]byte(`{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`))
	}))
	t.Cleanup(ts.Close)
	return ts, &body, &hits
}

// The llama.cpp preset sends what jaala's llamacpp client sends.
// TestOpenAILlamaCppRequestGolden pins the same golden for a hand-built
// config.
func TestLlamaCppPresetSendsTheGoldenRequest(t *testing.T) {
	ts, body, _ := recordingServer(t)
	p, err := NewLlamaCpp(LlamaCppConfig{BaseURL: ts.URL, Model: "qwen"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Generate(context.Background(), agent.ProviderRequest{
		Instructions: "card",
		Messages:     []agent.Message{{Role: agent.RoleUser, Text: "question"}},
		Temperature:  floatPtr(0.7),
		MaxTokens:    512,
		Seed:         intPtr(3),
		Guided:       &agent.GuidedDecoding{Grammar: `root ::= "a"`},
	})
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("testdata/llamacpp_request.json")
	if err != nil {
		t.Fatal(err)
	}
	if got, exp := canonJSON(t, *body), canonJSON(t, want); got != exp {
		t.Fatalf("request body\n got %s\nwant %s", got, exp)
	}
}

// With nothing set, the preset points at llama-server's default address and
// sends a placeholder model, since chakra always sends one.
func TestLlamaCppPresetDefaults(t *testing.T) {
	p, err := NewLlamaCpp(LlamaCppConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if p.cfg.BaseURL != "http://localhost:8080/v1" || p.cfg.Model != "llama.cpp" {
		t.Errorf("defaults: base %q, model %q", p.cfg.BaseURL, p.cfg.Model)
	}
	ts, body, _ := recordingServer(t)
	p, _ = NewLlamaCpp(LlamaCppConfig{BaseURL: ts.URL})
	if _, err := p.Generate(context.Background(), agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "q"}}}); err != nil {
		t.Fatal(err)
	}
	var sent struct {
		Model       string   `json:"model"`
		Temperature *float64 `json:"temperature"`
	}
	json.Unmarshal(*body, &sent)
	if sent.Model != "llama.cpp" || sent.Temperature != nil {
		t.Errorf("sent model %q, temperature %v: the preset must not pick a temperature", sent.Model, sent.Temperature)
	}
}

// Ollama's preset sends a seed and a JSON schema as response_format, on
// Generate and Stream alike. It refuses a grammar or regex before any request
// leaves. It also refuses a schema alongside ResponseSchema, because both
// would use the same field. The control is a plain request, and it has no
// response_format.
func TestOllamaPresetSendsSeedAndSchemaAndRefusesAGrammar(t *testing.T) {
	ts, body, hits := recordingServer(t)
	p, err := NewOllama(OllamaConfig{BaseURL: ts.URL, Model: "qwen2.5-coder:7b"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	msgs := []agent.Message{{Role: agent.RoleUser, Text: "q"}}
	schema := core.NewRawJSON([]byte(`{"type":"object","properties":{"ok":{"type":"boolean"}}}`))
	for name, req := range map[string]agent.ProviderRequest{
		"grammar":                   {Messages: msgs, Guided: &agent.GuidedDecoding{Grammar: `root ::= "a"`}},
		"regex":                     {Messages: msgs, Guided: &agent.GuidedDecoding{Regex: `[a-z]+`}},
		"schema and ResponseSchema": {Messages: msgs, Guided: &agent.GuidedDecoding{JSONSchema: schema}, ResponseSchema: schema},
	} {
		_, gerr := p.Generate(ctx, req)
		_, serr := p.Stream(ctx, req)
		if !errors.Is(gerr, agent.ErrUnsupportedParam) || !errors.Is(serr, agent.ErrUnsupportedParam) {
			t.Errorf("%s: %v / %v, want ErrUnsupportedParam", name, gerr, serr)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("refused requests reached the server %d times", hits.Load())
	}
	wantFormat := `{"json_schema":{"name":"guided","schema":{"properties":{"ok":{"type":"boolean"}},"type":"object"}},"type":"json_schema"}`
	req := agent.ProviderRequest{Messages: msgs, Seed: intPtr(4), Guided: &agent.GuidedDecoding{JSONSchema: schema}}
	for _, how := range []string{"Generate", "Stream"} {
		if how == "Generate" {
			_, err = p.Generate(ctx, req)
		} else {
			var s agent.Stream
			if s, err = p.Stream(ctx, req); err == nil {
				s.Close()
			}
		}
		if err != nil {
			t.Fatalf("%s: %v", how, err)
		}
		var sent map[string]json.RawMessage
		json.Unmarshal(*body, &sent)
		if got := canonJSON(t, sent["response_format"]); got != wantFormat || string(sent["seed"]) != "4" || sent["grammar"] != nil || sent["cache_prompt"] != nil {
			t.Errorf("%s sent response_format %s, seed %s", how, got, sent["seed"])
		}
	}
	if _, err := p.Generate(ctx, agent.ProviderRequest{Messages: msgs}); err != nil {
		t.Fatal(err)
	}
	var plain map[string]any
	json.Unmarshal(*body, &plain)
	if plain["response_format"] != nil {
		t.Errorf("control: a plain request sent %v", plain["response_format"])
	}
}

func TestOllamaPresetDefaultsAndRequiresAModel(t *testing.T) {
	if _, err := NewOllama(OllamaConfig{}); err == nil {
		t.Errorf("no model: no error")
	}
	p, err := NewOllama(OllamaConfig{Model: "m"})
	if err != nil || p.cfg.BaseURL != "http://localhost:11434/v1" {
		t.Errorf("default base %v %v", p, err)
	}
}

// plainProvider implements Provider and nothing else.
type plainProvider struct{ *chakratest.StubProvider }

func TestCapabilitiesOfEachProvider(t *testing.T) {
	llama, _ := NewLlamaCpp(LlamaCppConfig{})
	ollama, _ := NewOllama(OllamaConfig{Model: "m"})
	vllm := openaiFor(t, OpenAIConfig{GuidedDialect: GuidedDialectVLLM})
	vllmPreset, _ := NewVLLM(VLLMConfig{Model: "m"})
	anth, _ := NewAnthropic(AnthropicConfig{Model: "m", APIKey: "k"})
	anthTemp, _ := NewAnthropic(AnthropicConfig{Model: "m", APIKey: "k", Temperature: true})
	plain := plainProvider{chakratest.NewStubProvider()}
	gpt5 := openaiFor(t, OpenAIConfig{NoTemperature: true})
	noSeed := openaiFor(t, OpenAIConfig{NoSeed: true})
	resp, _ := NewResponses(ResponsesConfig{BaseURL: "http://unused", Model: "m"})
	respTemp, _ := NewResponses(ResponsesConfig{BaseURL: "http://unused", Model: "m", Temperature: true})
	fo := func(a, b agent.Provider) agent.Provider {
		f, err := NewFailover(FailoverConfig{Primary: a, Backup: b})
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	for _, c := range []struct {
		name   string
		p      agent.Provider
		guided []string
		seed   bool
		temp   bool
	}{
		{"llama.cpp", llama, []string{agent.GuidedGrammar, agent.GuidedJSONSchema}, true, true},
		{"vllm", vllm, []string{agent.GuidedGrammar, agent.GuidedRegex, agent.GuidedJSONSchema}, true, true},
		{"vllm preset", vllmPreset, []string{agent.GuidedGrammar, agent.GuidedRegex, agent.GuidedJSONSchema}, true, true},
		{"ollama", ollama, []string{agent.GuidedJSONSchema}, true, true},
		{"openai with NoTemperature", gpt5, nil, true, false},
		{"openai with NoSeed", noSeed, nil, false, true},
		{"responses", resp, nil, false, false},
		{"responses with Temperature", respTemp, nil, false, true},
		{"anthropic", anth, nil, false, false},
		{"anthropic with Temperature", anthTemp, nil, false, true},
		{"thinking over llama.cpp", NewThinking(llama, "<think>", "</think>"), []string{agent.GuidedGrammar, agent.GuidedJSONSchema}, true, true},
		{"thinking over anthropic", NewThinking(anth, "<think>", "</think>"), nil, false, false},
		{"failover llama.cpp then vllm", fo(llama, vllm), []string{agent.GuidedGrammar, agent.GuidedJSONSchema}, true, true},
		{"failover vllm then anthropic", fo(vllm, anth), nil, false, false},
		{"failover vllm then openai with NoTemperature", fo(vllm, gpt5), nil, true, false},
		{"failover over a provider that can't say", fo(llama, plain), nil, false, false},
		{"control: a provider that can't say", plain, nil, false, false},
	} {
		got := agent.CapabilitiesOf(c.p)
		if !slices.Equal(got.Guided, c.guided) || got.Seed != c.seed || got.Temperature != c.temp {
			t.Errorf("%s: %+v, want guided %v seed %v temperature %v", c.name, got, c.guided, c.seed, c.temp)
		}
	}
}

func TestCanGuide(t *testing.T) {
	llama, _ := NewLlamaCpp(LlamaCppConfig{})
	ollama, _ := NewOllama(OllamaConfig{Model: "m"})
	if agent.CapabilitiesOf(ollama).CanGuide(&agent.GuidedDecoding{Grammar: "g"}) || !agent.CapabilitiesOf(ollama).CanGuide(&agent.GuidedDecoding{JSONSchema: core.NewRawJSON([]byte(`{}`))}) {
		t.Errorf("ollama: %+v", agent.CapabilitiesOf(ollama))
	}
	c := agent.CapabilitiesOf(llama)
	for _, tc := range []struct {
		name string
		g    *agent.GuidedDecoding
		want bool
	}{
		{"no constraint", nil, true},
		{"grammar", &agent.GuidedDecoding{Grammar: "g"}, true},
		{"json schema", &agent.GuidedDecoding{JSONSchema: core.NewRawJSON([]byte(`{}`))}, true},
		{"regex", &agent.GuidedDecoding{Regex: "r"}, false},
		{"none set", &agent.GuidedDecoding{}, false},
		{"two set", &agent.GuidedDecoding{Grammar: "g", Regex: "r"}, false},
	} {
		if got := c.CanGuide(tc.g); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
	if (agent.Capabilities{}).CanGuide(&agent.GuidedDecoding{Grammar: "g"}) {
		t.Errorf("control: nothing reported, yet a grammar fits")
	}
}

// Picture wordprob's 1.7B calibration on a rented GPU through iplane: Qwen3
// with its thinking off, a seed per repeat, a regex holding the last line to
// "Answer: <n>", and logprobs for the cascade's gate. The vLLM preset sends
// each in the form vLLM reads (#438). It sends no cache_prompt, which is
// llama-server's field, since vLLM caches prefixes on its own.
func TestVLLMPresetSendsWhatVLLMReads(t *testing.T) {
	ts, body, _ := recordingServer(t)
	p, err := NewVLLM(VLLMConfig{BaseURL: ts.URL, Model: "Qwen/Qwen3-14B", Thinking: boolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Generate(context.Background(), agent.ProviderRequest{
		Messages: []agent.Message{{Role: agent.RoleUser, Text: "2+2?"}},
		Seed:     intPtr(3),
		Guided:   &agent.GuidedDecoding{Regex: `Answer: \d+`},
		Logprobs: &agent.LogprobsRequest{TopK: 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	var sent map[string]json.RawMessage
	if err := json.Unmarshal(*body, &sent); err != nil {
		t.Fatal(err)
	}
	for field, want := range map[string]string{
		"model":                `"Qwen/Qwen3-14B"`,
		"chat_template_kwargs": `{"enable_thinking":false}`,
		"structured_outputs":   `{"regex":"Answer: \\d+"}`,
		"seed":                 `3`,
		"logprobs":             `true`,
		"top_logprobs":         `2`,
		"max_tokens":           `4096`,
	} {
		if got := string(sent[field]); got != want {
			t.Errorf("%s: sent %s, want %s", field, got, want)
		}
	}
	if _, ok := sent["cache_prompt"]; ok {
		t.Errorf("sent cache_prompt, a llama-server field")
	}
	if _, ok := sent["grammar"]; ok {
		t.Errorf("sent grammar, which vLLM ignores")
	}
}

// With Thinking unset the preset leaves the template's default alone. It
// points at vLLM's own address when BaseURL is empty, and refuses an empty
// Model, since vLLM and iplane's router both pick by it.
func TestVLLMPresetDefaultsAndRequiresAModel(t *testing.T) {
	if _, err := NewVLLM(VLLMConfig{}); err == nil {
		t.Error("NewVLLM with no Model: no error")
	}
	p, err := NewVLLM(VLLMConfig{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if p.cfg.BaseURL != DefaultVLLMBaseURL || DefaultVLLMBaseURL != "http://localhost:8000/v1" {
		t.Errorf("base %q, DefaultVLLMBaseURL %q", p.cfg.BaseURL, DefaultVLLMBaseURL)
	}
	ts, body, _ := recordingServer(t)
	p, _ = NewVLLM(VLLMConfig{BaseURL: ts.URL, Model: "m"})
	if _, err := p.Generate(context.Background(), agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "q"}}}); err != nil {
		t.Fatal(err)
	}
	var sent map[string]json.RawMessage
	json.Unmarshal(*body, &sent)
	if k, ok := sent["chat_template_kwargs"]; ok {
		t.Errorf("Thinking unset sent chat_template_kwargs %s", k)
	}
}

// vLLM reads frequency_penalty and presence_penalty. Its repeat penalty is
// named repetition_penalty, and it has no DRY sampler, so the preset refuses
// those rather than send names vLLM would drop.
func TestVLLMPresetRefusesPenaltiesItCannotSend(t *testing.T) {
	ts, _, hits := recordingServer(t)
	p, _ := NewVLLM(VLLMConfig{BaseURL: ts.URL, Model: "m"})
	q := []agent.Message{{Role: agent.RoleUser, Text: "q"}}
	if _, err := p.Generate(context.Background(), agent.ProviderRequest{Messages: q, Penalties: &agent.SamplingPenalties{Frequency: floatPtr(0.2), Presence: floatPtr(0.3)}}); err != nil {
		t.Errorf("frequency and presence: %v", err)
	}
	for name, pen := range map[string]*agent.SamplingPenalties{
		"repeat": {Repeat: floatPtr(1.1)},
		"dry":    {DRYMultiplier: floatPtr(0.8)},
	} {
		if _, err := p.Generate(context.Background(), agent.ProviderRequest{Messages: q, Penalties: pen}); !errors.Is(err, agent.ErrUnsupportedParam) {
			t.Errorf("%s: err %v, want ErrUnsupportedParam", name, err)
		}
	}
	if n := hits.Load(); n != 1 {
		t.Errorf("%d requests reached the server, want 1", n)
	}
}
