// Package anthropic is an agent.Provider over Anthropic's official Go SDK
// (#274). It lives in its own module so that the SDK is a dependency only of
// the code that imports it (CONSTRAINTS A10).
//
// The root module's provider.Anthropic talks to the Messages API with no
// SDK, and so sends no prompt caching (A9). This provider asks the API to
// cache every request. An agent resends the whole conversation on every
// step, and a cached prefix is billed at a tenth of the input price.
//
// The caller builds the SDK client, so auth, retries, timeouts, the base URL
// and the platform (Claude API, Vertex, Bedrock) are the SDK's concern. The
// provider only maps chakra's requests and replies onto the SDK's types.
package anthropic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"

	sdk "github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/anthropics/anthropic-sdk-go/v2/packages/ssestream"
	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/provider"
	"github.com/panyam/mcpkit/core"
)

// defaultMaxTokens is sent when neither Config.MaxTokens nor the request's
// MaxTokens is set. The API requires a cap.
const defaultMaxTokens = 16000

// finalizePrompt follows the model's answer when a structured request ends
// on it.
const finalizePrompt = "Give your answer above as the JSON document the response format describes."

// Config configures a Provider. Only Model is required.
type Config struct {
	// Model is the model id sent on every request, such as
	// "claude-sonnet-5-5".
	Model string

	// MaxTokens caps each reply when ProviderRequest.MaxTokens is zero. Zero
	// means 16000. A reply that hits the cap ends with FinishReason
	// "max_tokens" and no error, and the Runner treats it as the answer. So a
	// long file write wants a high cap.
	MaxTokens int

	// Effort is sent as output_config.effort when set: "low", "medium",
	// "high", "xhigh" or "max". Empty leaves the model's default, which is
	// "medium" on Claude Opus 5.5 and "high" on Claude Sonnet 5.5.
	Effort string

	// Thinking is sent as the thinking type when set. "adaptive" lets the
	// model decide when and how much to think. "between_tools" is Claude
	// Sonnet 5.5's lowest setting, with short notes between tool calls and
	// no extended thinking. Empty leaves the model's default, which is
	// adaptive on Claude Opus 5.5 and Claude Sonnet 5.5.
	Thinking string

	// ThinkingDisplay is sent as thinking.display: "summarized" returns the
	// reasoning's text, and "omitted" returns empty blocks that carry only
	// their signature. Empty leaves the model's default, which is omitted
	// on current models. It needs adaptive thinking, so it can't go with
	// "between_tools".
	ThinkingDisplay string

	// NoThinkingReplay turns off sending thinking blocks back (#287). By
	// default the provider keeps each reply's signed thinking blocks and
	// sends them back with that assistant message on later steps, so the
	// model can read why it made its earlier calls. Each block is bound to
	// the system prompt, the tools and every message before it. So the
	// provider sends one back only while all of those are byte for byte as
	// they were. After a compaction rewrites the head of a turn, the
	// rewritten part and everything after it goes without thinking.
	NoThinkingReplay bool
}

// Provider implements agent.Provider over an SDK client. It is safe for
// concurrent use, as the SDK client is.
type Provider struct {
	client *sdk.Client
	cfg    Config
	// thinking holds the replies whose thinking may be sent back. It is
	// shared by every conversation the provider serves. A key covers the
	// whole conversation before the reply, so one conversation never gets
	// another's blocks.
	thinking        *thinkingStore
	resent, dropped atomic.Int64
}

// New returns a Provider that sends through client. A nil client or an empty
// Model is an error.
func New(client *sdk.Client, cfg Config) (*Provider, error) {
	if client == nil {
		return nil, errors.New("anthropic: New needs an SDK client")
	}
	if cfg.Model == "" {
		return nil, errors.New("anthropic: Config requires Model")
	}
	if cfg.MaxTokens <= 0 {
		cfg.MaxTokens = defaultMaxTokens
	}
	switch cfg.Thinking {
	case "", "adaptive", "between_tools":
	default:
		return nil, fmt.Errorf("anthropic: Thinking %q is not one of adaptive, between_tools", cfg.Thinking)
	}
	if cfg.ThinkingDisplay != "" && cfg.Thinking == "between_tools" {
		return nil, errors.New("anthropic: ThinkingDisplay needs adaptive thinking, not between_tools")
	}
	return &Provider{client: client, cfg: cfg, thinking: newThinkingStore(thinkingStoreCap)}, nil
}

// ProviderCapabilities reports the effort levels, Efforts, and images in
// user messages and tool results. The Messages API takes no seed, no grammar and no sampling penalty,
// and since API version 2026-10-21 it answers 400 to a temperature on every
// model.
func (p *Provider) ProviderCapabilities() agent.Capabilities {
	return agent.Capabilities{Effort: slices.Clone(Efforts), Media: []string{agent.PartImage}}
}

// toolResult is a tool message as a tool_result block: its text, then an
// image block per image (#489).
func toolResult(m agent.Message) sdk.ContentBlockParamUnion {
	text, images := textAndImages(m)
	if len(images) == 0 {
		return sdk.NewToolResultBlock(m.ToolCallID, text, false)
	}
	var content []sdk.ToolResultBlockParamContentUnion
	if text != "" {
		content = append(content, sdk.ToolResultBlockParamContentUnion{OfText: &sdk.TextBlockParam{Text: text}})
	}
	for i := range images {
		content = append(content, sdk.ToolResultBlockParamContentUnion{OfImage: &images[i]})
	}
	return sdk.ContentBlockParamUnion{OfToolResult: &sdk.ToolResultBlockParam{ToolUseID: m.ToolCallID, Content: content}}
}

// userMessage is a user message's text, then an image block per image.
func userMessage(m agent.Message) sdk.MessageParam {
	text, images := textAndImages(m)
	var blocks []sdk.ContentBlockParamUnion
	if text != "" || len(images) == 0 {
		blocks = append(blocks, sdk.NewTextBlock(text))
	}
	for i := range images {
		blocks = append(blocks, sdk.ContentBlockParamUnion{OfImage: &images[i]})
	}
	return sdk.NewUserMessage(blocks...)
}

// textAndImages splits a message into its text and its images. The Messages
// API takes png, jpeg, gif and webp, so other images and all audio go as
// agent.PartNote lines in the text.
func textAndImages(m agent.Message) (text string, images []sdk.ImageBlockParam) {
	text = m.Text
	for _, p := range m.Parts {
		switch {
		case p.Type == agent.PartImage && imageType(p.MimeType):
			images = append(images, sdk.ImageBlockParam{
				Source: sdk.ImageBlockParamSourceUnion{OfBase64: &sdk.Base64ImageSourceParam{
					Data: p.Data, MediaType: sdk.Base64ImageSourceMediaType(p.MimeType)}}})
		case p.Type == agent.PartImage:
			text = agent.WithPartNotes(text, []agent.Part{p}, "the Messages API takes png, jpeg, gif and webp images")
		default:
			text = agent.WithPartNotes(text, []agent.Part{p}, "this connection takes no "+p.Type)
		}
	}
	return text, images
}

// imageType reports whether the Messages API takes images of this MIME type.
func imageType(mime string) bool {
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}

// Efforts lists the ProviderRequest.Effort levels the provider sends as
// output_config.effort (#375). A request's Effort replaces Config.Effort for
// that call. agent.EffortNone isn't one, since each model turns thinking off
// in its own way, and some can't. Which levels a model accepts depends on
// the model, and the API's error is the diagnostic. Changing the effort
// between calls of one conversation invalidates the prompt cache from the
// messages on, so a policy that changes it every step pays full input price
// on each.
var Efforts = []string{agent.EffortLow, agent.EffortMedium, agent.EffortHigh, "xhigh", "max"}

// check refuses each request field the API would reject or has no place
// for, before anything is sent.
func check(req agent.ProviderRequest) error {
	switch {
	case req.Temperature != nil:
		return fmt.Errorf("%w: Temperature (the Messages API rejects sampling parameters)", agent.ErrUnsupportedParam)
	case req.Seed != nil:
		return fmt.Errorf("%w: Seed (the Messages API has no seed)", agent.ErrUnsupportedParam)
	case req.Guided != nil:
		return fmt.Errorf("%w: Guided (the Messages API has no decoding constraint)", agent.ErrUnsupportedParam)
	case req.Penalties != nil && !(agent.Capabilities{}).CanPenalize(req.Penalties):
		return fmt.Errorf("%w: Penalties (the Messages API has no sampling penalties)", agent.ErrUnsupportedParam)
	case req.Effort != "" && !slices.Contains(Efforts, req.Effort):
		return fmt.Errorf("%w: Effort %q (output_config.effort takes %s)", agent.ErrUnsupportedParam, req.Effort, strings.Join(Efforts, ", "))
	}
	return nil
}

// built is one request ready to send.
type built struct {
	params sdk.MessageNewParams
	opts   []option.RequestOption
	// end hashes the conversation as sent, so the reply's thinking can be
	// stored under the key its message will have next step.
	end prefix
	// keep says whether to store the reply's thinking. A structured
	// finalize's reply is never sent back, so it isn't stored.
	keep bool
}

// params maps a request onto the SDK's. Every request asks for caching with
// the top-level cache_control, which caches up to the last cacheable block.
// The next step's request starts with the same bytes, so it reads them from
// the cache.
func (p *Provider) params(req agent.ProviderRequest, names provider.ToolNames) (built, error) {
	maxTokens := p.cfg.MaxTokens
	if req.MaxTokens > 0 {
		maxTokens = req.MaxTokens
	}
	out := sdk.MessageNewParams{
		Model:        sdk.Model(p.cfg.Model),
		MaxTokens:    int64(maxTokens),
		CacheControl: sdk.NewCacheControlEphemeralParam(),
	}
	if req.Instructions != "" {
		out.System = []sdk.TextBlockParam{{Text: req.Instructions}}
	}
	effort := p.cfg.Effort
	if req.Effort != "" {
		effort = req.Effort
	}
	if effort != "" {
		out.OutputConfig.Effort = sdk.OutputConfigEffort(effort)
	}
	for _, td := range req.Tools {
		schema, err := inputSchema(td.InputSchema)
		if err != nil {
			return built{}, fmt.Errorf("anthropic: tool %q: %w", td.Name, err)
		}
		tool := sdk.ToolParam{Name: names.Wire(td.Name), InputSchema: schema}
		if td.Description != "" {
			tool.Description = sdk.String(td.Description)
		}
		out.Tools = append(out.Tools, sdk.ToolUnionParam{OfTool: &tool})
	}
	if len(req.Tools) > 0 {
		out.ToolChoice = toolChoice(req.ToolChoice, names)
	}

	// Each assistant message goes as the API returned it, thinking included,
	// when the conversation before it is the one its thinking was made in.
	// Otherwise it goes as chakra rebuilds it, without thinking.
	// A reply with nothing to send is left out, since the API refuses a
	// message with no content. A reply that spent all its tokens thinking
	// has no text, and goes this way when its thinking can't be sent back
	// (#403).
	at := newPrefix(p.cfg.Model, out.System, out.Tools)
	resent := 0
	for _, m := range req.Messages {
		mp := message(m, names)
		if m.Role == agent.RoleAssistant && !p.cfg.NoThinkingReplay {
			if t, ok := p.thinking.get(at.at(m)); ok {
				mp = t.msg
				resent += t.blocks
			}
		}
		if emptyReply(mp) {
			continue
		}
		out.Messages = append(out.Messages, mp)
		at = at.add(mp)
	}
	b := built{end: at, keep: req.ResponseSchema.Len() == 0}

	switch p.cfg.Thinking {
	case "between_tools":
		out.Thinking = sdk.ThinkingConfigParamUnion{OfBetweenTools: &sdk.ThinkingConfigBetweenToolsParam{}}
	case "adaptive":
		out.Thinking = sdk.ThinkingConfigParamUnion{OfAdaptive: &sdk.ThinkingConfigAdaptiveParam{}}
	}
	if p.cfg.ThinkingDisplay != "" {
		out.Thinking = sdk.ThinkingConfigParamUnion{OfAdaptive: &sdk.ThinkingConfigAdaptiveParam{Display: sdk.ThinkingConfigAdaptiveDisplay(p.cfg.ThinkingDisplay)}}
	}
	// A resent block the API no longer accepts would fail the request with
	// a 400 on an account it enforces. drop_block drops the block instead,
	// and the turn goes on without that reasoning. between_tools takes no
	// block_binding, so there the history has to match.
	if resent > 0 && p.cfg.Thinking != "between_tools" {
		if out.Thinking.OfAdaptive == nil {
			out.Thinking = sdk.ThinkingConfigParamUnion{OfAdaptive: &sdk.ThinkingConfigAdaptiveParam{}}
		}
		out.Thinking.OfAdaptive.SetExtraFields(map[string]any{
			"block_binding": map[string]any{"prefix_mismatch_behavior": "drop_block"},
		})
		b.opts = append(b.opts, option.WithHeaderAdd("anthropic-beta", thinkingBindingBeta))
	}
	p.resent.Add(int64(resent))

	if req.ResponseSchema.Len() > 0 {
		var schema map[string]any
		if err := req.ResponseSchema.Bind(&schema); err != nil {
			return built{}, fmt.Errorf("anthropic: ResponseSchema: %w", err)
		}
		out.OutputConfig.Format = sdk.JSONOutputFormatParam{Schema: supportedSchema(schema).(map[string]any)}
		// The Runner's structured finalize sends the history ending on the
		// model's free answer. Current models take no prefill and refuse a
		// conversation that ends on the assistant, so ask for that answer
		// in a user turn.
		if n := len(req.Messages); n > 0 && req.Messages[n-1].Role == agent.RoleAssistant {
			out.Messages = append(out.Messages, sdk.NewUserMessage(sdk.NewTextBlock(finalizePrompt)))
		}
	}
	b.params = out
	return b, nil
}

// messages maps the conversation the way provider.Anthropic does, so
// switching providers doesn't change what the model reads.
func messages(in []agent.Message, names provider.ToolNames) []sdk.MessageParam {
	out := make([]sdk.MessageParam, 0, len(in))
	for _, m := range in {
		if mp := message(m, names); !emptyReply(mp) {
			out = append(out, mp)
		}
	}
	return out
}

// emptyReply says whether mp is an assistant message with no blocks, which
// the API refuses.
func emptyReply(mp sdk.MessageParam) bool {
	return mp.OfAssistant != nil && len(mp.OfAssistant.Content) == 0
}

// message maps one message. A tool result is a user turn, and a RoleSystem
// note is a user text turn, since chakra's notes go anywhere in the history.
func message(m agent.Message, names provider.ToolNames) sdk.MessageParam {
	switch m.Role {
	case agent.RoleAssistant:
		var blocks []sdk.ContentBlockParamUnion
		if m.Text != "" {
			blocks = append(blocks, sdk.NewTextBlock(m.Text))
		}
		for _, tc := range m.ToolCalls {
			blocks = append(blocks, sdk.NewToolUseBlock(tc.ID, toolInput(tc.Args), names.Wire(tc.Name)))
		}
		return sdk.NewAssistantMessage(blocks...)
	case agent.RoleTool:
		return sdk.NewUserMessage(toolResult(m))
	case agent.RoleUser:
		return userMessage(m)
	}
	return sdk.NewUserMessage(sdk.NewTextBlock(m.Text))
}

// unsupportedKeywords are the JSON Schema keywords structured outputs answer
// 400 to: numeric bounds, string lengths and array size limits.
var unsupportedKeywords = []string{
	"minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf",
	"minLength", "maxLength", "minItems", "maxItems", "uniqueItems",
}

// supportedSchema returns the part of a schema that structured outputs take.
// It drops unsupportedKeywords and sets additionalProperties to false on
// every object, which the API requires. The reply can still break a dropped
// rule. The Runner's structured finalize checks the reply against the full
// schema and asks again, so the rule still holds for what the turn returns.
func supportedSchema(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			if slices.Contains(unsupportedKeywords, k) {
				continue
			}
			switch k {
			case "properties", "$defs", "definitions":
				if m, ok := e.(map[string]any); ok {
					sub := make(map[string]any, len(m))
					for name, s := range m {
						sub[name] = supportedSchema(s)
					}
					out[k] = sub
					continue
				}
			}
			out[k] = supportedSchema(e)
		}
		if out["type"] == "object" || out["properties"] != nil {
			out["additionalProperties"] = false
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = supportedSchema(e)
		}
		return out
	}
	return v
}

// toolInput decodes a tool call's arguments into the object tool_use.input
// takes. An empty or unparseable value becomes an empty object.
func toolInput(args core.RawJSON) any {
	var v map[string]any
	if args.Len() == 0 || args.Bind(&v) != nil || v == nil {
		return map[string]any{}
	}
	return v
}

// inputSchema carries a tool's JSON Schema across whole. properties and
// required have fields of their own, and every other keyword rides in
// ExtraFields.
func inputSchema(schema any) (sdk.ToolInputSchemaParam, error) {
	var m map[string]any
	raw, err := json.Marshal(schema)
	if err != nil {
		return sdk.ToolInputSchemaParam{}, err
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return sdk.ToolInputSchemaParam{}, err
	}
	out := sdk.ToolInputSchemaParam{ExtraFields: map[string]any{}}
	for k, v := range m {
		switch k {
		case "type":
		case "properties":
			out.Properties = v
		case "required":
			if list, ok := v.([]any); ok {
				for _, r := range list {
					if s, ok := r.(string); ok {
						out.Required = append(out.Required, s)
					}
				}
			}
		default:
			out.ExtraFields[k] = v
		}
	}
	return out, nil
}

// toolChoice maps chakra's choice. Auto is the API's default and goes out as
// nothing. Current models answer 400 to a forced choice ("required" or a
// named tool), and that error comes back as the provider's.
func toolChoice(tc agent.ToolChoice, names provider.ToolNames) sdk.ToolChoiceUnionParam {
	switch tc.Mode {
	case "auto":
		return sdk.ToolChoiceUnionParam{OfAuto: &sdk.ToolChoiceAutoParam{}}
	case "required":
		return sdk.ToolChoiceUnionParam{OfAny: &sdk.ToolChoiceAnyParam{}}
	case "none":
		return sdk.ToolChoiceUnionParam{OfNone: &sdk.ToolChoiceNoneParam{}}
	case "function":
		return sdk.ToolChoiceParamOfTool(names.Wire(tc.Name))
	}
	return sdk.ToolChoiceUnionParam{}
}

// usage counts the whole prompt as InputTokens, cache reads and writes
// included, as provider.Anthropic does. CachedInputTokens is the part
// read from the cache.
func usage(input, cacheRead, cacheWrite, output int64) *agent.Usage {
	return &agent.Usage{
		InputTokens:       int(input + cacheRead + cacheWrite),
		OutputTokens:      int(output),
		CachedInputTokens: int(cacheRead),
	}
}

// Generate implements agent.Provider. With a ResponseSchema, the request asks
// for structured output, and Text holds the JSON document. It streams under
// the hood, so a high MaxTokens works here too.
func (p *Provider) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	if err := check(req); err != nil {
		return nil, err
	}
	names := provider.NewToolNames(req.Tools)
	b, err := p.params(req, names)
	if err != nil {
		return nil, err
	}
	// The SDK refuses a non-streaming call whose max_tokens could run past
	// ten minutes, so Generate streams and folds the events into a message.
	events := p.open(ctx, b)
	defer events.Close()
	var msg sdk.Message
	stopped := false
	for events.Next() {
		ev := events.Current()
		stopped = stopped || ev.Type == "message_stop"
		if ev.Type == "message_start" {
			p.dropped.Add(int64(countDropped(ev.Message.RawJSON())))
		}
		if err := msg.Accumulate(ev); err != nil {
			return nil, err
		}
	}
	if err := events.Err(); err != nil {
		return nil, err
	}
	if !stopped && msg.StopReason == "" {
		return nil, provider.CutOff(io.ErrUnexpectedEOF)
	}
	out := &agent.ProviderResponse{
		FinishReason: string(msg.StopReason),
		Usage:        usage(msg.Usage.InputTokens, msg.Usage.CacheReadInputTokens, msg.Usage.CacheCreationInputTokens, msg.Usage.OutputTokens),
	}
	var text, reason strings.Builder
	for _, block := range msg.Content {
		switch b := block.AsAny().(type) {
		case sdk.TextBlock:
			text.WriteString(b.Text)
		case sdk.ThinkingBlock:
			reason.WriteString(b.Thinking)
		case sdk.ToolUseBlock:
			out.ToolCalls = append(out.ToolCalls, agent.ToolCall{ID: b.ID, Name: names.Real(b.Name), Args: core.NewRawJSON(b.Input)})
		}
	}
	out.Text, out.Reasoning = text.String(), reason.String()
	if b.keep {
		p.keep(b.end, &msg, agent.Message{Role: agent.RoleAssistant, Text: out.Text, ToolCalls: out.ToolCalls})
	}
	return out, nil
}

// Stream implements agent.Provider. The SDK's events map onto chakra's
// deltas: thinking and text deltas, a tool_use block's start and its argument
// fragments, then the stop reason and the usage. Recv returns io.EOF after
// message_stop, and agent.ErrReplyCut when the reply breaks off or ends with
// neither a stop reason nor message_stop (#806).
func (p *Provider) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	if err := check(req); err != nil {
		return nil, err
	}
	names := provider.NewToolNames(req.Tools)
	b, err := p.params(req, names)
	if err != nil {
		return nil, err
	}
	return &stream{events: p.open(ctx, b), names: names, p: p, b: b}, nil
}

// open sends the request. It marks a failed read of the reply's body as
// agent.ErrReplyCut. The SDK's Err also returns failed requests and errors the
// server sent, and its types don't always tell them apart.
func (p *Provider) open(ctx context.Context, b built) *ssestream.Stream[sdk.MessageStreamEventUnion] {
	opts := append(slices.Clip(b.opts), option.WithMiddleware(markCut))
	return p.client.Messages.NewStreaming(ctx, b.params, opts...)
}

func markCut(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
	resp, err := next(req)
	if err == nil && resp.StatusCode == http.StatusOK {
		resp.Body = cutBody{resp.Body}
	}
	return resp, err
}

type cutBody struct{ io.ReadCloser }

func (b cutBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && err != io.EOF {
		err = provider.CutOff(err)
	}
	return n, err
}

type stream struct {
	events  *ssestream.Stream[sdk.MessageStreamEventUnion]
	names   provider.ToolNames
	pending []agent.Delta
	done    bool
	// The prompt's counts arrive on message_start, and the output's on
	// message_delta, so the usage delta waits for both.
	input, cacheRead, cacheWrite int64
	// msg folds the events so the reply's thinking can be stored when the
	// stream ends.
	p   *Provider
	b   built
	msg sdk.Message
}

func (s *stream) Recv() (agent.Delta, error) {
	for len(s.pending) == 0 {
		if s.done {
			return agent.Delta{}, io.EOF
		}
		if !s.events.Next() {
			if err := s.events.Err(); err != nil {
				return agent.Delta{}, err
			}
			if s.msg.StopReason == "" {
				return agent.Delta{}, provider.CutOff(io.ErrUnexpectedEOF)
			}
			return agent.Delta{}, io.EOF
		}
		ev := s.events.Current()
		if err := s.msg.Accumulate(ev); err != nil {
			return agent.Delta{}, err
		}
		s.pending = s.deltas(ev)
	}
	d := s.pending[0]
	s.pending = s.pending[1:]
	return d, nil
}

func (s *stream) deltas(ev sdk.MessageStreamEventUnion) []agent.Delta {
	switch e := ev.AsAny().(type) {
	case sdk.MessageStartEvent:
		u := e.Message.Usage
		s.input, s.cacheRead, s.cacheWrite = u.InputTokens, u.CacheReadInputTokens, u.CacheCreationInputTokens
		s.p.dropped.Add(int64(countDropped(e.Message.RawJSON())))
	case sdk.ContentBlockStartEvent:
		if tu, ok := e.ContentBlock.AsAny().(sdk.ToolUseBlock); ok {
			return []agent.Delta{{Kind: agent.DeltaToolCallStart, Index: int(e.Index), ToolCallID: tu.ID, ToolName: s.names.Real(tu.Name)}}
		}
	case sdk.ContentBlockDeltaEvent:
		switch d := e.Delta.AsAny().(type) {
		case sdk.TextDelta:
			if d.Text != "" {
				return []agent.Delta{{Kind: agent.DeltaText, Text: d.Text}}
			}
		case sdk.InputJSONDelta:
			if d.PartialJSON != "" {
				return []agent.Delta{{Kind: agent.DeltaToolCallArgs, Index: int(e.Index), Text: d.PartialJSON}}
			}
		case sdk.ThinkingDelta:
			if d.Thinking != "" {
				return []agent.Delta{{Kind: agent.DeltaReasoning, Text: d.Thinking}}
			}
		}
	case sdk.MessageDeltaEvent:
		var out []agent.Delta
		if e.Delta.StopReason != "" {
			out = append(out, agent.Delta{Kind: agent.DeltaFinish, FinishReason: string(e.Delta.StopReason)})
		}
		return append(out, agent.Delta{Kind: agent.DeltaUsage, Usage: usage(s.input, s.cacheRead, s.cacheWrite, e.Usage.OutputTokens)})
	case sdk.MessageStopEvent:
		s.done = true
		if s.b.keep {
			s.p.keep(s.b.end, &s.msg, s.reply())
		}
	}
	return nil
}

// reply is the assistant message the Runner builds from this stream's
// deltas, so its key matches the one the next step looks up.
func (s *stream) reply() agent.Message {
	m := agent.Message{Role: agent.RoleAssistant}
	var text strings.Builder
	for _, block := range s.msg.Content {
		switch b := block.AsAny().(type) {
		case sdk.TextBlock:
			text.WriteString(b.Text)
		case sdk.ToolUseBlock:
			m.ToolCalls = append(m.ToolCalls, agent.ToolCall{ID: b.ID, Name: s.names.Real(b.Name), Args: core.NewRawJSON(b.Input)})
		}
	}
	m.Text = text.String()
	return m
}

func (s *stream) Close() error { return s.events.Close() }
