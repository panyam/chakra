package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"

	ssehttp "github.com/panyam/servicekit/http"

	agent "github.com/panyam/chakra"
)

// OpenAIConfig configures an OpenAI-compatible chat-completions endpoint
// (OpenAI, lmstudio, vllm, LiteLLM-style proxies, gateways).
type OpenAIConfig struct {
	// BaseURL is the API root including any version prefix, e.g.
	// "http://localhost:1234/v1". The provider appends "/chat/completions".
	BaseURL string

	// APIKey, when non-empty, is sent as a Bearer token. Local servers
	// commonly need none.
	APIKey string

	// Model is the model identifier sent on every request.
	Model string

	// HTTPClient overrides the provider's client. Nil uses IdleTimeoutClient(nil, 0), which
	// gives up when the server sends nothing for ten minutes. A client set here
	// is used as it is, so wrap it in IdleTimeoutClient to keep that limit. Set
	// this for proxies, custom TLS, or timeouts. An overall client timeout also bounds
	// streaming reads, so prefer per-request ctx deadlines for streams.
	HTTPClient *http.Client

	// GuidedDialect names the server family, and so the request fields that
	// hold ProviderRequest.Guided. Guided decoding has no OpenAI-standard
	// field, so the provider can't guess one. Empty means the endpoint takes
	// no constraint, and a request with one is refused. An unknown value
	// fails NewOpenAI.
	GuidedDialect GuidedDialect

	// ExtraBody holds server-specific top-level request fields sent on every
	// request, such as llama.cpp's "cache_prompt": true. The provider sets
	// some keys itself, such as model, messages, and temperature when set.
	// Those keys keep the provider's value. So ExtraBody fills gaps and never
	// rewrites the conversation. NewOpenAI takes a shallow copy, so
	// changing the map afterwards has no effect.
	ExtraBody map[string]any

	// NoTemperature says the model behind this endpoint refuses a
	// temperature. OpenAI's reasoning models (gpt-5 and later, the o series)
	// refuse one on chat completions unless it is the default 1. It sets
	// Capabilities.Temperature to false, and the provider leaves a request's
	// Temperature out of the body.
	NoTemperature bool

	// NoSeed says the endpoint refuses a seed field, as Gemini's OpenAI
	// endpoint does with a 400 (#410). It sets Capabilities.Seed to false,
	// so think.Consensus runs its draws unseeded, and the provider leaves
	// a request's Seed out of the body.
	NoSeed bool

	// NoLogprobs says the endpoint refuses the logprobs fields. It sets
	// Capabilities.Logprobs to false, and the provider leaves a request's
	// Logprobs out of the body, so the response carries none (#18).
	NoLogprobs bool

	// NoResponseSchema says the endpoint refuses response_format json_schema
	// but takes json_object, as DeepSeek does (#215). A ResponseSchema then
	// goes out as json_object. json_object has no schema field, so the
	// schema itself is appended to the system message. The endpoint no
	// longer enforces the schema. Instead, the Runner validates the reply
	// and retries in the structured finalize.
	NoResponseSchema bool

	// NoImages says the model can't read images, though the wire can carry
	// them (#489). A llama.cpp server without a vision projector answers an
	// image with a 400. Each image in a tool result then goes as a
	// PartNote line instead.
	NoImages bool

	// Audio says the model reads audio, so a wav or mp3 clip in a tool
	// result goes out as input_audio. Few models take audio, so it is off
	// by default and audio goes as a PartNote line.
	Audio bool

	// Penalties lists the SamplingPenalties kinds the endpoint takes. Nil
	// means OpenAI's own pair, PenaltyFrequency and PenaltyPresence, which
	// most OpenAI-compatible servers also read. NewLlamaCpp sets all
	// four. A request that sets a kind outside the list is refused with
	// ErrUnsupportedParam. An unknown kind fails NewOpenAI.
	Penalties []string

	// Efforts lists the ProviderRequest.Effort levels the endpoint takes as
	// reasoning_effort, which OpenAI's reasoning models and Gemini's OpenAI
	// endpoint read (#375). Nil takes none, since most OpenAI-compatible
	// servers ignore the field. A request's Effort outside the list is
	// refused with ErrUnsupportedParam. A request's Effort replaces any
	// reasoning_effort in ExtraBody, which is the connection's default.
	// connection sets it for types "openai" and "gemini".
	Efforts []string

	// MaxTokens is sent as max_tokens on a request that sets no
	// ProviderRequest.MaxTokens. 0 sends none, and the server's own limit
	// applies. OpenAI's is the model's; llama.cpp's and Ollama's is none, so
	// their presets set one (DefaultLocalMaxTokens).
	MaxTokens int

	// TextToolCalls reads tool calls written as text in a reply, when the
	// request offered tools and the server returned none
	// (panyam/declaire#378). A call is a JSON object with a name and
	// arguments, in a fence or <tool_call> tags, or bare as the whole reply,
	// and must name an offered tool. Text before the first call stays the
	// reply's text, and text after it is dropped, since the model wrote it
	// before the call ran. A reply with no such call stays as it was. A model
	// served without a parser for its tool-call format needs it, as
	// Qwen2.5-Coder on llama-server does. While streaming, text goes out as it
	// comes up to where a call could start. NewLlamaCpp sets it.
	TextToolCalls bool

	// ThoughtSignatures says the server signs its tool calls and wants each
	// signature back, as Gemini 3 does. The provider sends back every
	// signature it has seen whatever this says. This adds
	// PlaceholderThoughtSignature to the first call of an assistant message
	// whose calls the provider never saw, such as a resumed session's.
	// connection sets it for type "gemini".
	ThoughtSignatures bool

	// LateSystemAsUser sends a system message as a user message once the
	// conversation has started, meaning after the first message that isn't
	// a system one. Gemini's OpenAI endpoint moves every system message into
	// its system instructions. So a request whose last message is a system
	// note, such as a TurnEnd hook's refusal or a step stage's note, ends on
	// the model's turn, and Gemini refuses it (#365). connection sets it for
	// type "gemini".
	LateSystemAsUser bool
}

// PlaceholderThoughtSignature stands in for a tool call's lost thought
// signature. Gemini accepts it instead of refusing the request, and warns
// that the model may do worse without the real one.
const PlaceholderThoughtSignature = "skip_thought_signature_validator"

// GuidedDialect selects how OpenAI encodes ProviderRequest.Guided.
type GuidedDialect string

const (
	// GuidedDialectLlamaCpp targets llama.cpp's llama-server. Grammar goes
	// out as "grammar" (GBNF) and JSONSchema as "json_schema". It has no
	// regex mode, so a Regex constraint is refused.
	GuidedDialectLlamaCpp GuidedDialect = "llamacpp"

	// GuidedDialectVLLM targets vLLM 0.12 and later. The constraint goes out
	// as "structured_outputs" with one of "grammar", "regex" or "json". vLLM
	// removed the older guided_* fields in 0.12, and they are not sent.
	GuidedDialectVLLM GuidedDialect = "vllm"

	// GuidedDialectOllama targets Ollama's OpenAI-compatible API. Its only
	// constraint is a JSON schema. JSONSchema goes out as response_format
	// json_schema, and Ollama turns that into its native format. A Grammar or
	// Regex is refused. A request that also has ResponseSchema is refused
	// too, because both would use the same field.
	GuidedDialectOllama GuidedDialect = "ollama"
)

// OpenAI implements Provider over the OpenAI-compatible
// chat-completions wire with no SDK dependency (net/http plus servicekit's
// WHATWG-conformant SSE reader). Safe for concurrent use.
type OpenAI struct {
	cfg  OpenAIConfig
	http *http.Client
	// sigs keeps the thought signature of each tool call the server signed,
	// by call ID, so buildBody can send it back. It lives here and not on
	// Message, which carries no provider blobs (A2).
	sigs *signatures
}

// NewOpenAI validates cfg and returns a provider. BaseURL and Model
// are required.
func NewOpenAI(cfg OpenAIConfig) (*OpenAI, error) {
	if cfg.BaseURL == "" || cfg.Model == "" {
		return nil, fmt.Errorf("agent: OpenAIConfig requires BaseURL and Model")
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = IdleTimeoutClient(nil, 0)
	}
	switch cfg.GuidedDialect {
	case "", GuidedDialectLlamaCpp, GuidedDialectVLLM, GuidedDialectOllama:
	default:
		return nil, fmt.Errorf("agent: unknown OpenAIConfig.GuidedDialect %q", cfg.GuidedDialect)
	}
	for _, k := range cfg.Penalties {
		switch k {
		case agent.PenaltyRepeat, agent.PenaltyFrequency, agent.PenaltyPresence, agent.PenaltyDRY:
		default:
			return nil, fmt.Errorf("agent: unknown OpenAIConfig.Penalties kind %q", k)
		}
	}
	if cfg.Penalties == nil {
		cfg.Penalties = []string{agent.PenaltyFrequency, agent.PenaltyPresence}
	}
	cfg.Penalties = slices.Clone(cfg.Penalties)
	cfg.ExtraBody = maps.Clone(cfg.ExtraBody)
	return &OpenAI{cfg: cfg, http: hc, sigs: &signatures{}}, nil
}

// ProviderCapabilities reports a seed unless OpenAIConfig.NoSeed says the
// endpoint refuses one. It reports a temperature unless
// OpenAIConfig.NoTemperature says the model refuses one. It reports the
// guided kinds that its GuidedDialect encodes. llama.cpp gets grammar and
// JSON schema, vLLM gets all three, Ollama gets JSON schema, and no dialect
// gets none. It reports the penalty kinds in OpenAIConfig.Penalties, the
// effort levels in OpenAIConfig.Efforts, and logprobs unless
// OpenAIConfig.NoLogprobs says the endpoint refuses them.
func (p *OpenAI) ProviderCapabilities() agent.Capabilities {
	c := agent.Capabilities{Seed: !p.cfg.NoSeed, Temperature: !p.cfg.NoTemperature, Penalties: slices.Clone(p.cfg.Penalties), Effort: slices.Clone(p.cfg.Efforts), Logprobs: !p.cfg.NoLogprobs, Media: p.media()}
	switch p.cfg.GuidedDialect {
	case GuidedDialectLlamaCpp:
		c.Guided = []string{agent.GuidedGrammar, agent.GuidedJSONSchema}
	case GuidedDialectVLLM:
		c.Guided = []string{agent.GuidedGrammar, agent.GuidedRegex, agent.GuidedJSONSchema}
	case GuidedDialectOllama:
		c.Guided = []string{agent.GuidedJSONSchema}
	}
	return c
}

// check refuses a request that this endpoint can't honor as asked. It runs
// before anything is sent.
func (p *OpenAI) check(req agent.ProviderRequest) error {
	if err := agent.RefusePenalties(req.Penalties, p.cfg.Penalties, "this endpoint takes "+strings.Join(p.cfg.Penalties, ", ")); err != nil {
		return err
	}
	if err := agent.RefuseEffort(req.Effort, p.cfg.Efforts, "this endpoint"); err != nil {
		return err
	}
	if req.Guided == nil {
		return nil
	}
	kind, err := req.Guided.Kind()
	if err != nil {
		return err
	}
	switch {
	case p.cfg.GuidedDialect == "":
		return fmt.Errorf("%w: Guided (OpenAIConfig.GuidedDialect is not set)", agent.ErrUnsupportedParam)
	case p.cfg.GuidedDialect == GuidedDialectLlamaCpp && kind == agent.GuidedRegex:
		return fmt.Errorf("%w: Guided.Regex (llama.cpp has no regex constraint)", agent.ErrUnsupportedParam)
	case p.cfg.GuidedDialect == GuidedDialectOllama && kind != agent.GuidedJSONSchema:
		return fmt.Errorf("%w: Guided.%s (Ollama takes a JSON schema only)", agent.ErrUnsupportedParam, kind)
	case p.cfg.GuidedDialect == GuidedDialectOllama && req.ResponseSchema.Len() > 0:
		return fmt.Errorf("%w: Guided with ResponseSchema (both are Ollama's response_format)", agent.ErrUnsupportedParam)
	}
	return nil
}

// guidedFields encodes g as top-level body fields for the configured
// dialect. check has already validated the pair.
func (p *OpenAI) guidedFields(g *agent.GuidedDecoding) map[string]any {
	var schema any
	if g.JSONSchema.Len() > 0 {
		_ = g.JSONSchema.Bind(&schema)
	}
	switch p.cfg.GuidedDialect {
	case GuidedDialectLlamaCpp:
		if g.Grammar != "" {
			return map[string]any{"grammar": g.Grammar}
		}
		return map[string]any{"json_schema": schema}
	case GuidedDialectVLLM:
		so := map[string]any{}
		switch {
		case g.Grammar != "":
			so["grammar"] = g.Grammar
		case g.Regex != "":
			so["regex"] = g.Regex
		default:
			so["json"] = schema
		}
		return map[string]any{"structured_outputs": so}
	case GuidedDialectOllama:
		return map[string]any{"response_format": map[string]any{
			"type":        "json_schema",
			"json_schema": map[string]any{"name": "guided", "schema": schema},
		}}
	}
	return nil
}

// ProviderError reports a non-2xx response from the model endpoint. The body
// is included verbatim (truncated to 2 KB) because OpenAI-compatible servers
// put the useful diagnostics there.
type ProviderError struct {
	StatusCode int
	Body       string
}

// Error implements error.
func (e *ProviderError) Error() string {
	return fmt.Sprintf("agent: provider returned HTTP %d: %s", e.StatusCode, e.Body)
}

// Stream implements Provider. Deltas map 1:1 from SSE chunks. Tool calls
// arrive as DeltaToolCallStart followed by DeltaToolCallArgs fragments on the
// same index. The stream ends with io.EOF after the server's [DONE] marker.
func (p *OpenAI) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	if err := p.check(req); err != nil {
		return nil, err
	}
	body := p.buildBody(req, true)
	resp, err := p.post(ctx, body)
	if err != nil {
		return nil, err
	}
	_, safeToReal := toolNameMaps(req.Tools)
	st := &openaiStream{nameMap: safeToReal, sigs: p.sigs}
	st.sseStream = sseStream{ctx: ctx, body: resp.Body, events: ssehttp.NewSSEEventReader(resp.Body), decode: st.decode, mustFinish: true}
	if p.cfg.TextToolCalls && len(req.Tools) > 0 {
		return newTextCallStream(st, safeToReal), nil
	}
	return st, nil
}

// Generate implements Provider with a non-streaming request. When
// req.ResponseSchema is set, the request carries response_format json_schema
// and the structured document is returned in ProviderResponse.Text.
func (p *OpenAI) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	if err := p.check(req); err != nil {
		return nil, err
	}
	body := p.buildBody(req, false)
	resp, err := p.post(ctx, body)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var full struct {
		Choices []struct {
			Message struct {
				Content          string       `json:"content"`
				ReasoningContent string       `json:"reasoning_content"`
				ToolCalls        []oaToolCall `json:"tool_calls"`
			} `json:"message"`
			FinishReason string      `json:"finish_reason"`
			Logprobs     *oaLogprobs `json:"logprobs"`
		} `json:"choices"`
		Usage   *oaUsage   `json:"usage"`
		Timings *oaTimings `json:"timings"`
	}
	if err := decodeReply(resp.Body, &full, "completion"); err != nil {
		return nil, err
	}
	if len(full.Choices) == 0 {
		return nil, fmt.Errorf("agent: completion had no choices")
	}
	choice := full.Choices[0]
	out := &agent.ProviderResponse{
		Text:         choice.Message.Content,
		Reasoning:    choice.Message.ReasoningContent,
		FinishReason: choice.FinishReason,
		Logprobs:     choice.Logprobs.tokens(),
	}
	_, safeToReal := toolNameMaps(req.Tools)
	for _, tc := range choice.Message.ToolCalls {
		p.sigs.put(tc.ID, tc.signature())
		args := tc.Function.Arguments
		if args == "" {
			args = "{}"
		}
		out.ToolCalls = append(out.ToolCalls, agent.ToolCall{ID: tc.ID, Name: realToolName(safeToReal, tc.Function.Name), Args: agent.ToolCallArgsFromJSON(json.RawMessage(args))})
	}
	if p.cfg.TextToolCalls && len(out.ToolCalls) == 0 {
		if calls, text, ok := textToolCalls(out.Text, safeToReal); ok {
			out.Text, out.ToolCalls, out.FinishReason = text, calls, "tool_calls"
		}
	}
	if full.Usage != nil {
		out.Usage = full.Usage.toUsage(full.Timings)
	}
	return out, nil
}

func (p *OpenAI) post(ctx context.Context, body map[string]any) (*http.Response, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("agent: encode request: %w", err)
	}
	return sendWithRetry(ctx, p.http, func() (*http.Request, error) {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
			strings.TrimSuffix(p.cfg.BaseURL, "/")+"/chat/completions", bytes.NewReader(raw))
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

// media is the Part types the provider sends, for Capabilities.Media.
func (p *OpenAI) media() []string {
	var m []string
	if !p.cfg.NoImages {
		m = append(m, agent.PartImage)
	}
	if p.cfg.Audio {
		m = append(m, agent.PartAudio)
	}
	return m
}

// mediaContent splits a message's parts into chat-completions content
// parts and the parts it notes instead. Audio in a format input_audio can't
// take is noted too.
func (p *OpenAI) mediaContent(parts []agent.Part) (content []map[string]any, dropped []agent.Part) {
	sent, dropped := agent.SplitParts(parts, p.media())
	for _, part := range sent {
		switch part.Type {
		case agent.PartImage:
			content = append(content, map[string]any{"type": "image_url", "image_url": map[string]any{"url": dataURL(part)}})
		case agent.PartAudio:
			if f := audioFormat(part.MimeType); f != "" {
				content = append(content, map[string]any{"type": "input_audio", "input_audio": map[string]any{"data": part.Data, "format": f}})
			} else {
				dropped = append(dropped, part)
			}
		}
	}
	return content, dropped
}

// buildBody produces the chat-completions request. Kept as one method so the
// wire-shape test pins the exact JSON we emit.
func (p *OpenAI) buildBody(req agent.ProviderRequest, stream bool) map[string]any {
	realToSafe, _ := toolNameMaps(req.Tools)
	msgs := make([]map[string]any, 0, len(req.Messages)+1)
	instructions := req.Instructions
	jsonObject := !stream && p.cfg.NoResponseSchema && req.ResponseSchema.Len() > 0
	if jsonObject {
		note := "Reply with only a JSON document that matches this JSON schema:\n" + string(req.ResponseSchema.Raw())
		if instructions != "" {
			note = instructions + "\n\n" + note
		}
		instructions = note
	}
	if instructions != "" {
		msgs = append(msgs, map[string]any{"role": "system", "content": instructions})
	}
	started := false
	// Chat completions takes images and audio only in user messages, so a
	// step's tool media waits in media and goes out as one user message
	// after the step's last tool message (#489).
	var media []map[string]any
	flushMedia := func() {
		if len(media) > 0 {
			msgs = append(msgs, map[string]any{"role": string(agent.RoleUser), "content": media})
			media = nil
		}
	}
	for _, m := range req.Messages {
		if m.Role != agent.RoleTool {
			flushMedia()
		}
		entry := map[string]any{"role": string(m.Role)}
		if m.Role != agent.RoleSystem {
			started = true
		} else if started && p.cfg.LateSystemAsUser {
			entry["role"] = string(agent.RoleUser)
		}
		switch m.Role {
		case agent.RoleTool:
			entry["tool_call_id"] = m.ToolCallID
			content, dropped := p.mediaContent(m.Parts)
			text := notedText(m.Text, dropped)
			if len(content) > 0 {
				if text != "" {
					text += "\n"
				}
				text += fmt.Sprintf("[%d attachment(s) follow in the next user message]", len(content))
				media = append(media, map[string]any{"type": "text", "text": "Attachments from tool call " + m.ToolCallID + ":"})
				media = append(media, content...)
			}
			entry["content"] = text
		case agent.RoleAssistant:
			if m.Text != "" || len(m.ToolCalls) == 0 {
				entry["content"] = m.Text
			}
			if len(m.ToolCalls) > 0 {
				calls := make([]map[string]any, len(m.ToolCalls))
				signed := false
				for i, tc := range m.ToolCalls {
					calls[i] = map[string]any{
						"id":   tc.ID,
						"type": "function",
						"function": map[string]any{
							"name":      safeToolName(realToSafe, tc.Name),
							"arguments": string(tc.Args.Raw()),
						},
					}
					if sig := p.sigs.get(tc.ID); sig != "" {
						calls[i]["extra_content"] = signatureField(sig)
						signed = true
					}
				}
				// Gemini signs only the first call of a step, and wants a
				// signature on it.
				if !signed && p.cfg.ThoughtSignatures {
					calls[0]["extra_content"] = signatureField(PlaceholderThoughtSignature)
				}
				entry["tool_calls"] = calls
			}
		case agent.RoleUser:
			content, dropped := p.mediaContent(m.Parts)
			text := notedText(m.Text, dropped)
			if len(content) == 0 {
				entry["content"] = text
				break
			}
			if text != "" {
				content = append([]map[string]any{{"type": "text", "text": text}}, content...)
			}
			entry["content"] = content
		default:
			entry["content"] = m.Text
		}
		msgs = append(msgs, entry)
	}
	flushMedia()

	body := map[string]any{
		"model":    p.cfg.Model,
		"messages": msgs,
	}
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, len(req.Tools))
		for i, td := range req.Tools {
			tools[i] = map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        realToSafe[td.Name],
					"description": td.Description,
					"parameters":  td.InputSchema,
				},
			}
		}
		body["tools"] = tools
	}
	if req.Temperature != nil && !p.cfg.NoTemperature {
		body["temperature"] = *req.Temperature
	}
	if n := req.MaxTokens; n > 0 {
		body["max_tokens"] = n
	} else if n := p.cfg.MaxTokens; n > 0 {
		body["max_tokens"] = n
	}
	if req.Seed != nil && !p.cfg.NoSeed {
		body["seed"] = *req.Seed
	}
	if req.Effort != "" {
		body["reasoning_effort"] = req.Effort
	}
	if req.Logprobs != nil && !p.cfg.NoLogprobs {
		body["logprobs"] = true
		if k := req.Logprobs.TopK; k > 0 {
			body["top_logprobs"] = k
		}
	}
	if pen := req.Penalties; pen != nil {
		for k, v := range map[string]any{
			"repeat_penalty":     pen.Repeat,
			"repeat_last_n":      pen.RepeatLastN,
			"frequency_penalty":  pen.Frequency,
			"presence_penalty":   pen.Presence,
			"dry_multiplier":     pen.DRYMultiplier,
			"dry_base":           pen.DRYBase,
			"dry_allowed_length": pen.DRYAllowedLength,
		} {
			switch v := v.(type) {
			case *float64:
				if v != nil {
					body[k] = *v
				}
			case *int:
				if v != nil {
					body[k] = *v
				}
			}
		}
	}
	if req.Guided != nil {
		maps.Copy(body, p.guidedFields(req.Guided))
	}
	if len(req.Tools) > 0 && !req.ToolChoice.IsZero() {
		choice := req.ToolChoice
		if choice.Mode == "function" {
			choice.Name = safeToolName(realToSafe, choice.Name) // match the sanitized tools-list name
		}
		if tc := toolChoiceWire(choice); tc != nil {
			body["tool_choice"] = tc
		}
	}
	if stream {
		body["stream"] = true
		body["stream_options"] = map[string]any{"include_usage": true}
	} else if jsonObject {
		body["response_format"] = map[string]any{"type": "json_object"}
	} else if req.ResponseSchema.Len() > 0 {
		var schema any
		if req.ResponseSchema.Bind(&schema) == nil {
			body["response_format"] = map[string]any{
				"type": "json_schema",
				"json_schema": map[string]any{
					"name":   "response",
					"schema": schema,
				},
			}
		}
	}
	for k, v := range p.cfg.ExtraBody {
		if _, set := body[k]; !set {
			body[k] = v
		}
	}
	return body
}

type oaToolCall struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
	ExtraContent *struct {
		Google struct {
			ThoughtSignature string `json:"thought_signature"`
		} `json:"google"`
	} `json:"extra_content,omitempty"`
}

func signatureField(sig string) map[string]any {
	return map[string]any{"google": map[string]any{"thought_signature": sig}}
}

// maxSignatures bounds the signatures one provider keeps. A turn needs only
// those of its own history, and a call evicted early gets the placeholder.
const maxSignatures = 4096

// signatures maps tool-call IDs to thought signatures, forgetting the
// oldest past maxSignatures. Safe for concurrent use.
type signatures struct {
	mu    sync.Mutex
	byID  map[string]string
	order []string
}

func (s *signatures) put(id, sig string) {
	if s == nil || id == "" || sig == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.byID == nil {
		s.byID = make(map[string]string)
	}
	if _, ok := s.byID[id]; !ok {
		s.order = append(s.order, id)
	}
	s.byID[id] = sig
	if len(s.order) > maxSignatures {
		delete(s.byID, s.order[0])
		s.order = s.order[1:]
	}
}

func (s *signatures) get(id string) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.byID[id]
}

func (tc oaToolCall) signature() string {
	if tc.ExtraContent == nil {
		return ""
	}
	return tc.ExtraContent.Google.ThoughtSignature
}

type oaUsage struct {
	PromptTokens        int `json:"prompt_tokens"`
	CompletionTokens    int `json:"completion_tokens"`
	TotalTokens         int `json:"total_tokens"`
	PromptTokensDetails *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	CompletionTokensDetails *struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
}

// oaTimings is llama.cpp's own report, beside usage. Only cache_n is read,
// for builds that predate prompt_tokens_details.
type oaTimings struct {
	CacheN int `json:"cache_n"`
}

func (u *oaUsage) toUsage(t *oaTimings) *agent.Usage {
	out := &agent.Usage{InputTokens: u.PromptTokens, OutputTokens: u.CompletionTokens}
	switch {
	case u.PromptTokensDetails != nil:
		out.CachedInputTokens = u.PromptTokensDetails.CachedTokens
	case t != nil:
		out.CachedInputTokens = t.CacheN
	}
	if d := u.CompletionTokensDetails; d != nil {
		out.ReasoningTokens = d.ReasoningTokens
	}
	// Gemini's OpenAI endpoint leaves its thinking out of completion_tokens
	// and sends no reasoning count. The thinking shows only in total_tokens,
	// and Google bills it as output. So a total above prompt plus completion
	// is thinking, and it goes back into the output (#374).
	if gap := u.TotalTokens - u.PromptTokens - u.CompletionTokens; gap > 0 && out.ReasoningTokens == 0 {
		out.OutputTokens += gap
		out.ReasoningTokens = gap
	}
	return out
}

// oaLogprobs is a choice's logprobs on the chat-completions wire. OpenAI,
// llama.cpp and vLLM all put the text's tokens under content.
type oaLogprobs struct {
	Content []struct {
		Token       string  `json:"token"`
		Logprob     float64 `json:"logprob"`
		TopLogprobs []struct {
			Token   string  `json:"token"`
			Logprob float64 `json:"logprob"`
		} `json:"top_logprobs"`
	} `json:"content"`
}

// tokens converts the wire form, and returns nil for a nil or empty one.
func (l *oaLogprobs) tokens() []agent.TokenLogprob {
	if l == nil || len(l.Content) == 0 {
		return nil
	}
	out := make([]agent.TokenLogprob, len(l.Content))
	for i, c := range l.Content {
		out[i] = agent.TokenLogprob{Token: c.Token, Logprob: c.Logprob}
		for _, t := range c.TopLogprobs {
			out[i].Top = append(out[i].Top, agent.TopLogprob{Token: t.Token, Logprob: t.Logprob})
		}
	}
	return out
}

type oaChunk struct {
	Choices []struct {
		Delta struct {
			Content          string       `json:"content"`
			ReasoningContent string       `json:"reasoning_content"`
			Reasoning        string       `json:"reasoning"`
			ToolCalls        []oaToolCall `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string     `json:"finish_reason"`
		Logprobs     *oaLogprobs `json:"logprobs"`
	} `json:"choices"`
	Usage   *oaUsage    `json:"usage"`
	Timings *oaTimings  `json:"timings"`
	Error   streamError `json:"error"`
}

// openaiStream adapts the SSE body to the Stream interface via servicekit's
// WHATWG-conformant SSEEventReader (multi-line data joining, BOM stripping,
// comment skipping). Recv keeps a small queue because one SSE event can
// expand to several Deltas.
type openaiStream struct {
	sseStream
	started map[int]bool
	nameMap map[string]string // safe→real tool name, to reverse sanitized names on tool_call deltas
	// reasoningChunks counts the chunks that carried reasoning. llama.cpp
	// streams one token per chunk and sends no reasoning count, so this
	// count stands in for one (#374).
	reasoningChunks int
	sigs            *signatures
	// ids holds the call ID started at each index, and alias sends a wire
	// index to the index it now stands for. Gemini streams every parallel
	// call whole at index 0, so a new ID at a started index is a new call.
	ids   map[int]string
	alias map[int]int
	next  int
}

// decode turns one SSE data payload into Deltas. The "[DONE]" sentinel ends the
// stream; otherwise the chunk is unmarshalled and expanded via chunkDeltas.
func (s *openaiStream) decode(payload string) ([]agent.Delta, bool, error) {
	if payload == "[DONE]" {
		return nil, true, nil
	}
	var chunk oaChunk
	if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
		return nil, false, fmt.Errorf("agent: bad SSE chunk: %w", err)
	}
	if chunk.Error.sent {
		return nil, false, chunk.Error.err()
	}
	return s.chunkDeltas(chunk), false, nil
}

// chunkDeltas expands one chat-completions chunk into Deltas. It keeps the
// per-index started map so a tool call's first fragment is a DeltaToolCallStart
// and the rest are DeltaToolCallArgs.
func (s *openaiStream) chunkDeltas(chunk oaChunk) []agent.Delta {
	var out []agent.Delta
	if len(chunk.Choices) > 0 {
		if d := chunk.Choices[0].Delta; d.ReasoningContent+d.Reasoning != "" {
			s.reasoningChunks++
		}
	}
	if chunk.Usage != nil {
		u := chunk.Usage.toUsage(chunk.Timings)
		if u.ReasoningTokens == 0 {
			u.ReasoningTokens = min(s.reasoningChunks, u.OutputTokens)
		}
		out = append(out, agent.Delta{Kind: agent.DeltaUsage, Usage: u})
	}
	if len(chunk.Choices) == 0 {
		return out
	}
	choice := chunk.Choices[0]
	if choice.Delta.Content != "" {
		out = append(out, agent.Delta{Kind: agent.DeltaText, Text: choice.Delta.Content})
	}
	if lp := choice.Logprobs.tokens(); len(lp) > 0 {
		out = append(out, agent.Delta{Kind: agent.DeltaLogprobs, Logprobs: lp})
	}
	if r := choice.Delta.ReasoningContent + choice.Delta.Reasoning; r != "" {
		out = append(out, agent.Delta{Kind: agent.DeltaReasoning, Text: r})
	}
	for _, tc := range choice.Delta.ToolCalls {
		if s.started == nil {
			s.started, s.ids, s.alias = make(map[int]bool), make(map[int]string), make(map[int]int)
		}
		idx := tc.Index
		if a, ok := s.alias[tc.Index]; ok {
			idx = a
		}
		if tc.ID != "" && s.started[idx] && s.ids[idx] != tc.ID {
			idx = s.next
			s.alias[tc.Index] = idx
		}
		s.next = max(s.next, idx+1)
		if tc.ID != "" {
			s.sigs.put(tc.ID, tc.signature())
		} else if sig := tc.signature(); sig != "" {
			s.sigs.put(s.ids[idx], sig)
		}
		if !s.started[idx] {
			s.started[idx] = true
			s.ids[idx] = tc.ID
			out = append(out, agent.Delta{
				Kind:       agent.DeltaToolCallStart,
				Index:      idx,
				ToolCallID: tc.ID,
				ToolName:   realToolName(s.nameMap, tc.Function.Name),
				Text:       tc.Function.Arguments,
			})
			continue
		}
		if tc.Function.Arguments != "" {
			out = append(out, agent.Delta{Kind: agent.DeltaToolCallArgs, Index: idx, Text: tc.Function.Arguments})
		}
	}
	if choice.FinishReason != nil && *choice.FinishReason != "" {
		out = append(out, agent.Delta{Kind: agent.DeltaFinish, FinishReason: *choice.FinishReason})
	}
	return out
}

// toolChoiceWire renders the OpenAI-compatible tool_choice value, or nil when unset.
func toolChoiceWire(tc agent.ToolChoice) any {
	switch tc.Mode {
	case "", "auto":
		if tc.Mode == "" {
			return nil
		}
		return "auto"
	case "required", "none":
		return tc.Mode
	case "function":
		return map[string]any{"type": "function", "function": map[string]any{"name": tc.Name}}
	default:
		return nil
	}
}
