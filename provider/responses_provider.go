package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	ssehttp "github.com/panyam/servicekit/http"

	agent "github.com/panyam/chakra"
)

// ResponsesConfig configures a provider for OpenAI's Responses API
// (POST {BaseURL}/responses).
type ResponsesConfig struct {
	// BaseURL is the API root including the version prefix, e.g.
	// "https://api.openai.com/v1". The provider appends "/responses".
	BaseURL string

	// APIKey, when non-empty, is sent as a Bearer token.
	APIKey string

	// Model is the model identifier sent on every request.
	Model string

	// HTTPClient overrides the provider's client. Nil uses IdleTimeoutClient(nil, 0), which
	// gives up when the server sends nothing for ten minutes. A client set here
	// is used as it is, so wrap it in IdleTimeoutClient to keep that limit. As with OpenAIConfig, an
	// overall client timeout also bounds streaming reads.
	HTTPClient *http.Client

	// ReasoningEffort, when set, is sent as reasoning.effort ("minimal",
	// "low", "medium", "high"). Setting it or ReasoningSummary sends the
	// reasoning object. Only reasoning models accept that object, and a
	// non-reasoning model rejects the request with a 400.
	ReasoningEffort string

	// ReasoningSummary, when set, is sent as reasoning.summary ("auto",
	// "concise", "detailed"). The summary text streams as DeltaReasoning.
	// Empty with ReasoningEffort set defaults to "auto", since a reasoning
	// model with no summary shows the surface nothing while it thinks.
	ReasoningSummary string

	// Temperature says the model takes a temperature, and sets
	// Capabilities.Temperature. It is false by default. This provider mostly
	// serves reasoning models, and those refuse a temperature on the Responses
	// API. Set it for a model that accepts one, such as gpt-4.1. Without it the
	// provider leaves a request's Temperature out of the body.
	Temperature bool

	// NoStore sends store:false and never chains requests. Every request then
	// sends the full history. Set it for a server that refuses to store
	// responses, such as an organization with zero data retention or
	// Databricks' AI Gateway (#598). Unless Temperature is set, the provider
	// asks for each reasoning item's encrypted content and sends the items
	// back in front of the tool calls they led to. So a reasoning model
	// keeps its reasoning across tool steps. A model that takes a temperature
	// is taken to be a non-reasoning one, which refuses that request.
	NoStore bool

	// CursorCacheSize bounds how many response ids the provider remembers,
	// one per distinct conversation prefix it has answered. Zero means 256.
	// An evicted conversation falls back to full history once and then
	// chains again.
	CursorCacheSize int

	// OnFullHistory, when set, is called when a continuing request has to send
	// the full history instead of chaining from a stored response. A request
	// continues a conversation when its history holds an assistant message.
	// reason says why. It is not called for the first request of a
	// conversation, nor when NoStore is set. It runs on the calling goroutine
	// before the request is sent and must not block.
	OnFullHistory func(reason string)
}

// Reasons passed to ResponsesConfig.OnFullHistory.
const (
	// FullHistoryNoCursor means no remembered response matches the history
	// before its last assistant message. The history may have been compacted,
	// edited, forked or resumed, the provider may have switched, or the entry
	// may have been evicted.
	FullHistoryNoCursor = "no stored response matches this history"

	// FullHistoryStaleCursor means the server no longer had the remembered
	// response (expired or deleted), so the request was sent again with full
	// history.
	FullHistoryStaleCursor = "the stored response is gone from the server"
)

// Responses implements Provider over OpenAI's Responses API with no
// SDK dependency. Safe for concurrent use.
//
// Reasoning continuity across tool steps comes from server-side storage. Each
// response is stored (store:true), and the provider remembers its id keyed by
// a hash of the conversation it answered. Imagine a later request extends that
// conversation with only tool results or user messages. The provider sends it
// as previous_response_id plus the new messages, so the server replays the
// model's reasoning items. Nothing opaque crosses the Provider seam. So
// Message is still wire-clean (A2), and the loop is unaware of the cursor (A9).
//
// Any other history goes out in full, without the earlier reasoning, and
// OnFullHistory says so. That covers history that was compacted, edited,
// forked, resumed from a RunStore, or first seen by this provider instance.
//
// With NoStore the server keeps nothing, so the provider keeps the encrypted
// reasoning items itself, keyed by the id of the first tool call after them.
// That copies how the Gemini providers keep thought signatures, and it keeps
// Message wire-clean too.
type Responses struct {
	cfg       ResponsesConfig
	http      *http.Client
	cursors   *cursorCache
	reasoning *reasoningItems
}

// NewResponses validates cfg and returns a provider. BaseURL and
// Model are required.
func NewResponses(cfg ResponsesConfig) (*Responses, error) {
	if cfg.BaseURL == "" || cfg.Model == "" {
		return nil, fmt.Errorf("agent: ResponsesConfig requires BaseURL and Model")
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = IdleTimeoutClient(nil, 0)
	}
	size := cfg.CursorCacheSize
	if size <= 0 {
		size = 256
	}
	return &Responses{cfg: cfg, http: hc, cursors: newCursorCache(size), reasoning: &reasoningItems{}}, nil
}

// ProviderCapabilities reports images in tool results, and a temperature
// only when ResponsesConfig.Temperature says the model takes one. The Responses API has no seed, no grammar or
// regex constraint and no sampling penalty, so those are never reported. It
// reports the reasoning.effort levels the wire defines, ResponsesEfforts.
// Which of them a model accepts depends on the model, and the vendor's error
// is the diagnostic.
func (p *Responses) ProviderCapabilities() agent.Capabilities {
	return agent.Capabilities{Temperature: p.cfg.Temperature, Effort: slices.Clone(ResponsesEfforts), Media: []string{agent.PartImage}}
}

// responsesContent is a function_call_output's output, or a user message's
// content. Without images it is the text, as before. With them it is a list: input_text, then an
// input_image per image (#489). Audio goes as PartNote lines, since the
// list takes no audio.
func responsesContent(m agent.Message) any {
	sent, dropped := agent.SplitParts(m.Parts, []string{agent.PartImage})
	text := notedText(m.Text, dropped)
	if len(sent) == 0 {
		return text
	}
	var out []map[string]any
	if text != "" {
		out = append(out, map[string]any{"type": "input_text", "text": text})
	}
	for _, p := range sent {
		out = append(out, map[string]any{"type": "input_image", "image_url": dataURL(p)})
	}
	return out
}

// ResponsesEfforts lists the reasoning.effort levels Responses sends
// for ProviderRequest.Effort. OpenAIConfig.Efforts takes the same list for
// OpenAI's chat completions.
var ResponsesEfforts = []string{agent.EffortNone, "minimal", agent.EffortLow, agent.EffortMedium, agent.EffortHigh}

func (p *Responses) check(req agent.ProviderRequest) error {
	if req.Seed != nil {
		return fmt.Errorf("%w: Seed (the Responses API has no seed)", agent.ErrUnsupportedParam)
	}
	if req.Guided != nil {
		return fmt.Errorf("%w: Guided (the Responses API has no guided decoding)", agent.ErrUnsupportedParam)
	}
	if err := agent.RefuseEffort(req.Effort, ResponsesEfforts, "the Responses API"); err != nil {
		return err
	}
	return agent.RefusePenalties(req.Penalties, nil, "the Responses API has no sampling penalties")
}

// Stream implements Provider. Text, reasoning summaries and function calls
// stream as their Delta kinds. The stream ends with io.EOF after
// response.completed. A response cut short by max_output_tokens finishes
// with FinishReason "length", and a failed response surfaces as a Recv error.
func (p *Responses) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	if err := p.check(req); err != nil {
		return nil, err
	}
	resp, plan, err := p.send(ctx, req, true)
	if err != nil {
		return nil, err
	}
	_, safeToReal := toolNameMaps(req.Tools)
	st := &responsesStream{p: p, plan: plan, nameMap: safeToReal}
	st.sseStream = sseStream{ctx: ctx, body: resp.Body, events: ssehttp.NewSSEEventReader(resp.Body), decode: st.decode}
	return st, nil
}

// Generate implements Provider with a non-streaming request. When
// req.ResponseSchema is set, the request sets text.format json_schema, and
// ProviderResponse.Text holds the structured document.
func (p *Responses) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	if err := p.check(req); err != nil {
		return nil, err
	}
	resp, plan, err := p.send(ctx, req, false)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var full rsResponse
	if err := json.NewDecoder(resp.Body).Decode(&full); err != nil {
		return nil, fmt.Errorf("agent: decode response: %w", err)
	}
	if full.Error != nil {
		return nil, fmt.Errorf("agent: response failed: %s", full.Error.Message)
	}
	_, safeToReal := toolNameMaps(req.Tools)
	out := full.toProviderResponse(safeToReal)
	p.keepReasoning(full.reasoningItems(), out.ToolCalls)
	p.remember(plan, full.ID, out)
	return out, nil
}

// requestPlan records the history one request sent. When the reply arrives,
// the provider remembers it under that history plus the reply.
type requestPlan struct {
	history []agent.Message
}

// send builds and posts the request, chaining from a remembered response when
// the history allows it. A server that no longer has that response gets the
// request again with full history.
func (p *Responses) send(ctx context.Context, req agent.ProviderRequest, stream bool) (*http.Response, requestPlan, error) {
	plan := requestPlan{history: req.Messages}
	input, prev := req.Messages, ""
	if !p.cfg.NoStore {
		if k := lastAssistant(req.Messages) + 1; k > 0 {
			if id, ok := p.cursors.get(cursorKey(req.Messages[:k])); ok {
				input, prev = req.Messages[k:], id
			} else {
				p.notify(FullHistoryNoCursor)
			}
		}
	}
	resp, err := p.post(ctx, p.buildBody(req, input, prev, stream))
	if err != nil && prev != "" && isStaleCursor(err) {
		p.cursors.drop(cursorKey(req.Messages[:lastAssistant(req.Messages)+1]))
		p.notify(FullHistoryStaleCursor)
		resp, err = p.post(ctx, p.buildBody(req, req.Messages, "", stream))
	}
	return resp, plan, err
}

func (p *Responses) notify(reason string) {
	if p.cfg.OnFullHistory != nil {
		p.cfg.OnFullHistory(reason)
	}
}

// remember stores id under the request's history plus an assistant message
// for out. The Runner will append that same assistant message.
func (p *Responses) remember(plan requestPlan, id string, out *agent.ProviderResponse) {
	if p.cfg.NoStore || id == "" {
		return
	}
	next := append(plan.history[:len(plan.history):len(plan.history)], agent.Message{Role: agent.RoleAssistant, Text: out.Text, ToolCalls: out.ToolCalls})
	p.cursors.put(cursorKey(next), id)
}

// encryptedReasoning says requests ask for encrypted reasoning and send it
// back. See ResponsesConfig.NoStore.
func (p *Responses) encryptedReasoning() bool { return p.cfg.NoStore && !p.cfg.Temperature }

// keepReasoning keeps one response's reasoning items under its first tool
// call, which is where buildBody sends them back. A reply without tool calls
// ends the turn, and the API drops a finished turn's reasoning anyway.
func (p *Responses) keepReasoning(items []json.RawMessage, calls []agent.ToolCall) {
	if !p.encryptedReasoning() || len(items) == 0 || len(calls) == 0 {
		return
	}
	p.reasoning.put(calls[0].ID, items)
}

func lastAssistant(msgs []agent.Message) int {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == agent.RoleAssistant {
			return i
		}
	}
	return -1
}

// isStaleCursor reports a refusal of previous_response_id. OpenAI answers a
// missing or expired response with a 400 or 404 whose body names the
// parameter or the previous_response_not_found code.
func isStaleCursor(err error) bool {
	var pe *ProviderError
	if !errors.As(err, &pe) || (pe.StatusCode != http.StatusNotFound && pe.StatusCode != http.StatusBadRequest) {
		return false
	}
	return strings.Contains(pe.Body, "previous_response")
}

func (p *Responses) post(ctx context.Context, body map[string]any) (*http.Response, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("agent: encode request: %w", err)
	}
	return sendWithRetry(ctx, p.http, func() (*http.Request, error) {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
			strings.TrimSuffix(p.cfg.BaseURL, "/")+"/responses", bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		if p.cfg.APIKey != "" {
			httpReq.Header.Set("Authorization", "Bearer "+p.cfg.APIKey)
		}
		return httpReq, nil
	})
}

// buildBody produces the Responses request for input, chained from prev when
// non-empty. Instructions and tools are sent on every request, since the
// server does not copy them over from the previous response.
func (p *Responses) buildBody(req agent.ProviderRequest, input []agent.Message, prev string, stream bool) map[string]any {
	realToSafe, _ := toolNameMaps(req.Tools)
	items := make([]map[string]any, 0, len(input))
	for _, m := range input {
		switch m.Role {
		case agent.RoleTool:
			items = append(items, map[string]any{"type": "function_call_output", "call_id": m.ToolCallID, "output": responsesContent(m)})
		case agent.RoleAssistant:
			if len(m.ToolCalls) > 0 && p.encryptedReasoning() {
				for _, raw := range p.reasoning.get(m.ToolCalls[0].ID) {
					var item map[string]any
					if json.Unmarshal(raw, &item) == nil {
						items = append(items, item)
					}
				}
			}
			if m.Text != "" || len(m.ToolCalls) == 0 {
				items = append(items, map[string]any{"role": "assistant", "content": m.Text})
			}
			for _, tc := range m.ToolCalls {
				items = append(items, map[string]any{
					"type":      "function_call",
					"call_id":   tc.ID,
					"name":      safeToolName(realToSafe, tc.Name),
					"arguments": string(tc.Args.Raw()),
				})
			}
		case agent.RoleUser:
			items = append(items, map[string]any{"role": "user", "content": responsesContent(m)})
		default:
			items = append(items, map[string]any{"role": string(m.Role), "content": m.Text})
		}
	}

	body := map[string]any{
		"model": p.cfg.Model,
		"input": items,
		"store": !p.cfg.NoStore,
	}
	if prev != "" {
		body["previous_response_id"] = prev
	}
	if p.encryptedReasoning() {
		body["include"] = []string{"reasoning.encrypted_content"}
	}
	if req.Instructions != "" {
		body["instructions"] = req.Instructions
	}
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, len(req.Tools))
		for i, td := range req.Tools {
			tools[i] = map[string]any{
				"type":        "function",
				"name":        realToSafe[td.Name],
				"description": td.Description,
				"parameters":  td.InputSchema,
			}
		}
		body["tools"] = tools
		if tc := responsesToolChoice(req.ToolChoice, realToSafe); tc != nil {
			body["tool_choice"] = tc
		}
	}
	if req.Temperature != nil && p.cfg.Temperature {
		body["temperature"] = *req.Temperature
	}
	if req.MaxTokens > 0 {
		body["max_output_tokens"] = req.MaxTokens
	}
	effort := p.cfg.ReasoningEffort
	if req.Effort != "" {
		effort = req.Effort
	}
	if effort != "" || p.cfg.ReasoningSummary != "" {
		r := map[string]any{}
		if effort != "" {
			r["effort"] = effort
		}
		summary := p.cfg.ReasoningSummary
		if summary == "" {
			summary = "auto"
		}
		r["summary"] = summary
		body["reasoning"] = r
	}
	if stream {
		body["stream"] = true
	} else if req.ResponseSchema.Len() > 0 {
		var schema any
		if req.ResponseSchema.Bind(&schema) == nil {
			body["text"] = map[string]any{"format": map[string]any{
				"type":   "json_schema",
				"name":   "response",
				"schema": schema,
			}}
		}
	}
	return body
}

// responsesToolChoice is ToolChoice in the Responses form, which names a
// forced function at the top level rather than under "function".
func responsesToolChoice(tc agent.ToolChoice, realToSafe map[string]string) any {
	switch tc.Mode {
	case "auto", "required", "none":
		return tc.Mode
	case "function":
		return map[string]any{"type": "function", "name": safeToolName(realToSafe, tc.Name)}
	}
	return nil
}

// rsResponse is the response object. Generate returns it, and the
// response.completed, response.incomplete and response.failed events hold it.
type rsResponse struct {
	ID                string         `json:"id"`
	Status            string         `json:"status"`
	Output            []rsOutputItem `json:"output"`
	Usage             *rsUsage       `json:"usage"`
	IncompleteDetails *struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type rsOutputItem struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	Content   []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	Summary []struct {
		Text string `json:"text"`
	} `json:"summary"`

	// raw is a reasoning item as the server sent it, to send back with
	// NoStore. Other items leave it nil.
	raw json.RawMessage
}

func (it *rsOutputItem) UnmarshalJSON(b []byte) error {
	type plain rsOutputItem
	if err := json.Unmarshal(b, (*plain)(it)); err != nil {
		return err
	}
	if it.Type == "reasoning" {
		it.raw = append(json.RawMessage(nil), b...)
	}
	return nil
}

func (r *rsResponse) reasoningItems() []json.RawMessage {
	var out []json.RawMessage
	for _, it := range r.Output {
		if it.raw != nil {
			out = append(out, it.raw)
		}
	}
	return out
}

type rsUsage struct {
	InputTokens        int `json:"input_tokens"`
	OutputTokens       int `json:"output_tokens"`
	InputTokensDetails *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	OutputTokensDetails *struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

func (u *rsUsage) toUsage() *agent.Usage {
	out := &agent.Usage{InputTokens: u.InputTokens, OutputTokens: u.OutputTokens}
	if u.InputTokensDetails != nil {
		out.CachedInputTokens = u.InputTokensDetails.CachedTokens
	}
	if u.OutputTokensDetails != nil {
		out.ReasoningTokens = u.OutputTokensDetails.ReasoningTokens
	}
	return out
}

// finishReason maps the response status onto the chat-completions
// vocabulary. The rest of the SDK already compares against that vocabulary.
// The result is "tool_calls", "stop", or the incomplete reason, with
// max_output_tokens spelled "length".
func (r *rsResponse) finishReason(hasCalls bool) string {
	if r.Status == "incomplete" && r.IncompleteDetails != nil {
		if r.IncompleteDetails.Reason == "max_output_tokens" {
			return "length"
		}
		return r.IncompleteDetails.Reason
	}
	if hasCalls {
		return "tool_calls"
	}
	return "stop"
}

func (r *rsResponse) toProviderResponse(safeToReal map[string]string) *agent.ProviderResponse {
	out := &agent.ProviderResponse{}
	var text, reason strings.Builder
	for _, it := range r.Output {
		switch it.Type {
		case "message":
			for _, c := range it.Content {
				if c.Type == "output_text" {
					text.WriteString(c.Text)
				}
			}
		case "reasoning":
			for _, s := range it.Summary {
				reason.WriteString(s.Text)
			}
		case "function_call":
			args := it.Arguments
			if args == "" {
				args = "{}"
			}
			out.ToolCalls = append(out.ToolCalls, agent.ToolCall{ID: it.CallID, Name: realToolName(safeToReal, it.Name), Args: agent.ToolCallArgsFromJSON(json.RawMessage(args))})
		}
	}
	out.Text, out.Reasoning = text.String(), reason.String()
	out.FinishReason = r.finishReason(len(out.ToolCalls) > 0)
	if r.Usage != nil {
		out.Usage = r.Usage.toUsage()
	}
	return out
}

// rsEvent is one streaming event. Only the fields the provider reads are
// declared.
type rsEvent struct {
	Type        string        `json:"type"`
	OutputIndex int           `json:"output_index"`
	Delta       string        `json:"delta"`
	Item        *rsOutputItem `json:"item"`
	Response    *rsResponse   `json:"response"`
	Code        string        `json:"code"`
	Message     string        `json:"message"`
	// Error holds an error event's details. OpenAI nests them here; Code and
	// Message above are the flat form, read when Error is absent.
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// responsesStream adapts the Responses event stream to the Stream interface.
// Tool calls are numbered densely in the order they start, so Delta.Index
// does not depend on how many message or reasoning items came first.
type responsesStream struct {
	sseStream
	p       *Responses
	plan    requestPlan
	nameMap map[string]string
	calls   map[int]int // output_index → Delta.Index
	acc     agent.DeltaAccumulator
	// reasoning holds the reasoning items finished so far, for NoStore.
	reasoning []json.RawMessage
}

func (s *responsesStream) decode(payload string) ([]agent.Delta, bool, error) {
	var ev rsEvent
	if err := json.Unmarshal([]byte(payload), &ev); err != nil {
		return nil, false, fmt.Errorf("agent: bad SSE event: %w", err)
	}
	var out []agent.Delta
	switch ev.Type {
	case "response.output_text.delta":
		out = append(out, agent.Delta{Kind: agent.DeltaText, Text: ev.Delta})
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		out = append(out, agent.Delta{Kind: agent.DeltaReasoning, Text: ev.Delta})
	case "response.output_item.done":
		if ev.Item != nil && ev.Item.raw != nil {
			s.reasoning = append(s.reasoning, ev.Item.raw)
		}
	case "response.output_item.added":
		if ev.Item != nil && ev.Item.Type == "function_call" {
			if s.calls == nil {
				s.calls = map[int]int{}
			}
			idx := len(s.calls)
			s.calls[ev.OutputIndex] = idx
			out = append(out, agent.Delta{Kind: agent.DeltaToolCallStart, Index: idx, ToolCallID: ev.Item.CallID, ToolName: realToolName(s.nameMap, ev.Item.Name), Text: ev.Item.Arguments})
		}
	case "response.function_call_arguments.delta":
		if idx, ok := s.calls[ev.OutputIndex]; ok && ev.Delta != "" {
			out = append(out, agent.Delta{Kind: agent.DeltaToolCallArgs, Index: idx, Text: ev.Delta})
		}
	case "response.completed", "response.incomplete":
		if ev.Response == nil {
			return nil, true, nil
		}
		if ev.Response.Usage != nil {
			out = append(out, agent.Delta{Kind: agent.DeltaUsage, Usage: ev.Response.Usage.toUsage()})
		}
		out = append(out, agent.Delta{Kind: agent.DeltaFinish, FinishReason: ev.Response.finishReason(len(s.calls) > 0)})
		for _, d := range out {
			s.acc.Add(d)
		}
		res := s.acc.Result()
		s.p.keepReasoning(s.reasoning, res.ToolCalls)
		s.p.remember(s.plan, ev.Response.ID, res)
		return out, true, nil
	case "response.failed":
		msg := "response failed"
		if ev.Response != nil && ev.Response.Error != nil {
			msg = ev.Response.Error.Message
		}
		return nil, true, fmt.Errorf("agent: %s", msg)
	case "error":
		code, msg := ev.Code, ev.Message
		if ev.Error != nil {
			code, msg = ev.Error.Code, ev.Error.Message
		}
		return nil, true, fmt.Errorf("agent: stream error %s: %s", code, msg)
	}
	for _, d := range out {
		s.acc.Add(d)
	}
	return out, false, nil
}
