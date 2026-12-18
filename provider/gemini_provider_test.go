package provider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/panyam/mcpkit/core"

	agent "github.com/panyam/chakra"
)

// geminiFake answers each request with the next of bodies, and the last one
// after that. It records each request's path, key header and body.
type geminiFake struct {
	bodies []string
	paths  []string
	keys   []string
	reqs   []map[string]any
}

func (f *geminiFake) serve(t *testing.T) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req map[string]any
		json.Unmarshal(raw, &req)
		f.paths = append(f.paths, r.URL.RequestURI())
		f.keys = append(f.keys, r.Header.Get("x-goog-api-key"))
		f.reqs = append(f.reqs, req)
		i := min(len(f.reqs)-1, len(f.bodies)-1)
		if strings.Contains(r.URL.RawQuery, "alt=sse") {
			w.Header().Set("Content-Type", "text/event-stream")
		}
		io.WriteString(w, f.bodies[i])
	}))
	t.Cleanup(ts.Close)
	return ts
}

func newTestGemini(t *testing.T, cfg GeminiConfig) *Gemini {
	t.Helper()
	p, err := NewGemini(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// get walks a decoded request by keys and list indexes.
func get(v any, path ...any) any {
	for _, k := range path {
		switch key := k.(type) {
		case string:
			m, _ := v.(map[string]any)
			v = m[key]
		case int:
			l, _ := v.([]any)
			if key >= len(l) {
				return nil
			}
			v = l[key]
		}
	}
	return v
}

func asJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestGeminiRequestShape(t *testing.T) {
	f := &geminiFake{bodies: []string{`{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`}}
	ts := f.serve(t)
	p := newTestGemini(t, GeminiConfig{BaseURL: ts.URL, Model: "models/gemini-x", APIKey: "k1", MaxTokens: 100, Effort: "low"})
	temp, seed, freq := 0.2, 7, 0.5
	_, err := p.Generate(context.Background(), agent.ProviderRequest{
		Instructions: "be brief",
		Messages: []agent.Message{
			{Role: agent.RoleUser, Text: "weather in Paris and Rome?"},
			{Role: agent.RoleAssistant, Text: "checking", ToolCalls: []agent.ToolCall{
				{ID: "c1", Name: "weather.current", Args: core.NewRawJSON([]byte(`{"city":"Paris"}`))},
				{ID: "c2", Name: "weather.current", Args: core.NewRawJSON([]byte(`{"city":"Rome"}`))},
			}},
			{Role: agent.RoleTool, ToolCallID: "c1", Text: "sunny"},
			{Role: agent.RoleTool, ToolCallID: "c2", Text: "rain"},
			{Role: agent.RoleSystem, Text: "note: be kind"},
		},
		Tools: []core.ToolDef{{Name: "weather.current", Description: "now", InputSchema: map[string]any{
			"type": "object", "properties": map[string]any{"city": map[string]any{"type": "string"}}, "required": []any{"city"},
		}}},
		ToolChoice:  agent.ToolChoiceFunc("weather.current"),
		Temperature: &temp,
		Seed:        &seed,
		Penalties:   &agent.SamplingPenalties{Frequency: &freq},
		Effort:      "high",
	})
	if err != nil {
		t.Fatal(err)
	}
	if f.paths[0] != "/models/gemini-x:generateContent" || f.keys[0] != "k1" {
		t.Fatalf("path %q key %q", f.paths[0], f.keys[0])
	}
	req := f.reqs[0]
	checks := []struct {
		path []any
		want string
	}{
		{[]any{"systemInstruction", "parts", 0, "text"}, `"be brief"`},
		{[]any{"contents", 0, "role"}, `"user"`},
		{[]any{"contents", 1, "role"}, `"model"`},
		{[]any{"contents", 1, "parts", 0, "text"}, `"checking"`},
		{[]any{"contents", 1, "parts", 1, "functionCall"}, `{"args":{"city":"Paris"},"id":"c1","name":"weather_current"}`},
		// No signature was seen for this step, so its first call gets the
		// placeholder and the second gets none.
		{[]any{"contents", 1, "parts", 1, "thoughtSignature"}, `"` + PlaceholderThoughtSignature + `"`},
		{[]any{"contents", 1, "parts", 2, "thoughtSignature"}, `null`},
		// Both results, and the system note, join one user turn.
		{[]any{"contents", 2, "role"}, `"user"`},
		{[]any{"contents", 2, "parts", 0, "functionResponse"}, `{"id":"c1","name":"weather_current","response":{"result":"sunny"}}`},
		{[]any{"contents", 2, "parts", 1, "functionResponse", "response", "result"}, `"rain"`},
		{[]any{"contents", 2, "parts", 2, "text"}, `"note: be kind"`},
		{[]any{"contents", 3}, `null`},
		{[]any{"tools", 0, "functionDeclarations", 0, "name"}, `"weather_current"`},
		{[]any{"tools", 0, "functionDeclarations", 0, "parameters", "required"}, `["city"]`},
		{[]any{"toolConfig", "functionCallingConfig"}, `{"allowedFunctionNames":["weather_current"],"mode":"ANY"}`},
		{[]any{"generationConfig", "temperature"}, `0.2`},
		{[]any{"generationConfig", "seed"}, `7`},
		{[]any{"generationConfig", "maxOutputTokens"}, `100`},
		{[]any{"generationConfig", "frequencyPenalty"}, `0.5`},
		{[]any{"generationConfig", "presencePenalty"}, `null`},
		// The request's effort wins over the config's.
		{[]any{"generationConfig", "thinkingConfig"}, `{"includeThoughts":true,"thinkingLevel":"high"}`},
	}
	for _, c := range checks {
		if got := asJSON(get(req, c.path...)); got != c.want {
			t.Errorf("%v = %s, want %s", c.path, got, c.want)
		}
	}
}

// A thinking model signs its calls, and may send no call IDs. The next
// request sends each signature back with its call, and sends no ID for a
// call the provider had to name itself.
func TestGeminiSendsBackSignaturesAndOmitsMintedIDs(t *testing.T) {
	f := &geminiFake{bodies: []string{
		`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"calc","args":{"expr":"2+3"}},"thoughtSignature":"SIG1"}]},"finishReason":"STOP"}]}`,
		`{"candidates":[{"content":{"parts":[{"text":"5"}]},"finishReason":"STOP"}]}`,
	}}
	ts := f.serve(t)
	p := newTestGemini(t, GeminiConfig{BaseURL: ts.URL, Model: "m"})
	res, err := p.Generate(context.Background(), agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "2+3?"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.ToolCalls) != 1 || res.ToolCalls[0].ID == "" || res.FinishReason != "tool_calls" {
		t.Fatalf("res = %+v", res)
	}
	if _, err := p.Generate(context.Background(), agent.ProviderRequest{Messages: toolTurn(res.ToolCalls[0], "5")}); err != nil {
		t.Fatal(err)
	}
	req := f.reqs[1]
	if got := asJSON(get(req, "contents", 1, "parts", 0)); got != `{"functionCall":{"args":{"expr":"2+3"},"name":"calc"},"thoughtSignature":"SIG1"}` {
		t.Errorf("call sent back as %s", got)
	}
	if got := asJSON(get(req, "contents", 2, "parts", 0)); got != `{"functionResponse":{"name":"calc","response":{"result":"5"}}}` {
		t.Errorf("result sent as %s", got)
	}
}

func TestGeminiStreamsTextReasoningCallsAndOneUsage(t *testing.T) {
	f := &geminiFake{bodies: []string{oaData(
		`{"candidates":[{"content":{"parts":[{"text":"pondering","thought":true}]}}],"usageMetadata":{"promptTokenCount":10}}`,
		`{"candidates":[{"content":{"parts":[{"text":"Let me "}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":2}}`,
		`{"candidates":[{"content":{"parts":[{"text":"check."},{"functionCall":{"name":"look","args":{"q":"x"}},"thoughtSignature":"S"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"thoughtsTokenCount":3,"cachedContentTokenCount":4,"toolUsePromptTokenCount":1}}`,
	)}}
	ts := f.serve(t)
	p := newTestGemini(t, GeminiConfig{BaseURL: ts.URL, Model: "m"})
	s, err := p.Stream(context.Background(), agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var kinds []agent.DeltaKind
	var acc agent.DeltaAccumulator
	for {
		d, err := s.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		kinds = append(kinds, d.Kind)
		acc.Add(d)
	}
	res := acc.Result()
	if f.paths[0] != "/models/m:streamGenerateContent?alt=sse" {
		t.Errorf("path = %q", f.paths[0])
	}
	if res.Reasoning != "pondering" || res.Text != "Let me check." || res.FinishReason != "tool_calls" {
		t.Errorf("res = %+v", res)
	}
	if len(res.ToolCalls) != 1 || res.ToolCalls[0].Name != "look" || string(res.ToolCalls[0].Args.Raw()) != `{"q":"x"}` {
		t.Errorf("calls = %+v", res.ToolCalls)
	}
	usages := 0
	for _, k := range kinds {
		if k == agent.DeltaUsage {
			usages++
		}
	}
	if usages != 1 {
		t.Errorf("%d usage deltas, want 1: %v", usages, kinds)
	}
	want := agent.Usage{InputTokens: 11, OutputTokens: 8, CachedInputTokens: 4, ReasoningTokens: 3}
	if res.Usage == nil || *res.Usage != want {
		t.Errorf("usage = %+v, want %+v", res.Usage, want)
	}
	if p.sigs.get(res.ToolCalls[0].ID) != "S" {
		t.Error("the streamed call's signature was not kept")
	}
}

func TestGeminiFinishReasons(t *testing.T) {
	cases := []struct {
		reason string
		call   bool
		want   string
	}{
		{"STOP", false, "stop"},
		{"STOP", true, "tool_calls"},
		{"MAX_TOKENS", false, "length"},
		{"SAFETY", false, "content_filter"},
		{"PROHIBITED_CONTENT", false, "content_filter"},
		{"MALFORMED_FUNCTION_CALL", false, "malformed_function_call"},
		{"", false, ""},
	}
	for _, c := range cases {
		if got := geminiFinish(c.reason, c.call); got != c.want {
			t.Errorf("geminiFinish(%q, %v) = %q, want %q", c.reason, c.call, got, c.want)
		}
	}
	blocked := geminiResponse{PromptFeedback: &struct {
		BlockReason string `json:"blockReason"`
	}{BlockReason: "OTHER"}}
	if got := blocked.finishReason(false); got != "content_filter" {
		t.Errorf("a blocked prompt finished %q", got)
	}
}

// Gemini answers 400 to most JSON Schema keywords outside its OpenAPI
// subset, so the provider drops them rather than fail the request.
func TestGeminiSchemaKeepsOnlyWhatGeminiTakes(t *testing.T) {
	schema := map[string]any{
		"$schema":              "https://json-schema.org/draft/2020-12/schema",
		"type":                 "object",
		"additionalProperties": false,
		"$defs":                map[string]any{"Point": map[string]any{"type": "object", "properties": map[string]any{"x": map[string]any{"type": "number", "exclusiveMinimum": 0}}}},
		"properties": map[string]any{
			"at":    map[string]any{"$ref": "#/$defs/Point"},
			"label": map[string]any{"type": []any{"string", "null"}, "maxLength": 9},
			"mode":  map[string]any{"const": "fast"},
			"level": map[string]any{"type": "integer", "enum": []any{1, 2}},
			"shape": map[string]any{"oneOf": []any{map[string]any{"type": "string"}, map[string]any{"type": "number"}}},
			"tags":  map[string]any{"type": "array", "items": map[string]any{"type": "string", "uniqueItems": true}},
		},
	}
	got := asJSON(geminiParameters(schema))
	want := `{"properties":{` +
		`"at":{"properties":{"x":{"type":"number"}},"type":"object"},` +
		`"label":{"maxLength":9,"nullable":true,"type":"string"},` +
		`"level":{"type":"integer"},` +
		`"mode":{"enum":["fast"]},` +
		`"shape":{"anyOf":[{"type":"string"},{"type":"number"}]},` +
		`"tags":{"items":{"type":"string"},"type":"array"}},` +
		`"type":"object"}`
	if got != want {
		t.Errorf("schema =\n%s\nwant\n%s", got, want)
	}
	// A tool that takes no arguments declares no parameters, since Gemini
	// refuses an object with no properties.
	if p := geminiParameters(map[string]any{"type": "object", "properties": map[string]any{}}); p != nil {
		t.Errorf("an empty object became %s", asJSON(p))
	}
	// A reference cycle stops instead of recursing forever.
	loop := map[string]any{"type": "object", "properties": map[string]any{"next": map[string]any{"$ref": "#"}}}
	if p := geminiParameters(loop); p == nil {
		t.Error("a self-referencing schema was dropped")
	}
}

func TestGeminiToolResultMedia(t *testing.T) {
	p := newTestGemini(t, GeminiConfig{Model: "m"})
	parts := p.toolResult(agent.Message{Role: agent.RoleTool, ToolCallID: "c1", Text: "see", Parts: []agent.Part{
		{Type: agent.PartImage, MimeType: "image/png", Data: "UE5H"},
		{Type: agent.PartImage, MimeType: "image/bmp", Data: "Qk0="},
		{Type: agent.PartAudio, MimeType: "audio/wav", Data: "UklG"},
	}}, "shot")
	if len(parts) != 3 {
		t.Fatalf("parts = %s", asJSON(parts))
	}
	if got := asJSON(parts[1]); got != `{"inlineData":{"data":"UE5H","mimeType":"image/png"}}` {
		t.Errorf("image part = %s", got)
	}
	if got := asJSON(parts[2]); got != `{"inlineData":{"data":"UklG","mimeType":"audio/wav"}}` {
		t.Errorf("audio part = %s", got)
	}
	text, _ := get(parts[0], "functionResponse", "response", "result").(string)
	if !strings.HasPrefix(text, "see") || !strings.Contains(text, "image/bmp") {
		t.Errorf("result text %q has no note for the bmp", text)
	}
}

func TestGeminiRefusesWhatItCannotSend(t *testing.T) {
	p := newTestGemini(t, GeminiConfig{Model: "m", BaseURL: "http://127.0.0.1:1"})
	repeat := 1.1
	for name, req := range map[string]agent.ProviderRequest{
		"guided":  {Guided: &agent.GuidedDecoding{Regex: "a+"}},
		"effort":  {Effort: agent.EffortNone},
		"penalty": {Penalties: &agent.SamplingPenalties{Repeat: &repeat}},
	} {
		if _, err := p.Generate(context.Background(), req); !errors.Is(err, agent.ErrUnsupportedParam) {
			t.Errorf("%s: err = %v, want ErrUnsupportedParam", name, err)
		}
		if _, err := p.Stream(context.Background(), req); !errors.Is(err, agent.ErrUnsupportedParam) {
			t.Errorf("%s: stream err = %v, want ErrUnsupportedParam", name, err)
		}
	}
	if _, err := NewGemini(GeminiConfig{Model: "m", Effort: "turbo"}); !errors.Is(err, agent.ErrUnsupportedParam) {
		t.Errorf("a config effort Gemini doesn't take was accepted: %v", err)
	}
	if _, err := NewGemini(GeminiConfig{}); err == nil {
		t.Error("a config with no model was accepted")
	}
}

// The structured finalize ends on the model's answer, and Gemini wants a
// user turn last, so the provider asks for the JSON in one.
func TestGeminiStructuredFinalizeEndsOnAUserTurn(t *testing.T) {
	f := &geminiFake{bodies: []string{`{"candidates":[{"content":{"parts":[{"text":"{}"}]},"finishReason":"STOP"}]}`}}
	ts := f.serve(t)
	p := newTestGemini(t, GeminiConfig{BaseURL: ts.URL, Model: "m", NoThoughts: true})
	_, err := p.Generate(context.Background(), agent.ProviderRequest{
		Messages:       []agent.Message{{Role: agent.RoleUser, Text: "name it"}, {Role: agent.RoleAssistant, Text: "trip"}},
		ResponseSchema: core.NewRawJSON([]byte(`{"type":"object"}`)),
	})
	if err != nil {
		t.Fatal(err)
	}
	req := f.reqs[0]
	if got := get(req, "contents", 2, "role"); got != "user" {
		t.Errorf("last turn role = %v, want user: %s", got, asJSON(req["contents"]))
	}
	if got := get(req, "generationConfig", "thinkingConfig"); got != nil {
		t.Errorf("NoThoughts still sent %s", asJSON(got))
	}
}

func TestSendWaitsAsLongAsGooglesRetryDelay(t *testing.T) {
	waits := recordWaits(t)
	srv, _ := scripted(t, []int{429}, nil, `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay": "17s"}]}}`)
	resp, err := send(srv)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(*waits) != 1 || (*waits)[0].Seconds() != 17 {
		t.Errorf("waits %v, want one of 17s", *waits)
	}
}
