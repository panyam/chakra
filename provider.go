package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/panyam/mcpkit/core"
)

// Role identifies who authored a Message.
type Role string

// Message roles. RoleTool sends a tool result back to the model and must
// set ToolCallID; RoleAssistant messages may hold ToolCalls.
const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
	// RoleSystem puts injected context, such as events and trigger
	// instructions, into the conversation. Providers map it to their native
	// system slot. ProviderRequest.Instructions is the static prompt and
	// is separate. RoleSystem messages live in history and thread across
	// turns like any other message.
	RoleSystem Role = "system"
)

// Message is one conversation entry in provider-neutral form. All fields are
// JSON-tagged so histories can cross a wire unchanged (constraint A2).
type Message struct {
	// ID identifies the message within its run. Empty means it has none.
	// RunStore implementations keep it as given. The Runner gives each
	// message it creates an id built from TurnRequest.TurnID, and the host
	// gives the user message the turn's id, so a surface that streamed a turn
	// keys the stored messages by the ids its events had. Like Timestamp it
	// is session metadata, and providers never send it to the model.
	ID string `json:"id,omitempty"`

	Role Role `json:"role"`

	// Text is the message content. Empty is legal for assistant messages
	// that only carry tool calls.
	Text string `json:"text,omitempty"`

	// ToolCalls holds the calls an assistant message requested.
	ToolCalls []ToolCall `json:"toolCalls,omitempty"`

	// ToolCallID links a RoleTool message to the assistant ToolCall it
	// answers.
	ToolCallID string `json:"toolCallId,omitempty"`

	// Timestamp records when the message was said. Zero means unstamped.
	// On AppendMessages, RunStore implementations stamp zero-Timestamp
	// messages with their own clock and keep a non-zero value the caller
	// set, so a surface can stamp the user message at keypress. Providers
	// never map this field into request bodies. It is session metadata,
	// not model input.
	Timestamp time.Time `json:"timestamp,omitzero"`

	// Parts holds the message's images and audio, in order, beside Text
	// (#489). A RoleTool message gets them from a tool result's image and
	// audio content. A RoleUser message has the ones its caller put there,
	// and no other role's parts are sent. Text still holds all the text, so a
	// reader that wants only text reads Text. A provider sends the parts its
	// wire carries, as Capabilities.Media lists, and sends PartNote for the
	// rest.
	Parts []Part `json:"parts,omitempty"`

	// Interrupted marks an assistant message that somebody cut off in a voice
	// session, most often by speaking (#626). Text then has only the words that
	// were heard, so it can end in the middle of a sentence. Like Timestamp it
	// is session metadata, and providers never send it to the model.
	Interrupted bool `json:"interrupted,omitempty"`
}

// ToolCall is one model-requested tool invocation.
type ToolCall struct {
	// ID is the provider-assigned call identifier, echoed on the RoleTool
	// result message.
	ID string `json:"id"`
	// Name is the tool name as listed to the model.
	Name string `json:"name"`
	// Args is the JSON arguments object. It is a core.RawJSON so readers
	// share one parse, with Bind for typed decode and Raw for display. The
	// wire shape is identical to a raw message.
	Args core.RawJSON `json:"args"`
}

// ProviderRequest is one model call in provider-neutral form.
type ProviderRequest struct {
	// Instructions is the system prompt. Providers map it to their native
	// system slot. It is not a Message, so histories are role-clean.
	Instructions string `json:"instructions,omitempty"`

	// Messages is the conversation so far, oldest first.
	Messages []Message `json:"messages"`

	// Tools lists what the model may call. Nil means no tools offered.
	Tools []core.ToolDef `json:"tools,omitempty"`

	// Temperature overrides the provider default when non-nil. Set it on a
	// turn through RunnerConfig.Generation or TurnRequest.Generation.
	//
	// Not every model supports it, and an unsupported one fails hard.
	// Current Anthropic models reject sampling parameters outright, and so
	// do OpenAI's reasoning models on both OpenAI wires. They answer a
	// temperature with a 400, so leave it nil for those models.
	// CapabilitiesOf(p).Temperature says whether the provider expects its
	// model to take one. The OpenAI, Responses and Anthropic providers in
	// package provider leave out a Temperature when it reports false. That
	// answer comes from their config, not a per-model table. The SDK provider
	// in provider/anthropic refuses the request with ErrUnsupportedParam.
	// Other providers forward the field as given, the vendor's own error is
	// the diagnostic, and ProviderError.Body holds it verbatim.
	Temperature *float64 `json:"temperature,omitempty"`

	// MaxTokens caps the completion length when positive. Set it on a turn
	// through RunnerConfig.Generation or TurnRequest.Generation.
	//
	// AnthropicProvider always sends a max_tokens (the Messages API requires
	// one), defaulting to AnthropicConfig.MaxTokens when this is zero.
	MaxTokens int `json:"maxTokens,omitempty"`

	// ToolChoice biases tool calling for this request. Empty is the
	// provider default ("auto"). Use ToolChoiceRequired to force some
	// tool call, ToolChoiceNone to forbid, or ToolChoiceFunc(name) to
	// force a specific tool. Support varies across OpenAI-compatible
	// servers; a server that ignores it degrades to "auto".
	//
	// To steer a proactive or injected turn toward acting rather than only
	// replying, set RunnerConfig.Selector on the config to narrow the
	// offered set, and set ToolChoice on that turn's
	// TurnRequest.Generation.
	ToolChoice ToolChoice `json:"toolChoice,omitempty"`

	// Seed fixes the sampler's random seed when non-nil, so the same prompt
	// at the same temperature draws the same completion on a server that
	// honors it. Vary it across calls to get distinct drafts of one prompt.
	// Set it on a turn through RunnerConfig.Generation or
	// TurnRequest.Generation.
	//
	// OpenAIProvider sends it as "seed" (OpenAI, llama.cpp, vLLM and Ollama
	// read it; determinism on hosted APIs is best-effort). AnthropicProvider
	// refuses a non-nil Seed with ErrUnsupportedParam, because the Messages
	// API has no seed and a dropped one would quietly make every draft
	// independent.
	Seed *int `json:"seed,omitempty"`

	// Penalties discourage the model from repeating itself, when non-nil.
	// Set them on a turn through RunnerConfig.Generation or
	// TurnRequest.Generation. A provider that can't send a field that is set
	// refuses the request with ErrUnsupportedParam. Full contract on
	// SamplingPenalties.
	Penalties *SamplingPenalties `json:"penalties,omitempty"`

	// Guided constrains decoding token by token when non-nil, so the
	// completion matches a grammar, a regex or a JSON Schema. A server that
	// supports it cannot produce a malformed guided completion.
	// ResponseSchema differs. It only asks for a schema, and only Generate
	// honors it. Stream and Generate both forward Guided.
	//
	// It targets self-hosted inference. OpenAIProvider maps it per
	// OpenAIConfig.GuidedDialect. It refuses it with ErrUnsupportedParam when
	// no dialect is configured or the dialect lacks the requested kind.
	// AnthropicProvider always refuses it. Each server defines what happens
	// when a step that offers tools is also constrained. So Guided is meant
	// for single calls, such as a translator or a classifier, rather than a
	// tool-using turn, and it is not on GenerationParams.
	Guided *GuidedDecoding `json:"guided,omitempty"`

	// ResponseSchema asks Generate for structured output conforming to
	// this JSON Schema when set. Stream ignores it.
	ResponseSchema core.RawJSON `json:"responseSchema,omitempty"`

	// Effort says how hard the model should think on this call, such as
	// EffortLow or EffortHigh (#375). Empty keeps the connection's own
	// setting, such as connection.Config.ReasoningEffort. Set it on a turn
	// through RunnerConfig.Generation or TurnRequest.Generation, or on one
	// step through StepView.Generation.
	//
	// Capabilities.Effort lists the levels a provider sends. A provider
	// refuses any other level with ErrUnsupportedParam before sending, since
	// a dropped effort would change what the loop gets back without saying
	// so. A level means what the vendor says it means. OpenAI, Gemini and
	// Anthropic each define their own low and high.
	Effort string `json:"effort,omitempty"`

	// Logprobs asks for each generated token's log probability when non-nil
	// (#18). The response carries them on ProviderResponse.Logprobs. Set it
	// on a turn through RunnerConfig.Generation or TurnRequest.Generation.
	//
	// A provider that can't return them ignores the request and returns
	// none, and Capabilities.Logprobs says which kind it is. That differs
	// from Seed and Effort, which a provider refuses rather than drops. A
	// dropped seed changes what the model samples without saying so. A
	// dropped logprob request changes only what is reported, and the empty
	// ProviderResponse.Logprobs says so. Many hosted APIs return none,
	// Anthropic among them, so a caller treats them as best-effort.
	Logprobs *LogprobsRequest `json:"logprobs,omitempty"`
}

// LogprobsRequest asks a provider for token log probabilities.
type LogprobsRequest struct {
	// TopK asks for this many most likely alternatives at each position,
	// besides the token chosen. Zero asks for the chosen token's logprob
	// alone. Servers cap it, OpenAI at 20.
	TopK int `json:"topK,omitempty"`
}

// TokenLogprob is one generated token and its natural-log probability.
type TokenLogprob struct {
	// Token is the token's text as the server reports it. A token can hold
	// part of a multi-byte character, and an end-of-turn token is often
	// empty.
	Token string `json:"token"`
	// Logprob is the token's natural-log probability, at most 0.
	Logprob float64 `json:"logprob"`
	// Top holds the most likely alternatives at this position, when
	// LogprobsRequest.TopK asked for them. The chosen token is usually
	// among them.
	Top []TopLogprob `json:"top,omitempty"`
}

// TopLogprob is one alternative a model weighed at a token position.
type TopLogprob struct {
	Token   string  `json:"token"`
	Logprob float64 `json:"logprob"`
}

// The effort levels most providers share. A provider may send others, such
// as Anthropic's "xhigh", and Capabilities.Effort lists what it sends.
const (
	// EffortNone asks the model not to think. Gemini and OpenAI's newer
	// reasoning models read it. Anthropic models differ in how thinking
	// turns off, so provider/anthropic refuses it.
	EffortNone = "none"
	// EffortLow asks for little thinking.
	EffortLow = "low"
	// EffortMedium asks for the vendor's middle setting.
	EffortMedium = "medium"
	// EffortHigh asks for the most thinking most models offer.
	EffortHigh = "high"
)

// GenerationParams hold the model-facing generation knobs for a turn. They
// are the subset of ProviderRequest that says *how* to generate rather than
// *what* to generate from. The Runner copies them onto every ProviderRequest
// that it builds. So they reach the streaming step loop, and they also reach
// the finalizing Generate of a structured-output turn.
//
// Set defaults for every turn on RunnerConfig.Generation and override them for
// one turn on TurnRequest.Generation. Merge is per field, and a zero field
// inherits. For example, a TurnRequest that sets only ToolChoice keeps the
// config's Temperature and MaxTokens. So a turn cannot un-set a config default
// back to the provider's own default. Set the field to the value you want
// instead.
//
// ResponseSchema is deliberately not here. It selects a different turn shape,
// a finalizing Generate call, rather than tuning the calls in a turn. So it
// lives on RunnerConfig.
//
// Support varies by provider. A provider that rejects a parameter fails the
// request rather than ignoring it. See ProviderRequest.Temperature.
type GenerationParams struct {
	// Temperature overrides the provider default when non-nil.
	//
	// Setting it is not universally safe. Current Anthropic models and
	// OpenAI's reasoning models reject it, so a non-nil Temperature can make
	// the request fail, and some providers leave it out. Check
	// CapabilitiesOf(provider).Temperature first. Full contract on
	// ProviderRequest.Temperature.
	Temperature *float64 `json:"temperature,omitempty"`

	// MaxTokens caps the completion length when positive. Zero leaves the
	// decision to the provider, except on AnthropicProvider, whose API
	// requires a cap and which substitutes AnthropicConfig.MaxTokens.
	//
	// Imagine a cap that truncates the completion mid-turn. The call ends
	// with a length-flavored FinishReason and no error. The Runner treats
	// the short completion as the model's answer. So too small a value
	// silently degrades a turn rather than failing it.
	MaxTokens int `json:"maxTokens,omitempty"`

	// ToolChoice biases tool calling. The zero value is the provider
	// default ("auto"). Support varies across OpenAI-compatible servers and
	// one that ignores it degrades to "auto", so forcing a call is a
	// request, not a guarantee. Full contract on ProviderRequest.ToolChoice.
	ToolChoice ToolChoice `json:"toolChoice,omitempty"`

	// Seed fixes the sampler seed when non-nil. A pointer so that an explicit
	// 0 is a seed rather than "unset". Providers without a seed refuse it
	// rather than drop it. Full contract on ProviderRequest.Seed.
	Seed *int `json:"seed,omitempty"`

	// Penalties discourage repetition when non-nil. They merge field by
	// field, so a turn that sets only Presence keeps the config's Repeat.
	// Check CapabilitiesOf(provider).CanPenalize first. Full contract on
	// SamplingPenalties.
	Penalties *SamplingPenalties `json:"penalties,omitempty"`

	// Effort says how hard the model should think. Empty keeps the
	// connection's setting. A step stage that wants more thought on a repair
	// than on a first draft sets it per call through StepView.Generation.
	// Check CapabilitiesOf(provider).Effort first. Full contract on
	// ProviderRequest.Effort.
	Effort string `json:"effort,omitempty"`

	// Logprobs asks for token log probabilities when non-nil. A provider
	// that can't return them returns none. TurnResult.Logprobs carries the
	// last call's. Full contract on ProviderRequest.Logprobs.
	Logprobs *LogprobsRequest `json:"logprobs,omitempty"`
}

// merge returns p overlaid with over: each field of over that is set wins,
// each field that is zero inherits from p. Used to resolve
// TurnRequest.Generation against RunnerConfig.Generation.
func (p GenerationParams) merge(over GenerationParams) GenerationParams {
	out := p
	if over.Temperature != nil {
		out.Temperature = over.Temperature
	}
	if over.MaxTokens != 0 {
		out.MaxTokens = over.MaxTokens
	}
	if !over.ToolChoice.IsZero() {
		out.ToolChoice = over.ToolChoice
	}
	if over.Seed != nil {
		out.Seed = over.Seed
	}
	if over.Effort != "" {
		out.Effort = over.Effort
	}
	if over.Logprobs != nil {
		out.Logprobs = over.Logprobs
	}
	out.Penalties = p.Penalties.merge(over.Penalties)
	return out
}

// applyTo copies the params onto req. Kept as one place so the streaming and
// finalizing request builders cannot drift.
func (p GenerationParams) applyTo(req *ProviderRequest) {
	req.Temperature = p.Temperature
	req.MaxTokens = p.MaxTokens
	req.ToolChoice = p.ToolChoice
	req.Seed = p.Seed
	req.Penalties = p.Penalties
	req.Effort = p.Effort
	req.Logprobs = p.Logprobs
}

// SamplingPenalties discourage a model from repeating itself (#276). Picture
// a small model writing a program under a grammar at temperature 0. It falls
// into a loop, and the grammar keeps every repeat valid, so the reply runs to
// the token limit. A penalty makes each repeat less likely.
//
// Every field is a pointer, so an explicit 0 is a value and nil means the
// server's default. The fields fall into four kinds, and Capabilities.Penalties
// lists the kinds a provider sends. A provider refuses a request that sets a
// field of a kind it can't send, with ErrUnsupportedParam, before anything
// leaves. It never drops one silently.
//
// The names and ranges are llama.cpp's. OpenAI and Ollama's /v1 take
// Frequency and Presence only. Anthropic and the Responses API take none.
type SamplingPenalties struct {
	// Repeat scales down the logits of tokens seen in the last RepeatLastN
	// tokens. 1 is off. llama.cpp sends it as repeat_penalty. Kind
	// PenaltyRepeat.
	Repeat *float64 `json:"repeat,omitempty"`
	// RepeatLastN is how many recent tokens Repeat looks back over. 0 turns
	// the penalty off. Current llama-server answers 400 to a negative value,
	// though older builds read -1 as the whole context. llama.cpp sends it
	// as repeat_last_n. Kind PenaltyRepeat.
	RepeatLastN *int `json:"repeatLastN,omitempty"`
	// Frequency subtracts in proportion to how often a token has appeared.
	// 0 is off. Sent as frequency_penalty. Kind PenaltyFrequency.
	Frequency *float64 `json:"frequency,omitempty"`
	// Presence subtracts once from any token that has appeared. 0 is off.
	// Sent as presence_penalty. Kind PenaltyPresence.
	Presence *float64 `json:"presence,omitempty"`
	// DRYMultiplier turns on the DRY ("don't repeat yourself") sampler,
	// which penalizes a token that would extend a sequence already in the
	// context. 0 is off. Unlike Repeat, DRY leaves single tokens alone, so
	// common words and syntax keep their odds. llama.cpp sends it as
	// dry_multiplier. Kind PenaltyDRY.
	DRYMultiplier *float64 `json:"dryMultiplier,omitempty"`
	// DRYBase is how fast DRY's penalty grows with the repeated sequence's
	// length. llama.cpp sends it as dry_base. Kind PenaltyDRY.
	DRYBase *float64 `json:"dryBase,omitempty"`
	// DRYAllowedLength is the longest repeat DRY lets through unpenalized.
	// llama.cpp sends it as dry_allowed_length. Kind PenaltyDRY.
	DRYAllowedLength *int `json:"dryAllowedLength,omitempty"`
}

// The kinds of SamplingPenalties, as Capabilities.Penalties lists them.
const (
	PenaltyRepeat    = "repeat"
	PenaltyFrequency = "frequency"
	PenaltyPresence  = "presence"
	PenaltyDRY       = "dry"
)

// kinds lists the penalty kinds s sets, in the order of the constants. A nil
// s sets none.
func (s *SamplingPenalties) kinds() []string {
	if s == nil {
		return nil
	}
	var out []string
	if s.Repeat != nil || s.RepeatLastN != nil {
		out = append(out, PenaltyRepeat)
	}
	if s.Frequency != nil {
		out = append(out, PenaltyFrequency)
	}
	if s.Presence != nil {
		out = append(out, PenaltyPresence)
	}
	if s.DRYMultiplier != nil || s.DRYBase != nil || s.DRYAllowedLength != nil {
		out = append(out, PenaltyDRY)
	}
	return out
}

// merge returns s overlaid with over, field by field, without changing
// either. It returns nil when both are nil.
func (s *SamplingPenalties) merge(over *SamplingPenalties) *SamplingPenalties {
	if over == nil {
		return s
	}
	if s == nil {
		return over
	}
	out := *s
	pick := func(dst **float64, v *float64) {
		if v != nil {
			*dst = v
		}
	}
	pickInt := func(dst **int, v *int) {
		if v != nil {
			*dst = v
		}
	}
	pick(&out.Repeat, over.Repeat)
	pickInt(&out.RepeatLastN, over.RepeatLastN)
	pick(&out.Frequency, over.Frequency)
	pick(&out.Presence, over.Presence)
	pick(&out.DRYMultiplier, over.DRYMultiplier)
	pick(&out.DRYBase, over.DRYBase)
	pickInt(&out.DRYAllowedLength, over.DRYAllowedLength)
	return &out
}

// RefusePenalties returns ErrUnsupportedParam naming the first kind s sets
// that isn't in sendable, and nil when every kind is. A nil s sets nothing.
// A provider calls it before sending, with the kinds its wire takes and why
// in the message, so it never drops a penalty the caller asked for.
func RefusePenalties(s *SamplingPenalties, sendable []string, why string) error {
	for _, k := range s.kinds() {
		if !slices.Contains(sendable, k) {
			return fmt.Errorf("%w: Penalties %s (%s)", ErrUnsupportedParam, k, why)
		}
	}
	return nil
}

// GuidedDecoding is a decoding constraint. Exactly one field is set; a
// provider refuses an empty or ambiguous one with ErrUnsupportedParam.
//
// Grammar is passed to the server verbatim, in that server's own grammar
// language (GBNF for llama.cpp, xgrammar's EBNF for vLLM). The two overlap
// but are not identical, so a grammar is written for its server.
type GuidedDecoding struct {
	// Grammar is a context-free grammar the completion must match.
	Grammar string `json:"grammar,omitempty"`
	// Regex is a regular expression the completion must match.
	Regex string `json:"regex,omitempty"`
	// JSONSchema is a schema the completion must conform to.
	JSONSchema core.RawJSON `json:"jsonSchema,omitempty"`
}

// ErrUnsupportedParam reports that a provider cannot honor a ProviderRequest
// field, either itself or on the server it is configured for. Providers
// return it before sending anything, wrapped with the field's name. So a
// provider never silently drops a constraint that the caller asked for. Test
// with errors.Is.
var ErrUnsupportedParam = errors.New("agent: provider does not support request parameter")

// ErrReplySilent means a provider gave up on a model call because the server
// sent nothing for too long (#796). The network can drop without closing the
// connection, and the reply then never ends. The error that wraps it says how
// long the silence was. provider.IdleTimeoutClient returns it, and a Provider
// with its own transport can too.
var ErrReplySilent = errors.New("agent: the model sent nothing")

// ErrReplyCut means a reply started and then broke off (#806). Imagine a server
// that restarts halfway through an answer. The error that wraps it holds the
// cause, such as io.ErrUnexpectedEOF. The Runner sends such a call once more.
//
// A Provider returns it only after the server began to answer. A request that
// failed before that, and an error the server sent as its answer, are different
// failures and keep their own errors.
var ErrReplyCut = errors.New("agent: the reply was cut off")

// Kind returns the one constraint kind g sets, one of the Guided* names
// Capabilities.Guided lists. It returns ErrUnsupportedParam when g sets
// none or several, since no provider sends more than one. A provider calls
// it to pick the wire field for g.
func (g *GuidedDecoding) Kind() (string, error) {
	var kinds []string
	if g.Grammar != "" {
		kinds = append(kinds, GuidedGrammar)
	}
	if g.Regex != "" {
		kinds = append(kinds, GuidedRegex)
	}
	if g.JSONSchema.Len() > 0 {
		kinds = append(kinds, GuidedJSONSchema)
	}
	if len(kinds) != 1 {
		return "", fmt.Errorf("%w: Guided needs exactly one of Grammar, Regex or JSONSchema, got %v", ErrUnsupportedParam, kinds)
	}
	return kinds[0], nil
}

// The kinds of GuidedDecoding, as Capabilities.Guided lists them.
const (
	GuidedGrammar    = "grammar"
	GuidedRegex      = "regex"
	GuidedJSONSchema = "jsonSchema"
)

// Capabilities says which loop-visible request parameters a provider can
// send (#180). A caller that holds only a Provider can check it before asking
// for a grammar or a seed, instead of getting ErrUnsupportedParam back. It
// describes what the provider puts on the wire. It does not say whether the
// model behind the provider honors those parameters well.
type Capabilities struct {
	// Guided lists which GuidedDecoding kinds the provider can send, out of
	// GuidedGrammar, GuidedRegex and GuidedJSONSchema.
	Guided []string
	// Seed says ProviderRequest.Seed is sent.
	Seed bool
	// Temperature says ProviderRequest.Temperature is sent and the endpoint
	// is expected to accept it. Acceptance depends on the model as well as
	// the wire. OpenAI's reasoning models and current Anthropic models answer
	// 400 to a temperature, on the same wire where other models take one. So
	// this field is the provider's configured expectation, set through
	// OpenAIConfig.NoTemperature, ResponsesConfig.Temperature or
	// AnthropicConfig.Temperature. It is not a per-model lookup. Those three
	// providers leave a Temperature out when they report false.
	// ProviderRequest.Temperature says what the others do.
	Temperature bool
	// Penalties lists which SamplingPenalties kinds the provider sends, out
	// of PenaltyRepeat, PenaltyFrequency, PenaltyPresence and PenaltyDRY.
	Penalties []string
	// Effort lists the ProviderRequest.Effort levels the provider sends,
	// such as EffortLow and EffortHigh. Empty means it sends none, and it
	// refuses any request that sets one.
	Effort []string
	// Logprobs says the provider asks for ProviderRequest.Logprobs on the
	// wire and returns what the server sends. Whether a given server or
	// model sends any is up to it, so a true here is still best-effort.
	Logprobs bool
	// Media lists the Part types the provider sends, in a user message or a
	// tool result, out of PartImage and PartAudio (#489). It sends PartNote in place of any
	// other part, so the model hears what it didn't get.
	Media []string
}

// RefuseEffort returns ErrUnsupportedParam when e is set and not in
// levels. who names the wire for the message. A provider calls it before
// sending, so it never drops an effort the caller asked for.
func RefuseEffort(e string, levels []string, who string) error {
	if e == "" || slices.Contains(levels, e) {
		return nil
	}
	if len(levels) == 0 {
		return fmt.Errorf("%w: Effort %q (%s sends no effort)", ErrUnsupportedParam, e, who)
	}
	return fmt.Errorf("%w: Effort %q (%s sends %s)", ErrUnsupportedParam, e, who, strings.Join(levels, ", "))
}

// CanPenalize reports whether every kind s sets is in c.Penalties. A nil s
// asks for nothing and is always true.
func (c Capabilities) CanPenalize(s *SamplingPenalties) bool {
	return RefusePenalties(s, c.Penalties, "") == nil
}

// Sendable returns s with only the kinds c.Penalties lists, so a provider
// takes it rather than refusing the call (#318). Imagine a host whose role
// sets DRY and a frequency penalty, and runs on llama.cpp in one place and
// Ollama in another. CanPenalize says false on Ollama, since Ollama takes no
// DRY. Sendable keeps the frequency penalty and drops DRY. Repeat and
// RepeatLastN go together as PenaltyRepeat, and the three DRY fields go
// together as PenaltyDRY. It returns nil when no kind is left, and never
// changes s.
func (c Capabilities) Sendable(s *SamplingPenalties) *SamplingPenalties {
	if s == nil {
		return nil
	}
	out := *s
	takes := func(kind string) bool { return slices.Contains(c.Penalties, kind) }
	if !takes(PenaltyRepeat) {
		out.Repeat, out.RepeatLastN = nil, nil
	}
	if !takes(PenaltyFrequency) {
		out.Frequency = nil
	}
	if !takes(PenaltyPresence) {
		out.Presence = nil
	}
	if !takes(PenaltyDRY) {
		out.DRYMultiplier, out.DRYBase, out.DRYAllowedLength = nil, nil, nil
	}
	if len(out.kinds()) == 0 {
		return nil
	}
	return &out
}

// CanGuide reports whether g, a single constraint, is one of c.Guided. A nil
// g needs nothing and is always true; a g setting none or several kinds is
// false, since every provider refuses it.
func (c Capabilities) CanGuide(g *GuidedDecoding) bool {
	if g == nil {
		return true
	}
	kind, err := g.Kind()
	return err == nil && slices.Contains(c.Guided, kind)
}

// CapabilityReporter is implemented by a Provider that can say what it
// sends. It is separate from Provider so that Provider still has only two
// methods to implement. A wrapper that delegates to another provider
// implements it by asking the provider it wraps.
type CapabilityReporter interface {
	ProviderCapabilities() Capabilities
}

// CapabilitiesOf asks p what it can send. A provider that doesn't implement
// CapabilityReporter reports nothing, so a caller sends it no grammar or seed.
func CapabilitiesOf(p Provider) Capabilities {
	if r, ok := p.(CapabilityReporter); ok {
		return r.ProviderCapabilities()
	}
	return Capabilities{}
}

// ToolChoice is the request-level tool-calling bias. The zero value ("")
// means the provider default (auto). It marshals to the OpenAI-compatible
// wire form: the bare strings "auto"/"required"/"none", or the
// {type:function, function:{name}} object for a forced tool.
type ToolChoice struct {
	// Mode is "", "auto", "required", "none", or "function".
	Mode string `json:"mode,omitempty"`
	// Name is the forced tool for Mode == "function".
	Name string `json:"name,omitempty"`
}

// ToolChoiceAuto lets the model decide (the default; same as the zero value).
var ToolChoiceAuto = ToolChoice{Mode: "auto"}

// ToolChoiceRequired forces the model to call some tool.
var ToolChoiceRequired = ToolChoice{Mode: "required"}

// ToolChoiceNone forbids tool calls for this request.
var ToolChoiceNone = ToolChoice{Mode: "none"}

// ToolChoiceFunc forces the model to call the named tool.
func ToolChoiceFunc(name string) ToolChoice { return ToolChoice{Mode: "function", Name: name} }

// IsZero reports whether no choice was set (provider default applies).
func (tc ToolChoice) IsZero() bool { return tc.Mode == "" }

// Usage reports token consumption for one model call. TurnResult.Usage is the
// sum across a turn; see its doc for what that total does and does not cover.
//
// The provider reported both counts. mcpkit did not measure them. When a
// provider reports no usage, the result is a nil *Usage rather than a zero
// one, so the caller can tell "not reported" from "reported as zero". The
// Runner treats a missing report as zero when summing. So when a provider
// under-reports, the total is an undercount rather than an error.
type Usage struct {
	// InputTokens is the whole prompt side of the call. It counts
	// instructions, history, and tool definitions as the provider counted
	// them. It includes any part that a prompt cache served or wrote.
	// OpenAI-wire servers already count it that way. Anthropic reports cache
	// reads and writes separately, and AnthropicProvider adds them back in.
	// So the figure means the same thing on every provider.
	InputTokens int `json:"inputTokens"`

	// OutputTokens is the completion side, including tokens spent on tool
	// calls and on reasoning the provider billed for, even when that
	// reasoning never reached Delta.Text.
	OutputTokens int `json:"outputTokens"`

	// CachedInputTokens counts the part of InputTokens that the provider's
	// prompt cache served, so it never exceeds InputTokens. Zero means the
	// cache served nothing or the provider didn't say, and the two can't be
	// told apart. OpenAIProvider reads usage.prompt_tokens_details.cached_tokens,
	// which OpenAI and current llama.cpp send. It falls back to llama.cpp's
	// timings.cache_n. AnthropicProvider reads cache_read_input_tokens, and
	// provider.Gemini reads cachedContentTokenCount. The
	// server or the caller decides whether to use a cache at all. For
	// llama.cpp, the caller sets cache_prompt through OpenAIConfig.ExtraBody.
	// This field only reports what happened.
	CachedInputTokens int `json:"cachedInputTokens,omitempty"`

	// ReasoningTokens counts the part of OutputTokens the model spent
	// thinking before it answered, so it never exceeds OutputTokens. Zero
	// means the model didn't think or the provider didn't say, and the two
	// can't be told apart. OpenAIProvider reads
	// usage.completion_tokens_details.reasoning_tokens. llama.cpp sends no
	// count, so when a stream carried reasoning and the server sent none,
	// OpenAIProvider counts the reasoning chunks, one token each, as
	// llama.cpp streams them. A non-streaming call to llama.cpp reports zero.
	// Gemini's OpenAI endpoint leaves thinking out of completion_tokens and
	// counts it only in total_tokens, so OpenAIProvider takes the gap as
	// reasoning and adds it to OutputTokens too.
	// ResponsesProvider reads usage.output_tokens_details.reasoning_tokens.
	// Anthropic bills thinking inside output_tokens and sends no separate
	// figure, so AnthropicProvider reports zero. provider.Gemini reads
	// thoughtsTokenCount, which Gemini counts apart from the reply, and adds
	// it to OutputTokens too.
	ReasoningTokens int `json:"reasoningTokens,omitempty"`
}

// Add returns u with every count in o added to it. Sum usage with Add
// rather than field by field, so a new count reaches every total.
func (u Usage) Add(o Usage) Usage {
	return Usage{
		InputTokens:       u.InputTokens + o.InputTokens,
		OutputTokens:      u.OutputTokens + o.OutputTokens,
		CachedInputTokens: u.CachedInputTokens + o.CachedInputTokens,
		ReasoningTokens:   u.ReasoningTokens + o.ReasoningTokens,
	}
}

// Sub returns u with every count in o taken from it. It gives the usage
// between two running totals, such as what one call added to a turn.
func (u Usage) Sub(o Usage) Usage {
	return Usage{
		InputTokens:       u.InputTokens - o.InputTokens,
		OutputTokens:      u.OutputTokens - o.OutputTokens,
		CachedInputTokens: u.CachedInputTokens - o.CachedInputTokens,
		ReasoningTokens:   u.ReasoningTokens - o.ReasoningTokens,
	}
}

// DeltaKind discriminates Delta payloads.
type DeltaKind string

// Delta kinds. A tool call streams as one DeltaToolCallStart with ID and
// Name, followed by any number of DeltaToolCallArgs fragments for the same
// Index. There is no explicit end marker. The next start or the finish delta
// closes the call. Fold the stream with DeltaAccumulator.
const (
	DeltaText          DeltaKind = "text"
	DeltaReasoning     DeltaKind = "reasoning"
	DeltaToolCallStart DeltaKind = "tool-call-start"
	DeltaToolCallArgs  DeltaKind = "tool-call-args"
	DeltaFinish        DeltaKind = "finish"
	DeltaUsage         DeltaKind = "usage"
	DeltaLogprobs      DeltaKind = "logprobs"
)

// Delta is one streamed increment of a model response. Wire-serializable by
// design (constraint A2): surfaces may forward deltas verbatim.
type Delta struct {
	Kind DeltaKind `json:"kind"`

	// Text carries the fragment for DeltaText, DeltaReasoning, and
	// DeltaToolCallArgs.
	Text string `json:"text,omitempty"`

	// Index is the tool-call slot for DeltaToolCallStart and
	// DeltaToolCallArgs; parallel calls interleave on distinct indexes.
	Index int `json:"index,omitempty"`

	// ToolCallID and ToolName are set on DeltaToolCallStart.
	ToolCallID string `json:"toolCallId,omitempty"`
	ToolName   string `json:"toolName,omitempty"`

	// FinishReason is set on DeltaFinish ("stop", "tool_calls", ...,
	// provider vocabulary passed through).
	FinishReason string `json:"finishReason,omitempty"`

	// Usage is set on DeltaUsage.
	Usage *Usage `json:"usage,omitempty"`

	// Logprobs is set on DeltaLogprobs. It holds the reply's next tokens, in
	// order. A provider sends it with the DeltaText that carried them, and a
	// wrapper that holds text back may deliver it before that text.
	Logprobs []TokenLogprob `json:"logprobs,omitempty"`
}

// Stream delivers Deltas for one model call. Recv returns io.EOF after the
// final delta. Close releases the underlying connection and is safe to call
// at any point, including concurrently with Recv (which then returns an
// error). Streams are single-consumer.
type Stream interface {
	Recv() (Delta, error)
	Close() error
}

// ProviderResponse is a completed model call. It is either the fold of a
// delta stream or the direct result of Generate. One response is one call,
// never a whole turn. The Runner makes as many calls as the step loop needs.
type ProviderResponse struct {
	// Text is the assistant's message content. A call that only requested
	// tools produces no text, so empty Text is normal and not an error.
	Text string `json:"text,omitempty"`

	// Reasoning is provider-exposed reasoning text, folded from
	// DeltaReasoning. Most providers expose none, and for them it is empty.
	// This is plain text for display. It never holds provider-opaque state
	// such as signed thinking blocks. Constraint A9 keeps that state off the
	// neutral types entirely.
	Reasoning string `json:"reasoning,omitempty"`

	// ToolCalls holds each call that the model requested, in the order that
	// the provider emitted them. Parallel calls all appear here. The Runner
	// dispatches them and feeds one RoleTool message back per call.
	ToolCalls []ToolCall `json:"toolCalls,omitempty"`

	// FinishReason is the provider's own vocabulary passed through
	// unmapped ("stop", "tool_calls", "length", and whatever else a given
	// provider emits). Compare against it only for a specific provider, and
	// branch on len(ToolCalls) rather than on this string when deciding
	// whether the loop should continue.
	FinishReason string `json:"finishReason,omitempty"`

	// Usage is what the provider reported for this call, or nil when it
	// reported nothing. Nil is distinct from a zero Usage.
	Usage *Usage `json:"usage,omitempty"`

	// Logprobs holds a log probability for each token of Text, in order,
	// when the request asked for them and the provider returned them. It
	// is empty otherwise. See ProviderRequest.Logprobs.
	Logprobs []TokenLogprob `json:"logprobs,omitempty"`
}

// Provider is the LLM seam. Implementations must be safe for concurrent use;
// each Stream call is an independent model invocation.
type Provider interface {
	// Stream runs one model call and delivers the response incrementally.
	Stream(ctx context.Context, req ProviderRequest) (Stream, error)

	// Generate runs one model call to completion. When
	// req.ResponseSchema is set, implementations request structured
	// output conforming to it and return the JSON document in Text.
	Generate(ctx context.Context, req ProviderRequest) (*ProviderResponse, error)
}

// DeltaAccumulator folds a delta stream into a ProviderResponse. Zero value is
// ready to use. Not safe for concurrent use.
type DeltaAccumulator struct {
	resp    ProviderResponse
	text    strings.Builder
	reason  strings.Builder
	argBufs map[int]*strings.Builder
	calls   map[int]*ToolCall
	order   []int
}

// Add folds one delta.
func (a *DeltaAccumulator) Add(d Delta) {
	switch d.Kind {
	case DeltaText:
		a.text.WriteString(d.Text)
	case DeltaReasoning:
		a.reason.WriteString(d.Text)
	case DeltaToolCallStart:
		if a.calls == nil {
			a.calls = make(map[int]*ToolCall)
			a.argBufs = make(map[int]*strings.Builder)
		}
		a.calls[d.Index] = &ToolCall{ID: d.ToolCallID, Name: d.ToolName}
		a.argBufs[d.Index] = &strings.Builder{}
		a.order = append(a.order, d.Index)
		if d.Text != "" {
			a.argBufs[d.Index].WriteString(d.Text)
		}
	case DeltaToolCallArgs:
		if buf, ok := a.argBufs[d.Index]; ok {
			buf.WriteString(d.Text)
		}
	case DeltaFinish:
		a.resp.FinishReason = d.FinishReason
	case DeltaUsage:
		a.resp.Usage = d.Usage
	case DeltaLogprobs:
		a.resp.Logprobs = append(a.resp.Logprobs, d.Logprobs...)
	}
}

// invalidArgsKey holds the verbatim text of tool arguments that were not a
// JSON object, so a persisted run or a Watch stream still shows what the model
// sent.
const invalidArgsKey = "__invalid_arguments"

// ToolCallArgsFromJSON turns provider tool-argument text into ToolCall.Args.
// The session store, the Watch stream and the next provider request all
// re-encode Args, and core.RawJSON refuses to encode invalid JSON, so Args has
// to be valid whatever the model sent (issue 104).
//
// A JSON object passes through unchanged and empty text becomes {}. Anything
// else becomes {"__invalid_arguments": "<verbatim text>"}, which callTool
// reports back to the model as an error.
func ToolCallArgsFromJSON(raw json.RawMessage) core.RawJSON {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return core.NewRawJSON(json.RawMessage("{}"))
	}
	if json.Valid(trimmed) && trimmed[0] == '{' {
		return core.NewRawJSON(trimmed)
	}
	wrapped, err := json.Marshal(map[string]any{invalidArgsKey: string(raw)})
	if err != nil {
		// json.Marshal of a string cannot fail; keep the wire safe anyway.
		return core.NewRawJSON(json.RawMessage("{}"))
	}
	return core.NewRawJSON(wrapped)
}

// decodeToolArgs binds a call's Args into the map that ToolSource.Call
// receives. ToolCallArgsFromJSON may have repaired the object, and then it
// holds the invalid original. In that case the error names what the model got
// wrong, instead of only saying that the bytes do not parse.
func decodeToolArgs(raw core.RawJSON) (map[string]any, error) {
	args := map[string]any{}
	if raw.Len() == 0 {
		return args, nil
	}
	if err := raw.Bind(&args); err != nil {
		return nil, fmt.Errorf("expected a JSON object: %w", err)
	}
	if bad, ok := args[invalidArgsKey].(string); ok {
		return nil, fmt.Errorf("the model emitted arguments that are not valid JSON: %q", bad)
	}
	return args, nil
}

// Result returns the folded response. Tool-call argument fragments are
// joined in stream order and passed through ToolCallArgsFromJSON, so Args is
// a JSON object even when the model's arguments were malformed or empty.
func (a *DeltaAccumulator) Result() *ProviderResponse {
	out := a.resp
	out.Text = a.text.String()
	out.Reasoning = a.reason.String()
	for _, idx := range a.order {
		call := *a.calls[idx]
		args := a.argBufs[idx].String()
		if args == "" {
			args = "{}"
		}
		call.Args = ToolCallArgsFromJSON(json.RawMessage(args))
		out.ToolCalls = append(out.ToolCalls, call)
	}
	return &out
}
