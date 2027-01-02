package provider

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	ssehttp "github.com/panyam/servicekit/http"

	agent "github.com/panyam/chakra"
)

// DefaultGeminiBaseURL is the Gemini API root that NewGemini uses when
// GeminiConfig.BaseURL is empty.
const DefaultGeminiBaseURL = "https://generativelanguage.googleapis.com/v1beta"

// GeminiThinkingLevels are the ProviderRequest.Effort levels Gemini sends as
// generationConfig.thinkingConfig.thinkingLevel. Gemini 3 models read them.
// Which ones a model takes depends on the model, and the API answers 400 to
// a level the model lacks. Gemini 2.5 models take a thinking budget instead,
// so leave Effort empty for them.
var GeminiThinkingLevels = []string{"minimal", agent.EffortLow, agent.EffortMedium, agent.EffortHigh}

// geminiPenalties are the SamplingPenalties kinds generationConfig takes.
var geminiPenalties = []string{agent.PenaltyFrequency, agent.PenaltyPresence}

// geminiMintedPrefix starts the ID of a tool call that Gemini sent without
// one. The provider sends such an ID back as no ID at all, since Gemini
// never issued it.
const geminiMintedPrefix = "gemini-call-"

// GeminiConfig configures the Gemini API's native generateContent endpoint.
type GeminiConfig struct {
	// BaseURL is the API root including the version, such as
	// DefaultGeminiBaseURL, the default. The provider appends
	// "/models/<Model>:generateContent" and ":streamGenerateContent". A
	// gateway that serves Gemini's wire, such as Databricks Unity AI
	// Gateway's gemini route, sets its own root here.
	BaseURL string

	// APIKey is sent as the x-goog-api-key header. Empty sends no key, for a
	// caller whose HTTPClient adds its own credentials, such as a bearer
	// token from a token source.
	APIKey string

	// Model is the model sent on every request, such as
	// "gemini-3.5-flash-lite" (required). A "models/" prefix is accepted
	// and dropped.
	Model string

	// MaxTokens is sent as generationConfig.maxOutputTokens when positive.
	// A positive ProviderRequest.MaxTokens overrides it. Zero sends no cap,
	// and the model's own limit applies.
	MaxTokens int

	// Effort is the thinkingLevel sent when a request sets no Effort, such as
	// a connection's reasoningEffort. Empty sends none, and the model thinks
	// at its default level. It must be one of GeminiThinkingLevels.
	Effort string

	// NoThoughts stops the provider from asking for thought summaries
	// (thinkingConfig.includeThoughts). By default it asks, so a thinking
	// model's reasoning streams as DeltaReasoning. Set it for a model that
	// doesn't think, which answers 400 to thinkingConfig.
	NoThoughts bool

	// HTTPClient overrides the provider's client. Nil uses IdleTimeoutClient(nil, 0), which
	// gives up when the server sends nothing for ten minutes. A client set here
	// is used as it is, so wrap it in IdleTimeoutClient to keep that limit. A caller that authenticates
	// with something other than an API key, such as an Entra token, sets a
	// client whose transport adds it. An overall client timeout also bounds
	// streaming reads, so prefer per-request ctx deadlines for streams.
	HTTPClient *http.Client
}

// Gemini implements Provider over the Gemini API's native generateContent
// wire, with no SDK dependency. The "gemini" connection type uses Gemini's
// OpenAI-compatible endpoint through OpenAI instead. Safe for concurrent use.
//
// Gemini signs the tool calls of a thinking model and refuses the next
// request unless each signature comes back with its call. A signature is
// provider data, and agent.Message can't hold it (CONSTRAINTS A2), so the
// provider keeps the signatures it has seen by call ID, as OpenAI does for
// the "gemini" type. A call it never saw, such as one from a resumed session,
// goes back with PlaceholderThoughtSignature.
type Gemini struct {
	cfg    GeminiConfig
	http   *http.Client
	sigs   *signatures
	prefix string
	minted atomic.Uint64
}

// NewGemini validates cfg and returns a provider. Model is required. BaseURL
// defaults to DefaultGeminiBaseURL.
func NewGemini(cfg GeminiConfig) (*Gemini, error) {
	cfg.Model = strings.TrimPrefix(cfg.Model, "models/")
	if cfg.Model == "" {
		return nil, fmt.Errorf("agent: GeminiConfig requires Model")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = DefaultGeminiBaseURL
	}
	if err := agent.RefuseEffort(cfg.Effort, GeminiThinkingLevels, "the Gemini API"); err != nil {
		return nil, err
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = IdleTimeoutClient(nil, 0)
	}
	var b [4]byte
	_, _ = rand.Read(b[:])
	return &Gemini{cfg: cfg, http: hc, sigs: &signatures{}, prefix: geminiMintedPrefix + hex.EncodeToString(b[:]) + "-"}, nil
}

// ProviderCapabilities reports a seed, a temperature, the frequency and
// presence penalties, the thinking levels in GeminiThinkingLevels, and images
// and audio in tool results. Gemini takes no decoding constraint beyond a
// response schema, and the provider asks for no logprobs.
func (p *Gemini) ProviderCapabilities() agent.Capabilities {
	return agent.Capabilities{
		Seed:        true,
		Temperature: true,
		Penalties:   slices.Clone(geminiPenalties),
		Effort:      slices.Clone(GeminiThinkingLevels),
		Media:       []string{agent.PartImage, agent.PartAudio},
	}
}

// check refuses each request field the Gemini API can't honor, before
// anything is sent.
func (p *Gemini) check(req agent.ProviderRequest) error {
	if req.Guided != nil {
		return fmt.Errorf("%w: Guided (the Gemini API has no decoding constraint; use ResponseSchema)", agent.ErrUnsupportedParam)
	}
	if err := agent.RefuseEffort(req.Effort, GeminiThinkingLevels, "the Gemini API"); err != nil {
		return err
	}
	return agent.RefusePenalties(req.Penalties, geminiPenalties, "the Gemini API takes frequency and presence")
}

// Stream implements Provider over streamGenerateContent with alt=sse. Each
// SSE event is a whole GenerateContentResponse holding the next parts. Text
// parts map to DeltaText, thought parts to DeltaReasoning, and each
// functionCall part to a DeltaToolCallStart and one DeltaToolCallArgs, since
// Gemini sends a call's arguments whole. The finish reason comes as
// DeltaFinish, then the usage as one DeltaUsage. The stream ends at EOF.
func (p *Gemini) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	if err := p.check(req); err != nil {
		return nil, err
	}
	resp, err := p.post(ctx, ":streamGenerateContent?alt=sse", p.buildBody(req, true))
	if err != nil {
		return nil, err
	}
	_, safeToReal := toolNameMaps(req.Tools)
	st := &geminiStream{p: p, nameMap: safeToReal}
	st.sseStream = sseStream{ctx: ctx, body: resp.Body, events: ssehttp.NewSSEEventReader(resp.Body), decode: st.decode, mustFinish: true}
	return st, nil
}

// Generate implements Provider with one generateContent call. When
// req.ResponseSchema is set, the request asks for JSON matching it through
// generationConfig.responseJsonSchema, and Text holds the reply's JSON.
func (p *Gemini) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	if err := p.check(req); err != nil {
		return nil, err
	}
	resp, err := p.post(ctx, ":generateContent", p.buildBody(req, false))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var full geminiResponse
	if err := decodeReply(resp.Body, &full, "generateContent"); err != nil {
		return nil, err
	}
	_, safeToReal := toolNameMaps(req.Tools)
	out := &agent.ProviderResponse{}
	var text, reason strings.Builder
	for _, part := range full.parts() {
		switch {
		case part.FunctionCall != nil:
			out.ToolCalls = append(out.ToolCalls, p.toolCall(part, safeToReal))
		case part.Thought:
			reason.WriteString(part.Text)
		default:
			text.WriteString(part.Text)
		}
	}
	out.Text, out.Reasoning = text.String(), reason.String()
	out.FinishReason = full.finishReason(len(out.ToolCalls) > 0)
	if full.UsageMetadata != nil {
		out.Usage = full.UsageMetadata.usage()
	}
	return out, nil
}

// toolCall turns a functionCall part into an agent.ToolCall. A call with no
// ID gets a minted one, and a signed call's signature is kept for the next
// request.
func (p *Gemini) toolCall(part geminiPart, safeToReal map[string]string) agent.ToolCall {
	fc := part.FunctionCall
	id := fc.ID
	if id == "" {
		id = p.prefix + strconv.FormatUint(p.minted.Add(1), 10)
	}
	p.sigs.put(id, part.ThoughtSignature)
	args := fc.Args
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage("{}")
	}
	return agent.ToolCall{ID: id, Name: realToolName(safeToReal, fc.Name), Args: agent.ToolCallArgsFromJSON(args)}
}

func (p *Gemini) post(ctx context.Context, method string, body map[string]any) (*http.Response, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("agent: encode request: %w", err)
	}
	url := strings.TrimSuffix(p.cfg.BaseURL, "/") + "/models/" + p.cfg.Model + method
	return sendWithRetry(ctx, p.http, func() (*http.Request, error) {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		if p.cfg.APIKey != "" {
			httpReq.Header.Set("x-goog-api-key", p.cfg.APIKey)
		}
		return httpReq, nil
	})
}

// buildBody produces the generateContent request. Kept as one method so the
// wire-shape tests pin the exact JSON the provider sends.
func (p *Gemini) buildBody(req agent.ProviderRequest, stream bool) map[string]any {
	realToSafe, _ := toolNameMaps(req.Tools)
	names := map[string]string{}
	for _, m := range req.Messages {
		for _, tc := range m.ToolCalls {
			names[tc.ID] = tc.Name
		}
	}

	var contents []map[string]any
	add := func(role string, parts ...map[string]any) {
		if len(parts) == 0 {
			return
		}
		// Gemini wants turns to alternate, so parts for the same role as the
		// last turn join it. Parallel tool results become one turn this way.
		if n := len(contents); n > 0 && contents[n-1]["role"] == role {
			contents[n-1]["parts"] = append(contents[n-1]["parts"].([]map[string]any), parts...)
			return
		}
		contents = append(contents, map[string]any{"role": role, "parts": parts})
	}
	for _, m := range req.Messages {
		switch m.Role {
		case agent.RoleAssistant:
			var parts []map[string]any
			if m.Text != "" {
				parts = append(parts, map[string]any{"text": m.Text})
			}
			signed := false
			first := len(parts)
			for _, tc := range m.ToolCalls {
				call := map[string]any{"name": safeToolName(realToSafe, tc.Name), "args": rawToInput(tc.Args)}
				if !strings.HasPrefix(tc.ID, geminiMintedPrefix) {
					call["id"] = tc.ID
				}
				part := map[string]any{"functionCall": call}
				if sig := p.sigs.get(tc.ID); sig != "" {
					part["thoughtSignature"] = sig
					signed = true
				}
				parts = append(parts, part)
			}
			// A thinking model signs the first call of each step and refuses
			// a history whose first call has no signature.
			if len(m.ToolCalls) > 0 && !signed {
				parts[first]["thoughtSignature"] = PlaceholderThoughtSignature
			}
			add("model", parts...)
		case agent.RoleTool:
			add("user", p.toolResult(m, safeToolName(realToSafe, names[m.ToolCallID]))...)
		default:
			// RoleUser, and RoleSystem notes that sit mid-history. Gemini's
			// system instruction is one top-level field, so a mid-history
			// note goes as user text.
			media, dropped := geminiMedia(m.Parts)
			if text := notedText(m.Text, dropped); text != "" {
				add("user", map[string]any{"text": text})
			}
			add("user", media...)
		}
	}

	gen := map[string]any{}
	if !stream && req.ResponseSchema.Len() > 0 {
		var schema any
		if req.ResponseSchema.Bind(&schema) == nil {
			gen["responseMimeType"] = "application/json"
			gen["responseJsonSchema"] = schema
			// The structured finalize sends the history ending on the
			// model's free answer. Ask for the JSON in a user turn.
			if n := len(req.Messages); n > 0 && req.Messages[n-1].Role == agent.RoleAssistant {
				add("user", map[string]any{"text": anthropicFinalizePrompt})
			}
		}
	}
	if req.Temperature != nil {
		gen["temperature"] = *req.Temperature
	}
	if n := cmpOr(req.MaxTokens, p.cfg.MaxTokens); n > 0 {
		gen["maxOutputTokens"] = n
	}
	if req.Seed != nil {
		gen["seed"] = *req.Seed
	}
	if pen := req.Penalties; pen != nil {
		if pen.Frequency != nil {
			gen["frequencyPenalty"] = *pen.Frequency
		}
		if pen.Presence != nil {
			gen["presencePenalty"] = *pen.Presence
		}
	}
	thinking := map[string]any{}
	if !p.cfg.NoThoughts {
		thinking["includeThoughts"] = true
	}
	if level := cmpOrString(req.Effort, p.cfg.Effort); level != "" {
		thinking["thinkingLevel"] = level
	}
	if len(thinking) > 0 {
		gen["thinkingConfig"] = thinking
	}

	if contents == nil {
		contents = []map[string]any{}
	}
	body := map[string]any{"contents": contents}
	if req.Instructions != "" {
		body["systemInstruction"] = map[string]any{"parts": []map[string]any{{"text": req.Instructions}}}
	}
	if len(gen) > 0 {
		body["generationConfig"] = gen
	}
	if len(req.Tools) > 0 {
		decls := make([]map[string]any, 0, len(req.Tools))
		for _, td := range req.Tools {
			d := map[string]any{"name": realToSafe[td.Name], "description": td.Description}
			if params := geminiParameters(td.InputSchema); params != nil {
				d["parameters"] = params
			}
			decls = append(decls, d)
		}
		body["tools"] = []map[string]any{{"functionDeclarations": decls}}
		if tc := geminiToolConfig(req.ToolChoice, realToSafe); tc != nil {
			body["toolConfig"] = tc
		}
	}
	return body
}

// toolResult is a tool result's parts: a functionResponse holding the text,
// then an inlineData part for each image or audio clip Gemini takes. Other
// parts go as PartNote lines in the text.
func (p *Gemini) toolResult(m agent.Message, name string) []map[string]any {
	media, dropped := geminiMedia(m.Parts)
	resp := map[string]any{"name": name, "response": map[string]any{"result": notedText(m.Text, dropped)}}
	if !strings.HasPrefix(m.ToolCallID, geminiMintedPrefix) && m.ToolCallID != "" {
		resp["id"] = m.ToolCallID
	}
	return append([]map[string]any{{"functionResponse": resp}}, media...)
}

// geminiMedia returns an inlineData part for each image or audio clip Gemini
// takes, and the parts it doesn't.
func geminiMedia(parts []agent.Part) (media []map[string]any, dropped []agent.Part) {
	for _, part := range parts {
		if geminiMediaType(part) {
			media = append(media, map[string]any{"inlineData": map[string]any{"mimeType": part.MimeType, "data": part.Data}})
		} else {
			dropped = append(dropped, part)
		}
	}
	return media, dropped
}

// geminiMediaType reports whether Gemini takes part as inline data: png,
// jpeg, webp, heic or heif images, and wav, mp3, aiff, aac, ogg or flac
// audio.
func geminiMediaType(part agent.Part) bool {
	mime := strings.ToLower(part.MimeType)
	switch part.Type {
	case agent.PartImage:
		return slices.Contains([]string{"image/png", "image/jpeg", "image/webp", "image/heic", "image/heif"}, mime)
	case agent.PartAudio:
		return slices.Contains([]string{"audio/wav", "audio/x-wav", "audio/wave", "audio/mp3", "audio/mpeg", "audio/aiff", "audio/aac", "audio/ogg", "audio/flac"}, mime)
	}
	return false
}

// geminiToolConfig renders the functionCallingConfig for a tool choice, or
// nil for the provider default.
func geminiToolConfig(tc agent.ToolChoice, realToSafe map[string]string) map[string]any {
	cfg := map[string]any{}
	switch tc.Mode {
	case "auto":
		cfg["mode"] = "AUTO"
	case "required":
		cfg["mode"] = "ANY"
	case "none":
		cfg["mode"] = "NONE"
	case "function":
		cfg["mode"] = "ANY"
		cfg["allowedFunctionNames"] = []string{safeToolName(realToSafe, tc.Name)}
	default:
		return nil
	}
	return map[string]any{"functionCallingConfig": cfg}
}

func cmpOr(a, b int) int {
	if a > 0 {
		return a
	}
	return b
}

func cmpOrString(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// geminiKeywords are the schema keywords a functionDeclaration's parameters
// take. Gemini reads parameters as an OpenAPI 3.0 schema subset, and answers
// 400 to most other JSON Schema keywords.
var geminiKeywords = []string{
	"type", "format", "title", "description", "nullable", "enum", "items",
	"properties", "required", "minItems", "maxItems", "minProperties",
	"maxProperties", "minLength", "maxLength", "pattern", "minimum", "maximum",
	"anyOf", "propertyOrdering", "default", "example",
}

// geminiParameters converts a tool's input schema to the subset Gemini
// takes, or nil for a tool that takes no arguments. Gemini refuses an object
// parameter with no properties, so such a tool declares none.
func geminiParameters(schema any) map[string]any {
	var root map[string]any
	switch s := schema.(type) {
	case map[string]any:
		root = s
	case json.RawMessage:
		_ = json.Unmarshal(s, &root)
	case []byte:
		_ = json.Unmarshal(s, &root)
	default:
		if schema == nil {
			return nil
		}
		raw, err := json.Marshal(schema)
		if err != nil || json.Unmarshal(raw, &root) != nil {
			return nil
		}
	}
	if root == nil {
		return nil
	}
	out, _ := geminiSchema(root, root, 0).(map[string]any)
	if props, _ := out["properties"].(map[string]any); len(props) == 0 {
		return nil
	}
	return out
}

// geminiSchema keeps the keywords in geminiKeywords and drops the rest. A
// local $ref is replaced by the definition it points at, since Gemini
// resolves no references. A type list such as ["string","null"] becomes the
// first type plus nullable, oneOf becomes anyOf, and a const becomes a
// one-value enum. A dropped keyword loosens the declaration, and the tool
// still checks its own arguments.
func geminiSchema(v, root any, depth int) any {
	switch x := v.(type) {
	case map[string]any:
		if ref, ok := x["$ref"].(string); ok {
			if depth > 16 {
				return map[string]any{"type": "object"}
			}
			if def := resolveLocalRef(root, ref); def != nil {
				return geminiSchema(def, root, depth+1)
			}
		}
		out := make(map[string]any, len(x))
		for k, e := range x {
			switch k {
			case "properties":
				if m, ok := e.(map[string]any); ok {
					sub := make(map[string]any, len(m))
					for name, s := range m {
						sub[name] = geminiSchema(s, root, depth)
					}
					out[k] = sub
				}
			case "items":
				out[k] = geminiSchema(e, root, depth)
			case "anyOf", "oneOf":
				if list, ok := e.([]any); ok {
					sub := make([]any, len(list))
					for i, s := range list {
						sub[i] = geminiSchema(s, root, depth)
					}
					out["anyOf"] = sub
				}
			case "type":
				if list, ok := e.([]any); ok {
					for _, t := range list {
						if t == "null" {
							out["nullable"] = true
						} else if _, set := out["type"]; !set {
							out["type"] = t
						}
					}
				} else {
					out[k] = e
				}
			case "const":
				if s, ok := e.(string); ok {
					out["enum"] = []any{s}
				}
			case "enum":
				// Gemini's enum lists strings, so a numeric enum is dropped.
				if list, ok := e.([]any); ok && allStrings(list) {
					out[k] = list
				}
			default:
				if slices.Contains(geminiKeywords, k) {
					out[k] = e
				}
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = geminiSchema(e, root, depth)
		}
		return out
	}
	return v
}

// resolveLocalRef returns the definition that a "#/$defs/x" or
// "#/definitions/x" reference names in root, or nil.
func resolveLocalRef(root any, ref string) any {
	path, ok := strings.CutPrefix(ref, "#/")
	if !ok {
		return nil
	}
	cur := root
	for _, seg := range strings.Split(path, "/") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[strings.ReplaceAll(strings.ReplaceAll(seg, "~1", "/"), "~0", "~")]
	}
	return cur
}

func allStrings(list []any) bool {
	for _, e := range list {
		if _, ok := e.(string); !ok {
			return false
		}
	}
	return true
}

type geminiPart struct {
	Text             string `json:"text"`
	Thought          bool   `json:"thought"`
	ThoughtSignature string `json:"thoughtSignature"`
	FunctionCall     *struct {
		ID   string          `json:"id"`
		Name string          `json:"name"`
		Args json.RawMessage `json:"args"`
	} `json:"functionCall"`
}

type geminiResponse struct {
	Candidates []struct {
		Content struct {
			Parts []geminiPart `json:"parts"`
		} `json:"content"`
		FinishReason string `json:"finishReason"`
	} `json:"candidates"`
	PromptFeedback *struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
	UsageMetadata *geminiUsage `json:"usageMetadata"`
	Error         streamError  `json:"error"`
}

// parts returns the first candidate's parts. The provider asks for one
// candidate.
func (r *geminiResponse) parts() []geminiPart {
	if len(r.Candidates) == 0 {
		return nil
	}
	return r.Candidates[0].Content.Parts
}

// finishReason maps Gemini's finish reason to the names the OpenAI wire
// uses, so the Runner and the surfaces read one vocabulary. STOP with a
// function call is "tool_calls". A prompt that Gemini blocked has no
// candidate, and it reads as "content_filter".
func (r *geminiResponse) finishReason(sawCall bool) string {
	reason := ""
	if len(r.Candidates) > 0 {
		reason = r.Candidates[0].FinishReason
	} else if r.PromptFeedback != nil && r.PromptFeedback.BlockReason != "" {
		reason = "SAFETY"
	}
	return geminiFinish(reason, sawCall)
}

func geminiFinish(reason string, sawCall bool) string {
	switch reason {
	case "":
		return ""
	case "STOP":
		if sawCall {
			return "tool_calls"
		}
		return "stop"
	case "MAX_TOKENS":
		return "length"
	case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "IMAGE_SAFETY", "LANGUAGE":
		return "content_filter"
	}
	return strings.ToLower(reason)
}

type geminiUsage struct {
	PromptTokenCount        int `json:"promptTokenCount"`
	CandidatesTokenCount    int `json:"candidatesTokenCount"`
	ThoughtsTokenCount      int `json:"thoughtsTokenCount"`
	CachedContentTokenCount int `json:"cachedContentTokenCount"`
	ToolUsePromptTokenCount int `json:"toolUsePromptTokenCount"`
}

// usage maps Gemini's counts onto agent.Usage. Gemini counts thinking apart
// from the reply, so OutputTokens adds it back and ReasoningTokens holds it.
func (u *geminiUsage) usage() *agent.Usage {
	return &agent.Usage{
		InputTokens:       u.PromptTokenCount + u.ToolUsePromptTokenCount,
		OutputTokens:      u.CandidatesTokenCount + u.ThoughtsTokenCount,
		CachedInputTokens: u.CachedContentTokenCount,
		ReasoningTokens:   u.ThoughtsTokenCount,
	}
}

// geminiStream adapts streamGenerateContent's SSE body to the Stream
// interface. Every event is a whole response chunk, and usage can come on
// several of them, so the stream holds the latest and sends it once, after
// the finish.
type geminiStream struct {
	sseStream
	p        *Gemini
	nameMap  map[string]string
	next     int
	sawCall  bool
	finished bool
	usage    *agent.Usage
	sent     bool
}

func (s *geminiStream) decode(payload string) ([]agent.Delta, bool, error) {
	var chunk geminiResponse
	if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
		return nil, false, fmt.Errorf("agent: bad SSE event: %w", err)
	}
	if chunk.Error.sent {
		return nil, false, chunk.Error.err()
	}
	var out []agent.Delta
	for _, part := range chunk.parts() {
		switch {
		case part.FunctionCall != nil:
			call := s.p.toolCall(part, s.nameMap)
			out = append(out,
				agent.Delta{Kind: agent.DeltaToolCallStart, Index: s.next, ToolCallID: call.ID, ToolName: call.Name},
				agent.Delta{Kind: agent.DeltaToolCallArgs, Index: s.next, Text: string(call.Args.Raw())})
			s.next++
			s.sawCall = true
		case part.Text == "":
		case part.Thought:
			out = append(out, agent.Delta{Kind: agent.DeltaReasoning, Text: part.Text})
		default:
			out = append(out, agent.Delta{Kind: agent.DeltaText, Text: part.Text})
		}
	}
	if chunk.UsageMetadata != nil {
		s.usage = chunk.UsageMetadata.usage()
	}
	if reason := chunk.finishReason(s.sawCall); reason != "" && !s.finished {
		s.finished = true
		out = append(out, agent.Delta{Kind: agent.DeltaFinish, FinishReason: reason})
	}
	if s.finished && s.usage != nil && !s.sent {
		s.sent = true
		out = append(out, agent.Delta{Kind: agent.DeltaUsage, Usage: s.usage})
	}
	return out, false, nil
}
