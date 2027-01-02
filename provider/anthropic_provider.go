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

	"github.com/panyam/mcpkit/core"
	ssehttp "github.com/panyam/servicekit/http"

	agent "github.com/panyam/chakra"
)

// defaultAnthropicVersion is the anthropic-version header sent when
// AnthropicConfig.Version is empty. 2023-06-01 is the documented stable
// Messages API version.
const defaultAnthropicVersion = "2023-06-01"

// defaultAnthropicMaxTokens is the max_tokens sent when AnthropicConfig.MaxTokens
// is not positive. The Anthropic Messages API requires max_tokens on every
// request.
const defaultAnthropicMaxTokens = 4096

// anthropicFinalizePrompt follows the model's answer when a structured
// request ends on it.
const anthropicFinalizePrompt = "Give your answer above as the JSON document the response format describes."

// AnthropicConfig configures the Anthropic Messages API endpoint.
type AnthropicConfig struct {
	// BaseURL is the API root. The provider appends "/v1/messages". Defaults
	// to "https://api.anthropic.com" when empty.
	BaseURL string

	// APIKey is sent as the x-api-key header. The real API requires it. It
	// may be empty for a local mock.
	APIKey string

	// Model is the model identifier sent on every request (required). The
	// caller supplies it; the provider hardcodes none.
	//
	// The model decides whether a temperature is usable. chakra keeps no
	// per-model table, so Temperature below says it. For the same reason,
	// agentchat takes --context-window rather than inferring one.
	Model string

	// MaxTokens caps the completion length sent on every request. It
	// defaults to 4096 when not positive. A per-request
	// ProviderRequest.MaxTokens overrides it.
	MaxTokens int

	// Temperature says the model takes a temperature, and sets
	// Capabilities.Temperature. It is false by default, because Claude 4.7 and
	// later answer 400 to any value but the default. Set it for an older
	// model, such as Sonnet 4.6, on the default Version. API version
	// 2026-10-21 refuses a temperature on every model. When false, the
	// provider leaves a request's Temperature out of the body.
	Temperature bool

	// Version is the anthropic-version header. Defaults to
	// "2023-06-01" when empty.
	Version string

	// HTTPClient overrides the provider's client. Nil uses IdleTimeoutClient(nil, 0), which
	// gives up when the server sends nothing for ten minutes. A client set here
	// is used as it is, so wrap it in IdleTimeoutClient to keep that limit. Set
	// this for proxies, custom TLS, or timeouts. An overall client timeout also bounds streaming
	// reads, so prefer per-request ctx deadlines for streams.
	HTTPClient *http.Client
}

// Anthropic implements Provider over the Anthropic Messages API wire
// with no SDK dependency (net/http plus servicekit's WHATWG-conformant SSE
// reader). Safe for concurrent use.
type Anthropic struct {
	cfg  AnthropicConfig
	http *http.Client
}

// NewAnthropic validates cfg and returns a provider. Model is required.
// BaseURL, MaxTokens, and Version fall back to defaults.
func NewAnthropic(cfg AnthropicConfig) (*Anthropic, error) {
	if cfg.Model == "" {
		return nil, fmt.Errorf("agent: AnthropicConfig requires Model")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://api.anthropic.com"
	}
	if cfg.Version == "" {
		cfg.Version = defaultAnthropicVersion
	}
	if cfg.MaxTokens <= 0 {
		cfg.MaxTokens = defaultAnthropicMaxTokens
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = IdleTimeoutClient(nil, 0)
	}
	return &Anthropic{cfg: cfg, http: hc}, nil
}

// Stream implements Provider. Anthropic SSE events map onto the Delta taxonomy:
// content_block_start(tool_use) → DeltaToolCallStart, text_delta → DeltaText,
// input_json_delta → DeltaToolCallArgs, thinking_delta → DeltaReasoning,
// message_delta → DeltaFinish + DeltaUsage. The stream ends with io.EOF after
// message_stop.
func (p *Anthropic) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	if err := anthropicCheck(req); err != nil {
		return nil, err
	}
	body := p.buildBody(req, true)
	resp, err := p.post(ctx, body)
	if err != nil {
		return nil, err
	}
	_, safeToReal := toolNameMaps(req.Tools)
	st := &anthropicStream{nameMap: safeToReal}
	st.sseStream = sseStream{ctx: ctx, body: resp.Body, events: ssehttp.NewSSEEventReader(resp.Body), decode: st.decode}
	return st, nil
}

// Generate implements Provider with a non-streaming request. When
// req.ResponseSchema is set, the request asks for that format with
// output_config.format, and Text holds the reply's JSON (#287). It used to
// force a synthetic tool, and current models answer 400 to a forced
// tool_choice.
func (p *Anthropic) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	if err := anthropicCheck(req); err != nil {
		return nil, err
	}
	body := p.buildBody(req, false)
	resp, err := p.post(ctx, body)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var full struct {
		Content    []anthropicContentBlock `json:"content"`
		StopReason string                  `json:"stop_reason"`
		Usage      *anthropicUsage         `json:"usage"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&full); err != nil {
		return nil, fmt.Errorf("agent: decode message: %w", err)
	}

	out := &agent.ProviderResponse{FinishReason: full.StopReason}
	_, safeToReal := toolNameMaps(req.Tools)
	var text, reason strings.Builder
	for _, block := range full.Content {
		switch block.Type {
		case "text":
			text.WriteString(block.Text)
		case "thinking":
			reason.WriteString(block.Thinking)
		case "tool_use":
			args := block.Input
			if len(args) == 0 {
				args = json.RawMessage("{}")
			}
			out.ToolCalls = append(out.ToolCalls, agent.ToolCall{ID: block.ID, Name: realToolName(safeToReal, block.Name), Args: agent.ToolCallArgsFromJSON(args)})
		}
	}
	out.Text = text.String()
	out.Reasoning = reason.String()
	if full.Usage != nil {
		out.Usage = &agent.Usage{InputTokens: full.Usage.promptTokens(), OutputTokens: full.Usage.OutputTokens, CachedInputTokens: full.Usage.CacheReadTokens}
	}
	return out, nil
}

func (p *Anthropic) post(ctx context.Context, body map[string]any) (*http.Response, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("agent: encode request: %w", err)
	}
	return sendWithRetry(ctx, p.http, func() (*http.Request, error) {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
			strings.TrimSuffix(p.cfg.BaseURL, "/")+"/v1/messages", bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("anthropic-version", p.cfg.Version)
		if p.cfg.APIKey != "" {
			httpReq.Header.Set("x-api-key", p.cfg.APIKey)
		}
		return httpReq, nil
	})
}

// buildBody produces the Messages API request. Kept as one method so the
// wire-shape test pins the exact JSON we emit.
func (p *Anthropic) buildBody(req agent.ProviderRequest, stream bool) map[string]any {
	realToSafe, _ := toolNameMaps(req.Tools)
	msgs := make([]map[string]any, 0, len(req.Messages))
	for _, m := range req.Messages {
		switch m.Role {
		case agent.RoleUser:
			content := anthropicContent(m)
			if text, ok := content.(string); ok {
				content = []map[string]any{{"type": "text", "text": text}}
			}
			msgs = append(msgs, map[string]any{"role": "user", "content": content})
		case agent.RoleAssistant:
			content := make([]map[string]any, 0, len(m.ToolCalls)+1)
			if m.Text != "" {
				content = append(content, map[string]any{"type": "text", "text": m.Text})
			}
			for _, tc := range m.ToolCalls {
				content = append(content, map[string]any{
					"type":  "tool_use",
					"id":    tc.ID,
					"name":  safeToolName(realToSafe, tc.Name),
					"input": rawToInput(tc.Args),
				})
			}
			// A reply with no text and no tool calls is left out, since the
			// API refuses an empty content array (#403).
			if len(content) == 0 {
				continue
			}
			msgs = append(msgs, map[string]any{"role": "assistant", "content": content})
		case agent.RoleTool:
			msgs = append(msgs, map[string]any{
				"role": "user",
				"content": []map[string]any{{
					"type":        "tool_result",
					"tool_use_id": m.ToolCallID,
					"content":     anthropicContent(m),
				}},
			})
		default:
			// RoleSystem messages are mcpkit injected-context messages that
			// live mid-history. Anthropic's system prompt is a top-level
			// string, and the messages array has no inline system role. So
			// each such message maps to a plain user text turn.
			msgs = append(msgs, map[string]any{
				"role":    "user",
				"content": []map[string]any{{"type": "text", "text": m.Text}},
			})
		}
	}

	maxTokens := p.cfg.MaxTokens
	if req.MaxTokens > 0 {
		maxTokens = req.MaxTokens
	}
	body := map[string]any{
		"model":      p.cfg.Model,
		"messages":   msgs,
		"max_tokens": maxTokens,
	}
	if req.Instructions != "" {
		body["system"] = req.Instructions
	}
	if req.Temperature != nil && p.cfg.Temperature {
		body["temperature"] = *req.Temperature
	}

	tools := make([]map[string]any, 0, len(req.Tools)+1)
	for _, td := range req.Tools {
		tools = append(tools, map[string]any{
			"name":         realToSafe[td.Name],
			"description":  td.Description,
			"input_schema": td.InputSchema,
		})
	}

	if len(tools) > 0 {
		body["tools"] = tools
		choice := req.ToolChoice
		if choice.Mode == "function" {
			choice.Name = safeToolName(realToSafe, choice.Name) // match the sanitized tools-list name
		}
		if tc := anthropicToolChoice(choice); tc != nil {
			body["tool_choice"] = tc
		}
	}

	if !stream && req.ResponseSchema.Len() > 0 {
		var schema any
		if req.ResponseSchema.Bind(&schema) == nil {
			body["output_config"] = map[string]any{"format": map[string]any{"type": "json_schema", "schema": anthropicSchema(schema)}}
			// The Runner's structured finalize sends the history ending on
			// the model's free answer. Current models take no prefill and
			// refuse a conversation that ends on the assistant, so ask for
			// that answer in a user turn.
			if n := len(req.Messages); n > 0 && req.Messages[n-1].Role == agent.RoleAssistant {
				body["messages"] = append(msgs, map[string]any{
					"role":    "user",
					"content": []map[string]any{{"type": "text", "text": anthropicFinalizePrompt}},
				})
			}
		}
	}

	if stream {
		body["stream"] = true
	}
	return body
}

// anthropicUnsupported are the JSON Schema keywords structured outputs answer
// 400 to: numeric bounds, string lengths and array size limits.
var anthropicUnsupported = []string{
	"minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf",
	"minLength", "maxLength", "minItems", "maxItems", "uniqueItems",
}

// anthropicSchema returns the part of a schema that structured outputs take.
// It drops anthropicUnsupported and sets additionalProperties to false on
// every object, which the API requires. The reply can still break a dropped
// rule. The Runner's structured finalize checks the reply against the full
// schema and asks again, so the rule still holds for what the turn returns.
// provider/anthropic has the same transform for the SDK provider.
func anthropicSchema(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			if slices.Contains(anthropicUnsupported, k) {
				continue
			}
			switch k {
			case "properties", "$defs", "definitions":
				if m, ok := e.(map[string]any); ok {
					sub := make(map[string]any, len(m))
					for name, s := range m {
						sub[name] = anthropicSchema(s)
					}
					out[k] = sub
					continue
				}
			}
			out[k] = anthropicSchema(e)
		}
		if out["type"] == "object" || out["properties"] != nil {
			out["additionalProperties"] = false
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = anthropicSchema(e)
		}
		return out
	}
	return v
}

// rawToInput decodes a tool call's JSON arguments into the object Anthropic's
// tool_use.input expects. An empty or unparseable value becomes an empty
// object.
func rawToInput(args core.RawJSON) any {
	if args.Len() == 0 {
		return map[string]any{}
	}
	var v any
	if args.Bind(&v) != nil || v == nil {
		return map[string]any{}
	}
	return v
}

// anthropicToolChoice renders the Anthropic tool_choice value, or nil when the
// choice is the provider default (auto is implicit, so we omit it).
func anthropicToolChoice(tc agent.ToolChoice) any {
	switch tc.Mode {
	case "auto":
		return map[string]any{"type": "auto"}
	case "required":
		return map[string]any{"type": "any"}
	case "none":
		return map[string]any{"type": "none"}
	case "function":
		return map[string]any{"type": "tool", "name": tc.Name}
	default: // "" — provider default
		return nil
	}
}

type anthropicUsage struct {
	InputTokens         int `json:"input_tokens"`
	CacheCreationTokens int `json:"cache_creation_input_tokens"`
	CacheReadTokens     int `json:"cache_read_input_tokens"`
	OutputTokens        int `json:"output_tokens"`
}

// promptTokens is the whole prompt. Anthropic reports cache reads and writes
// apart from input_tokens, so they are added back to match Usage.InputTokens.
func (u *anthropicUsage) promptTokens() int {
	return u.InputTokens + u.CacheCreationTokens + u.CacheReadTokens
}

type anthropicContentBlock struct {
	Type     string          `json:"type"`
	Text     string          `json:"text"`
	Thinking string          `json:"thinking"`
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Input    json.RawMessage `json:"input"`
}

// anthropicSSE is one decoded SSE data payload. Anthropic events are dispatched
// on the JSON "type" field. That field duplicates the SSE "event:" name, so
// the stream adapter never needs the event line.
type anthropicSSE struct {
	Type    string `json:"type"`
	Index   int    `json:"index"`
	Message *struct {
		Usage *anthropicUsage `json:"usage"`
	} `json:"message"`
	ContentBlock *struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"content_block"`
	Delta *struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		PartialJSON string `json:"partial_json"`
		Thinking    string `json:"thinking"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	Usage *anthropicUsage `json:"usage"`
	Error *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

// anthropicStream adapts the SSE body to the Stream interface via servicekit's
// WHATWG-conformant SSEEventReader. One SSE event can expand to several
// Deltas, because message_delta holds both finish and usage. So Recv keeps a
// small queue. inputTokens is captured at message_start, and it is folded into
// the usage delta emitted at message_delta.
type anthropicStream struct {
	sseStream
	inputTokens  int
	cachedTokens int
	nameMap      map[string]string // safe→real tool name, to reverse sanitized names on tool_use blocks
}

// decode unmarshals one Anthropic SSE event and expands it into Deltas.
func (s *anthropicStream) decode(payload string) ([]agent.Delta, bool, error) {
	var msg anthropicSSE
	if err := json.Unmarshal([]byte(payload), &msg); err != nil {
		return nil, false, fmt.Errorf("agent: bad SSE event: %w", err)
	}
	return s.eventDeltas(msg)
}

// eventDeltas maps one typed Anthropic event to Deltas. It tracks input tokens
// across the message, so the final usage delta has both counts. "message_stop"
// ends the stream. An "error" event comes back as a decode error.
func (s *anthropicStream) eventDeltas(msg anthropicSSE) ([]agent.Delta, bool, error) {
	switch msg.Type {
	case "message_start":
		if msg.Message != nil && msg.Message.Usage != nil {
			s.inputTokens = msg.Message.Usage.promptTokens()
			s.cachedTokens = msg.Message.Usage.CacheReadTokens
		}
	case "content_block_start":
		if msg.ContentBlock != nil && msg.ContentBlock.Type == "tool_use" {
			return []agent.Delta{{
				Kind:       agent.DeltaToolCallStart,
				Index:      msg.Index,
				ToolCallID: msg.ContentBlock.ID,
				ToolName:   realToolName(s.nameMap, msg.ContentBlock.Name),
			}}, false, nil
		}
	case "content_block_delta":
		if msg.Delta == nil {
			return nil, false, nil
		}
		switch msg.Delta.Type {
		case "text_delta":
			if msg.Delta.Text != "" {
				return []agent.Delta{{Kind: agent.DeltaText, Text: msg.Delta.Text}}, false, nil
			}
		case "input_json_delta":
			if msg.Delta.PartialJSON != "" {
				return []agent.Delta{{Kind: agent.DeltaToolCallArgs, Index: msg.Index, Text: msg.Delta.PartialJSON}}, false, nil
			}
		case "thinking_delta":
			if msg.Delta.Thinking != "" {
				return []agent.Delta{{Kind: agent.DeltaReasoning, Text: msg.Delta.Thinking}}, false, nil
			}
		}
	case "message_delta":
		var out []agent.Delta
		if msg.Delta != nil && msg.Delta.StopReason != "" {
			out = append(out, agent.Delta{Kind: agent.DeltaFinish, FinishReason: msg.Delta.StopReason})
		}
		if msg.Usage != nil {
			out = append(out, agent.Delta{Kind: agent.DeltaUsage, Usage: &agent.Usage{
				InputTokens:       s.inputTokens,
				OutputTokens:      msg.Usage.OutputTokens,
				CachedInputTokens: s.cachedTokens,
			}})
		}
		return out, false, nil
	case "message_stop":
		return nil, true, nil
	case "error":
		if msg.Error != nil {
			return nil, false, fmt.Errorf("agent: anthropic stream error (%s): %s", msg.Error.Type, msg.Error.Message)
		}
		return nil, false, errors.New("agent: anthropic stream error")
	}
	// content_block_stop and ping carry no deltas.
	return nil, false, nil
}

// ProviderCapabilities reports images in tool results, and a temperature
// when AnthropicConfig.Temperature says the model takes one. The Messages API
// takes no seed, no grammar and no sampling penalty, and a request with any of
// them is refused.
func (p *Anthropic) ProviderCapabilities() agent.Capabilities {
	return agent.Capabilities{Temperature: p.cfg.Temperature, Media: []string{agent.PartImage}}
}

// anthropicContent is a tool result's or a user message's content. Without images it is the
// text, as before. With them it is a block list: the text, then an image
// block per image (#489). The Messages API takes png, jpeg, gif and webp, so
// other images and all audio go as PartNote lines.
func anthropicContent(m agent.Message) any {
	var images []agent.Part
	var dropped []agent.Part
	text := m.Text
	for _, p := range m.Parts {
		switch {
		case p.Type == agent.PartImage && anthropicImageType(p.MimeType):
			images = append(images, p)
		case p.Type == agent.PartImage:
			text = agent.WithPartNotes(text, []agent.Part{p}, "the Messages API takes png, jpeg, gif and webp images")
		default:
			dropped = append(dropped, p)
		}
	}
	text = notedText(text, dropped)
	if len(images) == 0 {
		return text
	}
	var blocks []map[string]any
	if text != "" {
		blocks = append(blocks, map[string]any{"type": "text", "text": text})
	}
	for _, p := range images {
		blocks = append(blocks, map[string]any{"type": "image",
			"source": map[string]any{"type": "base64", "media_type": p.MimeType, "data": p.Data}})
	}
	return blocks
}

// anthropicImageType reports whether the Messages API takes images of this
// MIME type: png, jpeg, gif or webp.
func anthropicImageType(mime string) bool {
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}

// anthropicCheck refuses each ProviderRequest field that has no Messages API
// counterpart, so those fields fail loudly instead of being dropped.
func anthropicCheck(req agent.ProviderRequest) error {
	if req.Seed != nil {
		return fmt.Errorf("%w: Seed (the Anthropic Messages API has no seed)", agent.ErrUnsupportedParam)
	}
	if req.Guided != nil {
		return fmt.Errorf("%w: Guided (the Anthropic Messages API has no decoding constraint)", agent.ErrUnsupportedParam)
	}
	if req.Effort != "" {
		return fmt.Errorf("%w: Effort (provider.Anthropic sends no thinking settings; provider/anthropic sends effort)", agent.ErrUnsupportedParam)
	}
	return agent.RefusePenalties(req.Penalties, nil, "the Anthropic Messages API has no sampling penalties")
}
