package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestOpenAISendsLogprobsOnlyWhenAsked(t *testing.T) {
	p := openaiFor(t, OpenAIConfig{})
	if body := p.buildBody(ProviderRequest{}, false); body["logprobs"] != nil || body["top_logprobs"] != nil {
		t.Fatalf("unasked body has logprobs fields: %v", keysOf(body))
	}
	body := p.buildBody(ProviderRequest{Logprobs: &LogprobsRequest{TopK: 3}}, true)
	if body["logprobs"] != true || body["top_logprobs"] != 3 {
		t.Fatalf("logprobs = %v, top_logprobs = %v, want true and 3", body["logprobs"], body["top_logprobs"])
	}
	if body := p.buildBody(ProviderRequest{Logprobs: &LogprobsRequest{}}, false); body["top_logprobs"] != nil {
		t.Fatalf("TopK 0 sent top_logprobs = %v", body["top_logprobs"])
	}
	if !CapabilitiesOf(p).Logprobs {
		t.Fatal("OpenAIProvider reports no logprobs")
	}
}

func TestOpenAINoLogprobsLeavesThemOut(t *testing.T) {
	p := openaiFor(t, OpenAIConfig{NoLogprobs: true})
	if body := p.buildBody(ProviderRequest{Logprobs: &LogprobsRequest{TopK: 2}}, false); body["logprobs"] != nil {
		t.Fatalf("NoLogprobs body has logprobs = %v", body["logprobs"])
	}
	if CapabilitiesOf(p).Logprobs {
		t.Fatal("NoLogprobs still reports logprobs")
	}
}

// serveFixture answers every request with the file, as SSE when the
// request streams.
func serveFixture(t *testing.T, plain, sse string) *httptest.Server {
	t.Helper()
	read := func(name string) []byte {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		if body["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			for _, line := range strings.Split(strings.TrimSpace(string(read(sse))), "\n") {
				_, _ = io.WriteString(w, "data: "+line+"\n\n")
			}
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(read(plain))
	}))
	t.Cleanup(ts.Close)
	return ts
}

// The fixtures are llama.cpp's reply from Qwen3 1.7B to "What is 17*23?",
// with logprobs and two alternatives, recorded plain and streamed.
func TestOpenAIParsesLlamaCppLogprobs(t *testing.T) {
	ts := serveFixture(t, "testdata/llamacpp_logprobs.json", "testdata/llamacpp_logprobs_stream.txt")
	p := openaiFor(t, OpenAIConfig{BaseURL: ts.URL})
	req := ProviderRequest{Messages: []Message{{Role: RoleUser, Text: "q"}}, Logprobs: &LogprobsRequest{TopK: 2}}

	resp, err := p.Generate(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Logprobs) != 20 {
		t.Fatalf("Generate got %d logprobs, want 20", len(resp.Logprobs))
	}
	first := resp.Logprobs[0]
	if first.Token != "1" || first.Logprob != -0.03883177414536476 || len(first.Top) != 2 || first.Top[1].Token != "To" {
		t.Fatalf("first token = %+v", first)
	}
	if joined := joinTokens(resp.Logprobs); joined != resp.Text {
		t.Fatalf("tokens %q don't spell the text %q", joined, resp.Text)
	}

	s, err := p.Stream(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	var acc DeltaAccumulator
	for {
		d, err := s.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		acc.Add(d)
	}
	streamed := acc.Result()
	if len(streamed.Logprobs) != 17 {
		t.Fatalf("Stream got %d logprobs, want one per streamed token (17)", len(streamed.Logprobs))
	}
	if got := joinTokens(streamed.Logprobs); got != streamed.Text {
		t.Fatalf("streamed tokens %q don't spell the text %q", got, streamed.Text)
	}
}

func joinTokens(ts []TokenLogprob) string {
	var b strings.Builder
	for _, t := range ts {
		b.WriteString(t.Token)
	}
	return b.String()
}

func TestAnthropicIgnoresALogprobsRequest(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
	}))
	defer ts.Close()
	p, err := NewAnthropicProvider(AnthropicConfig{BaseURL: ts.URL, Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := p.Generate(context.Background(), ProviderRequest{Messages: []Message{{Role: RoleUser, Text: "q"}}, Logprobs: &LogprobsRequest{}})
	if err != nil {
		t.Fatalf("a logprobs request was refused: %v", err)
	}
	if resp.Text != "hi" || resp.Logprobs != nil {
		t.Fatalf("resp = %+v, want the text and no logprobs", resp)
	}
	if CapabilitiesOf(p).Logprobs {
		t.Fatal("AnthropicProvider reports logprobs")
	}
}

func TestATurnCarriesItsLastCallsLogprobs(t *testing.T) {
	lp := []TokenLogprob{{Token: "Answer:", Logprob: -0.1}, {Token: " 7", Logprob: -1.5}}
	p := NewStubProvider(
		StubTurn{Text: "looking", Logprobs: []TokenLogprob{{Token: "looking", Logprob: -3}}, ToolCalls: []ToolCall{{ID: "c1", Name: "nope"}}},
		StubTurn{Text: "Answer: 7", Logprobs: lp},
	)
	r, err := NewRunner(RunnerConfig{Provider: p, Generation: GenerationParams{Logprobs: &LogprobsRequest{TopK: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Run(context.Background(), []Message{{Role: RoleUser, Text: "q"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Logprobs) != 2 || res.Logprobs[1].Token != " 7" {
		t.Fatalf("turn logprobs = %+v, want the last call's %+v", res.Logprobs, lp)
	}
	for i, req := range p.Requests() {
		if req.Logprobs == nil || req.Logprobs.TopK != 1 {
			t.Errorf("request %d Logprobs = %+v, want TopK 1", i, req.Logprobs)
		}
	}
}

func TestGenerationLogprobsMerge(t *testing.T) {
	base := GenerationParams{Logprobs: &LogprobsRequest{TopK: 1}}
	if got := base.merge(GenerationParams{}); got.Logprobs == nil || got.Logprobs.TopK != 1 {
		t.Fatalf("an empty turn dropped the config's logprobs: %+v", got.Logprobs)
	}
	if got := base.merge(GenerationParams{Logprobs: &LogprobsRequest{TopK: 5}}); got.Logprobs.TopK != 5 {
		t.Fatalf("the turn's logprobs didn't win: %+v", got.Logprobs)
	}
}

func TestThinkingStreamPassesLogprobsWithoutSplittingATag(t *testing.T) {
	lp := func(tok string) Delta { return Delta{Kind: DeltaLogprobs, Logprobs: []TokenLogprob{{Token: tok}}} }
	inner := NewStubProvider(StubTurn{Deltas: []Delta{
		{Kind: DeltaText, Text: "<thi"}, lp("<thi"),
		{Kind: DeltaText, Text: "nk>hm</think>ok"}, lp("nk>hm</think>ok"),
		{Kind: DeltaFinish, FinishReason: "stop"},
	}})
	s, err := NewThinkingProvider(inner, "<think>", "</think>").Stream(context.Background(), ProviderRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var acc DeltaAccumulator
	for {
		d, err := s.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		acc.Add(d)
	}
	res := acc.Result()
	if res.Text != "ok" || res.Reasoning != "hm" || len(res.Logprobs) != 2 {
		t.Fatalf("text %q, reasoning %q, %d logprobs; want ok, hm, 2", res.Text, res.Reasoning, len(res.Logprobs))
	}
}

func TestLogprobsAfterScoresTheAnswerSpan(t *testing.T) {
	toks := []TokenLogprob{
		{Token: "17 × 23 = 391", Logprob: -0.01},
		{Token: "\nAnswer", Logprob: -0.02},
		{Token: ":", Logprob: -0.01},
		{Token: " 39", Logprob: -0.7},
		{Token: "1", Logprob: -2.3},
		{Token: "", Logprob: -0.001},
	}
	span, ok := LogprobsAfter(toks, "Answer:")
	if !ok || len(span) != 3 || span[0].Token != " 39" {
		t.Fatalf("span = %+v (ok %v), want from \" 39\" on", span, ok)
	}
	st := StatsOf(span)
	if st.Tokens != 3 || st.Min != -2.3 || st.Mean != (-0.7-2.3-0.001)/3 {
		t.Fatalf("stats = %+v", st)
	}
	if straddle, _ := LogprobsAfter([]TokenLogprob{{Token: "Answ"}, {Token: "er: 5"}}, "Answer:"); len(straddle) != 1 {
		t.Fatalf("a token straddling the marker's end was dropped: %+v", straddle)
	}
	if _, ok := LogprobsAfter(toks, "Final:"); ok {
		t.Fatal("found a marker that isn't there")
	}
	if StatsOf(nil) != (LogprobStats{}) {
		t.Fatal("no tokens should score zero")
	}
}
