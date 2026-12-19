package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/panyam/mcpkit/core"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
)

func newTestResponsesProvider(t *testing.T, url string, cfg ResponsesConfig) *Responses {
	t.Helper()
	cfg.BaseURL, cfg.Model = url, "test-model"
	p, err := NewResponses(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// rsFake is a Responses endpoint that numbers its responses and records each
// request body. reply builds the SSE body for the nth request (from 1).
type rsFake struct {
	mu    sync.Mutex
	reqs  []map[string]any
	reply func(n int, req map[string]any) (status int, body string)
}

func (f *rsFake) serve(t *testing.T) *httptest.Server {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/responses" {
			t.Errorf("path = %s", r.URL.Path)
		}
		var req map[string]any
		json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		f.reqs = append(f.reqs, req)
		n := len(f.reqs)
		f.mu.Unlock()
		status, body := f.reply(n, req)
		if status != 0 && status != 200 {
			w.WriteHeader(status)
			io.WriteString(w, body)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, body)
	}))
	t.Cleanup(ts.Close)
	return ts
}

func (f *rsFake) request(i int) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reqs[i]
}

// rsCallThenText replies with one function call on odd requests and text on
// even ones, each response numbered resp_<n>.
func rsReplyCall(n int, name string) string {
	id := fmt.Sprintf("resp_%d", n)
	return rsData(
		fmt.Sprintf(`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","call_id":"call_%d","name":%q,"arguments":""}}`, n, name),
		`{"type":"response.function_call_arguments.delta","output_index":0,"delta":"{}"}`,
		rsCompleted(id, 10, 2))
}

func rsReplyText(n int, text string) string {
	id := fmt.Sprintf("resp_%d", n)
	return rsData(fmt.Sprintf(`{"type":"response.output_text.delta","output_index":0,"delta":%q}`, text), rsCompleted(id, 10, 2))
}

func inputItems(req map[string]any) []map[string]any {
	var out []map[string]any
	items, _ := req["input"].([]any)
	for _, it := range items {
		out = append(out, it.(map[string]any))
	}
	return out
}

func TestResponsesRequestWireShape(t *testing.T) {
	temp := 0.2
	p := newTestResponsesProvider(t, "http://unused", ResponsesConfig{ReasoningEffort: "low", Temperature: true})
	req := agent.ProviderRequest{
		Instructions: "be brief",
		Messages: []agent.Message{
			{Role: agent.RoleUser, Text: "hi"},
			{Role: agent.RoleAssistant, Text: "checking", ToolCalls: []agent.ToolCall{{ID: "c1", Name: "echo", Args: core.NewRawJSON(json.RawMessage(`{"message":"x"}`))}}},
			{Role: agent.RoleTool, ToolCallID: "c1", Text: "echo: x"},
		},
		Tools:       []core.ToolDef{{Name: "echo", Description: "echoes", InputSchema: map[string]any{"type": "object"}}},
		Temperature: &temp,
		MaxTokens:   64,
		ToolChoice:  agent.ToolChoiceFunc("echo"),
	}
	got, err := json.Marshal(p.buildBody(req, req.Messages, "", true))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"input":[{"content":"hi","role":"user"},{"content":"checking","role":"assistant"},{"arguments":"{\"message\":\"x\"}","call_id":"c1","name":"echo","type":"function_call"},{"call_id":"c1","output":"echo: x","type":"function_call_output"}],"instructions":"be brief","max_output_tokens":64,"model":"test-model","reasoning":{"effort":"low","summary":"auto"},"store":true,"stream":true,"temperature":0.2,"tool_choice":{"name":"echo","type":"function"},"tools":[{"description":"echoes","name":"echo","parameters":{"type":"object"},"type":"function"}]}`
	if string(got) != want {
		t.Fatalf("wire shape drift:\n got: %s\nwant: %s", got, want)
	}
}

func TestResponsesRefusesSeedAndGuided(t *testing.T) {
	p := newTestResponsesProvider(t, "http://unused", ResponsesConfig{})
	seed := 1
	if _, err := p.Stream(context.Background(), agent.ProviderRequest{Seed: &seed}); !errors.Is(err, agent.ErrUnsupportedParam) {
		t.Fatalf("seed: %v", err)
	}
	if _, err := p.Generate(context.Background(), agent.ProviderRequest{Guided: &agent.GuidedDecoding{Regex: "a"}}); !errors.Is(err, agent.ErrUnsupportedParam) {
		t.Fatalf("guided: %v", err)
	}
	if c := agent.CapabilitiesOf(p); c.Seed || len(c.Guided) != 0 {
		t.Fatalf("capabilities = %+v", c)
	}
}

func TestResponsesIncompleteIsLength(t *testing.T) {
	ts := rawServer(t, nil, "text/event-stream", rsData(
		`{"type":"response.output_text.delta","output_index":0,"delta":"cut"}`,
		`{"type":"response.incomplete","response":{"id":"resp_1","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}}}`))
	s, err := newTestResponsesProvider(t, ts.URL, ResponsesConfig{}).Stream(context.Background(), agent.ProviderRequest{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if res := drain(t, s); res.Text != "cut" || res.FinishReason != "length" {
		t.Fatalf("res = %+v", res)
	}
}

func TestResponsesFailedEventIsAnError(t *testing.T) {
	ts := rawServer(t, nil, "text/event-stream", rsData(
		`{"type":"response.failed","response":{"id":"resp_1","status":"failed","error":{"code":"server_error","message":"boom"}}}`))
	s, err := newTestResponsesProvider(t, ts.URL, ResponsesConfig{}).Stream(context.Background(), agent.ProviderRequest{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Recv(); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("want failure carrying the server message, got %v", err)
	}
}

// A three-step tool turn runs through a real Runner. The second and third
// model calls chain from the previous response and send only the tool output.
func TestResponsesRunnerChainsToolSteps(t *testing.T) {
	f := &rsFake{reply: func(n int, _ map[string]any) (int, string) {
		if n < 3 {
			return 0, rsReplyCall(n, "look")
		}
		return 0, rsReplyText(n, "done")
	}}
	ts := f.serve(t)
	var notes []string
	p := newTestResponsesProvider(t, ts.URL, ResponsesConfig{OnFullHistory: func(r string) { notes = append(notes, r) }})
	src := agent.NewFuncSource()
	agent.AddFunc(src, "look", "looks", func(context.Context, struct{}) (string, error) { return "seen", nil })
	r, err := agent.NewRunner(agent.RunnerConfig{Provider: p, Tools: src, Instructions: "sys"})
	if err != nil {
		t.Fatal(err)
	}
	history := []agent.Message{{Role: agent.RoleUser, Text: "go"}}
	res, err := r.Run(context.Background(), history, func(agent.Event) {})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "done" || len(f.reqs) != 3 {
		t.Fatalf("text=%q requests=%d", res.Text, len(f.reqs))
	}
	if _, ok := f.request(0)["previous_response_id"]; ok {
		t.Fatal("first request must not chain")
	}
	for i, want := range []string{"resp_1", "resp_2"} {
		req := f.request(i + 1)
		if req["previous_response_id"] != want {
			t.Fatalf("request %d previous_response_id = %v, want %s", i+2, req["previous_response_id"], want)
		}
		items := inputItems(req)
		if len(items) != 1 || items[0]["type"] != "function_call_output" || items[0]["call_id"] != fmt.Sprintf("call_%d", i+1) {
			t.Fatalf("request %d input = %v, want only the tool output", i+2, items)
		}
		if req["instructions"] != "sys" || req["tools"] == nil {
			t.Fatalf("request %d must resend instructions and tools: %v", i+2, req)
		}
	}
	if len(notes) != 0 {
		t.Fatalf("OnFullHistory fired on a chained turn: %v", notes)
	}

	// The next turn chains too. The user message follows the turn's last
	// assistant message.
	history = append(history, res.Messages...)
	history = append(history, agent.Message{Role: agent.RoleUser, Text: "again"})
	if _, err := r.Run(context.Background(), history, func(agent.Event) {}); err != nil {
		t.Fatal(err)
	}
	next := f.request(3)
	if next["previous_response_id"] != "resp_3" || len(inputItems(next)) != 1 {
		t.Fatalf("next turn = %v", next)
	}
}

// This is the ticket's acceptance case. Compaction replaces the history's head.
// After that, no stored response matches the history. So the request sends the
// full compacted history and chains from nothing, and OnFullHistory says why.
func TestResponsesCompactedHistoryDropsCursor(t *testing.T) {
	f := &rsFake{reply: func(n int, _ map[string]any) (int, string) { return 0, rsReplyText(n, "ok") }}
	ts := f.serve(t)
	var notes []string
	p := newTestResponsesProvider(t, ts.URL, ResponsesConfig{OnFullHistory: func(r string) { notes = append(notes, r) }})

	full := []agent.Message{{Role: agent.RoleUser, Text: "first"}}
	res := drainGenerate(t, p, full)
	full = append(full, agent.Message{Role: agent.RoleAssistant, Text: res.Text}, agent.Message{Role: agent.RoleUser, Text: "second"})
	drainGenerate(t, p, full)
	if f.request(1)["previous_response_id"] != "resp_1" {
		t.Fatalf("uncompacted history should chain: %v", f.request(1))
	}

	compacted := []agent.Message{
		{Role: agent.RoleSystem, Text: "summary of: first / ok"},
		{Role: agent.RoleAssistant, Text: "ok"},
		{Role: agent.RoleUser, Text: "third"},
	}
	drainGenerate(t, p, compacted)
	req := f.request(2)
	if _, ok := req["previous_response_id"]; ok {
		t.Fatalf("compacted history must not chain: %v", req)
	}
	if got := len(inputItems(req)); got != len(compacted) {
		t.Fatalf("compacted request sent %d items, want the full %d", got, len(compacted))
	}
	if len(notes) != 1 || notes[0] != FullHistoryNoCursor {
		t.Fatalf("notes = %v", notes)
	}
}

func drainGenerate(t *testing.T, p agent.Provider, msgs []agent.Message) *agent.ProviderResponse {
	t.Helper()
	s, err := p.Stream(context.Background(), agent.ProviderRequest{Messages: msgs})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	return drain(t, s)
}

func TestResponsesStaleCursorRetriesWithFullHistory(t *testing.T) {
	f := &rsFake{reply: func(n int, req map[string]any) (int, string) {
		if _, chained := req["previous_response_id"]; chained {
			return 404, `{"error":{"message":"Previous response with id 'resp_1' not found.","code":"previous_response_not_found","param":"previous_response_id"}}`
		}
		return 0, rsReplyText(n, "ok")
	}}
	ts := f.serve(t)
	var notes []string
	p := newTestResponsesProvider(t, ts.URL, ResponsesConfig{OnFullHistory: func(r string) { notes = append(notes, r) }})
	msgs := []agent.Message{{Role: agent.RoleUser, Text: "a"}}
	drainGenerate(t, p, msgs)
	msgs = append(msgs, agent.Message{Role: agent.RoleAssistant, Text: "ok"}, agent.Message{Role: agent.RoleUser, Text: "b"})
	if res := drainGenerate(t, p, msgs); res.Text != "ok" {
		t.Fatalf("retry result = %+v", res)
	}
	if len(f.reqs) != 3 || len(inputItems(f.request(2))) != 3 {
		t.Fatalf("want a chained attempt then a full-history retry, got %d requests", len(f.reqs))
	}
	if len(notes) != 1 || notes[0] != FullHistoryStaleCursor {
		t.Fatalf("notes = %v", notes)
	}
}

func TestResponsesNoStoreNeverChains(t *testing.T) {
	f := &rsFake{reply: func(n int, _ map[string]any) (int, string) { return 0, rsReplyText(n, "ok") }}
	ts := f.serve(t)
	called := false
	p := newTestResponsesProvider(t, ts.URL, ResponsesConfig{NoStore: true, OnFullHistory: func(string) { called = true }})
	msgs := []agent.Message{{Role: agent.RoleUser, Text: "a"}}
	drainGenerate(t, p, msgs)
	drainGenerate(t, p, append(msgs, agent.Message{Role: agent.RoleAssistant, Text: "ok"}, agent.Message{Role: agent.RoleUser, Text: "b"}))
	for i := range 2 {
		req := f.request(i)
		if req["store"] != false || req["previous_response_id"] != nil {
			t.Fatalf("request %d = %v", i, req)
		}
	}
	if called {
		t.Fatal("OnFullHistory must stay quiet with NoStore")
	}
}

// rsReasonedCall streams a reasoning item with encrypted content, then one
// function call, as a reasoning model answers with store:false.
func rsReasonedCall(n int, name string) string {
	return rsData(
		fmt.Sprintf(`{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs_%d","encrypted_content":"enc-%d","summary":[]}}`, n, n),
		fmt.Sprintf(`{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","call_id":"call_%d","name":%q,"arguments":""}}`, n, name),
		`{"type":"response.function_call_arguments.delta","output_index":1,"delta":"{}"}`,
		rsCompleted(fmt.Sprintf("resp_%d", n), 10, 2))
}

// Databricks stores no responses (#598). The model keeps its reasoning across
// a tool step only if the provider sends the encrypted reasoning back in
// front of the call it led to.
func TestResponsesNoStoreResendsEncryptedReasoning(t *testing.T) {
	f := &rsFake{reply: func(n int, _ map[string]any) (int, string) {
		if n == 1 {
			return 0, rsReasonedCall(n, "look")
		}
		return 0, rsReplyText(n, "done")
	}}
	ts := f.serve(t)
	p := newTestResponsesProvider(t, ts.URL, ResponsesConfig{NoStore: true})
	src := agent.NewFuncSource()
	agent.AddFunc(src, "look", "looks", func(context.Context, struct{}) (string, error) { return "seen", nil })
	r, err := agent.NewRunner(agent.RunnerConfig{Provider: p, Tools: src})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(context.Background(), []agent.Message{{Role: agent.RoleUser, Text: "go"}}, func(agent.Event) {}); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		inc, _ := f.request(i)["include"].([]any)
		if len(inc) != 1 || inc[0] != "reasoning.encrypted_content" {
			t.Fatalf("request %d include = %v", i+1, f.request(i)["include"])
		}
	}
	items := inputItems(f.request(1))
	var types []string
	for _, it := range items {
		types = append(types, fmt.Sprint(it["type"]))
	}
	if strings.Join(types, " ") != "<nil> reasoning function_call function_call_output" {
		t.Fatalf("second request input types = %v", types)
	}
	if items[1]["encrypted_content"] != "enc-1" || items[1]["id"] != "rs_1" {
		t.Fatalf("reasoning item = %v", items[1])
	}
}

// Generate reads the reasoning from the response's output instead of the
// stream's events.
func TestResponsesNoStoreGenerateResendsEncryptedReasoning(t *testing.T) {
	f := &rsFake{reply: func(n int, _ map[string]any) (int, string) {
		return 0, `{"id":"resp_1","status":"completed","output":[` +
			`{"type":"reasoning","id":"rs_1","encrypted_content":"enc-1","summary":[]},` +
			`{"type":"function_call","call_id":"call_1","name":"look","arguments":"{}"}]}`
	}}
	ts := f.serve(t)
	p := newTestResponsesProvider(t, ts.URL, ResponsesConfig{NoStore: true})
	msgs := []agent.Message{{Role: agent.RoleUser, Text: "go"}}
	out, err := p.Generate(context.Background(), agent.ProviderRequest{Messages: msgs})
	if err != nil {
		t.Fatal(err)
	}
	msgs = append(msgs, agent.Message{Role: agent.RoleAssistant, ToolCalls: out.ToolCalls}, agent.Message{Role: agent.RoleTool, ToolCallID: "call_1", Text: "seen"})
	if _, err := p.Generate(context.Background(), agent.ProviderRequest{Messages: msgs}); err != nil {
		t.Fatal(err)
	}
	items := inputItems(f.request(1))
	if len(items) != 4 || items[1]["type"] != "reasoning" || items[1]["encrypted_content"] != "enc-1" {
		t.Fatalf("second request input = %v", items)
	}
}

// A provider that never saw the call, such as after a restart, sends the
// history without reasoning rather than failing.
func TestResponsesNoStoreUnknownCallSendsNoReasoning(t *testing.T) {
	f := &rsFake{reply: func(n int, _ map[string]any) (int, string) { return 0, rsReplyText(n, "ok") }}
	ts := f.serve(t)
	p := newTestResponsesProvider(t, ts.URL, ResponsesConfig{NoStore: true})
	drainGenerate(t, p, []agent.Message{
		{Role: agent.RoleUser, Text: "go"},
		{Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{{ID: "call_9", Name: "look", Args: agent.ToolCallArgsFromJSON(json.RawMessage(`{}`))}}},
		{Role: agent.RoleTool, ToolCallID: "call_9", Text: "seen"},
	})
	for _, it := range inputItems(f.request(0)) {
		if it["type"] == "reasoning" {
			t.Fatalf("sent reasoning for an unknown call: %v", it)
		}
	}
}

// A store:true provider chains instead, so it asks for no encrypted content.
func TestResponsesStoredAsksForNoEncryptedReasoning(t *testing.T) {
	f := &rsFake{reply: func(n int, _ map[string]any) (int, string) { return 0, rsReplyText(n, "ok") }}
	ts := f.serve(t)
	drainGenerate(t, newTestResponsesProvider(t, ts.URL, ResponsesConfig{}), []agent.Message{{Role: agent.RoleUser, Text: "go"}})
	if inc, ok := f.request(0)["include"]; ok {
		t.Fatalf("include = %v", inc)
	}
}

// Conversations sharing one provider chain from their own responses only.
func TestResponsesConcurrentConversationsKeepTheirCursors(t *testing.T) {
	f := &rsFake{reply: func(n int, req map[string]any) (int, string) {
		items := inputItems(req)
		last := fmt.Sprint(items[len(items)-1]["content"])
		return 0, rsData(rsCompleted("resp_"+last, 1, 1))
	}}
	ts := f.serve(t)
	p := newTestResponsesProvider(t, ts.URL, ResponsesConfig{})
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for c := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			first := fmt.Sprintf("conv%d", c)
			msgs := []agent.Message{{Role: agent.RoleUser, Text: first}}
			if _, err := collect(p, msgs); err != nil {
				errs <- err
				return
			}
			msgs = append(msgs, agent.Message{Role: agent.RoleAssistant}, agent.Message{Role: agent.RoleUser, Text: first + "-b"})
			if _, err := collect(p, msgs); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	for _, req := range f.reqs {
		items := inputItems(req)
		last := fmt.Sprint(items[len(items)-1]["content"])
		if prev, ok := req["previous_response_id"]; ok {
			if want := "resp_" + strings.TrimSuffix(last, "-b"); prev != want {
				t.Fatalf("%s chained from %v, want %s", last, prev, want)
			}
		} else if strings.HasSuffix(last, "-b") {
			t.Fatalf("%s did not chain", last)
		}
	}
}

func collect(p agent.Provider, msgs []agent.Message) (*agent.ProviderResponse, error) {
	s, err := p.Stream(context.Background(), agent.ProviderRequest{Messages: msgs})
	if err != nil {
		return nil, err
	}
	defer s.Close()
	var acc agent.DeltaAccumulator
	for {
		d, err := s.Recv()
		if errors.Is(err, io.EOF) {
			return acc.Result(), nil
		}
		if err != nil {
			return nil, err
		}
		acc.Add(d)
	}
}

func TestResponsesGenerateChainsToo(t *testing.T) {
	var reqs []map[string]any
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		json.NewDecoder(r.Body).Decode(&req)
		reqs = append(reqs, req)
		fmt.Fprintf(w, `{"id":"resp_%d","status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}]}`, len(reqs))
	}))
	defer ts.Close()
	p := newTestResponsesProvider(t, ts.URL, ResponsesConfig{})
	msgs := []agent.Message{{Role: agent.RoleUser, Text: "a"}}
	if _, err := p.Generate(context.Background(), agent.ProviderRequest{Messages: msgs}); err != nil {
		t.Fatal(err)
	}
	msgs = append(msgs, agent.Message{Role: agent.RoleAssistant, Text: "ok"}, agent.Message{Role: agent.RoleUser, Text: "b"})
	if _, err := p.Generate(context.Background(), agent.ProviderRequest{Messages: msgs}); err != nil {
		t.Fatal(err)
	}
	if reqs[1]["previous_response_id"] != "resp_1" {
		t.Fatalf("Generate did not chain: %v", reqs[1])
	}
}

func TestCursorCacheEvictsLeastRecent(t *testing.T) {
	c := newCursorCache(2)
	k := func(s string) [32]byte { return cursorKey([]agent.Message{{Role: agent.RoleUser, Text: s}}) }
	c.put(k("a"), "1")
	c.put(k("b"), "2")
	c.get(k("a"))
	c.put(k("c"), "3")
	if _, ok := c.get(k("b")); ok {
		t.Fatal("b should be evicted as least recently used")
	}
	if id, ok := c.get(k("a")); !ok || id != "1" {
		t.Fatal("a was used last-but-one and should survive")
	}
	if c.len() != 2 {
		t.Fatalf("len = %d", c.len())
	}
}

func TestCursorKeyIgnoresTimestampOnly(t *testing.T) {
	a := []agent.Message{{Role: agent.RoleUser, Text: "x"}}
	b := []agent.Message{{Role: agent.RoleUser, Text: "x"}}
	b[0].Timestamp = b[0].Timestamp.AddDate(1, 0, 0)
	if cursorKey(a) != cursorKey(b) {
		t.Fatal("Timestamp must not change the key")
	}
	if cursorKey(a) == cursorKey([]agent.Message{{Role: agent.RoleUser, Text: "y"}}) {
		t.Fatal("text must change the key")
	}
	// Field boundaries are length-prefixed, so shifting text between fields
	// cannot collide.
	if cursorKey([]agent.Message{{Role: agent.RoleUser, Text: "ab", ToolCallID: ""}}) == cursorKey([]agent.Message{{Role: agent.RoleUser, Text: "a", ToolCallID: "b"}}) {
		t.Fatal("field boundaries collide")
	}
}

// The Responses API nests an error event's details under "error", and a quota
// failure shows that. The code and message must reach the caller.
func TestResponsesErrorEventCarriesTheServerMessage(t *testing.T) {
	ts := rawServer(t, nil, "text/event-stream", rsData(
		`{"type":"error","error":{"type":"insufficient_quota","code":"credit_balance_exhausted","message":"You have no credits remaining.","param":null},"sequence_number":2}`))
	s, err := newTestResponsesProvider(t, ts.URL, ResponsesConfig{}).Stream(context.Background(), agent.ProviderRequest{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, err = s.Recv()
	if err == nil || !strings.Contains(err.Error(), "credit_balance_exhausted") || !strings.Contains(err.Error(), "You have no credits remaining.") {
		t.Fatalf("want the server's code and message, got %v", err)
	}
}

// A Responses provider chains from its response to the last history that it
// answered. Imagine another provider answers a step. That step extends the
// history with a message that the server never saw. So the next Responses
// call misses the cursor. It resends the turn in full instead of chaining past
// the gap.
func TestRoutedStepMakesTheNextResponsesCallResendInFull(t *testing.T) {
	f := &rsFake{reply: func(n int, _ map[string]any) (int, string) {
		if n == 1 {
			return 0, rsReplyCall(n, "dump")
		}
		return 0, rsReplyText(n, "done")
	}}
	ts := f.serve(t)
	var notes []string
	rs := newTestResponsesProvider(t, ts.URL, ResponsesConfig{OnFullHistory: func(r string) { notes = append(notes, r) }})
	other := chakratest.NewStubProvider(chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "b", Name: "dump", Args: core.NewRawJSON(json.RawMessage(`{}`))}}})
	only2 := agent.StepStage{Name: "test.only2", Scope: agent.ScopeRequest, Run: func(_ context.Context, info agent.StepInfo, v agent.StepView) (agent.StepView, error) {
		if info.Step == 2 {
			v.Provider, v.ProviderName = other, "other"
		}
		return v, nil
	}}
	r, _ := agent.NewRunner(agent.RunnerConfig{Provider: rs, Tools: dumpTool(), StepStages: []agent.StepStage{only2}})
	if _, err := r.Run(context.Background(), []agent.Message{{Role: agent.RoleUser, Text: "go"}}, nil); err != nil {
		t.Fatal(err)
	}
	req := f.request(1)
	if _, ok := req["previous_response_id"]; ok {
		t.Fatalf("step 3 chained past a step the server never saw: %v", req)
	}
	if got := len(inputItems(req)); got != 5 {
		t.Errorf("step 3 sent %d input items, want the full 5 (user, call, result, call, result)", got)
	}
	if len(notes) != 1 || notes[0] != FullHistoryNoCursor {
		t.Errorf("notes = %v, want one FullHistoryNoCursor", notes)
	}
}

func dumpTool() agent.ToolSource {
	src := agent.NewFuncSource()
	agent.AddFunc(src, "dump", "dumps a lot", func(context.Context, struct{}) (string, error) { return "x", nil })
	return src
}
