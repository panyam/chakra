package provider

import (
	"fmt"
	"net/http"
	"time"

	agent "github.com/panyam/chakra"
)

// LlamaCppConfig configures a provider for llama.cpp's llama-server. Every
// field is optional.
type LlamaCppConfig struct {
	// BaseURL is the server's OpenAI-compatible API root, including /v1.
	// Empty means DefaultLlamaCppBaseURL.
	BaseURL string

	// Model is sent as the request's model. Empty means "llama.cpp". A
	// llama-server serving one model ignores the name, but chakra always
	// sends one. A server routing between several models reads it.
	Model string

	// APIKey, when set, is sent as a Bearer token, for a server started
	// with --api-key.
	APIKey string

	// HTTPClient overrides the client NewLlamaCpp makes. That client opens
	// a new connection for every request. llama-server can close a
	// kept-alive connection just as the next request goes out on it, and
	// the request then fails with a plain EOF (#537). A request takes
	// seconds, and a new connection to a local server costs well under a
	// millisecond. A client set here is used as it is.
	HTTPClient *http.Client

	// IdleTimeout is how long to wait for the next byte of a reply, as in
	// IdleTimeoutClient. Zero sets no limit, because a local model can read a
	// long prompt for minutes before its first token. Ignored when HTTPClient
	// is set.
	IdleTimeout time.Duration

	// MaxTokens caps each reply's length when a request sets no cap. 0 means
	// DefaultLocalMaxTokens. A negative value sends none, and llama-server
	// then generates until the context is full.
	MaxTokens int

	// Thinking, when set, switches the model's built-in thinking on or off
	// for every request, through the chat template's enable_thinking. Qwen3
	// thinks by default, and false makes it answer straight away, as a
	// model with no thinking would (#385). Nil sends nothing, and the
	// template's default holds. A template without the variable ignores it.
	Thinking *bool

	// NoImages and Audio are OpenAIConfig's (#489). Set NoImages for a
	// model that can't read images, and Audio for one that reads wav or mp3.
	NoImages bool
	Audio    bool
}

// DefaultLocalMaxTokens is the reply cap the llama.cpp and Ollama presets
// send when neither the config nor the request sets one. Both servers
// otherwise generate until the context is full. Qwen2.5-Coder 32B on
// Declaire's bench wrote one reply past 6,600 tokens at about 4 tokens a
// second, and the run stalled on it for half an hour. The cap matches
// AnthropicConfig's default.
const DefaultLocalMaxTokens = 4096

// localMaxTokens is the cap a local preset sends for n.
func localMaxTokens(n int) int {
	switch {
	case n == 0:
		return DefaultLocalMaxTokens
	case n < 0:
		return 0
	}
	return n
}

// DefaultLlamaCppBaseURL is llama-server's default address.
const DefaultLlamaCppBaseURL = "http://localhost:8080/v1"

// NewLlamaCpp returns an OpenAI set up for llama-server
// (#180). It uses guided decoding in the llama.cpp dialect, so a grammar or a
// JSON schema constrains the reply. It also sends "cache_prompt": true. Then
// llama-server processes a prompt prefix shared across requests once, and the
// prefix's tokens come back as Usage.CachedInputTokens. Seeds are sent as
// given, and so is every SamplingPenalties field, DRY included (#276).
//
// It reads tool calls a model writes as text (OpenAIConfig.TextToolCalls),
// since llama-server parses some models' tool calls and not others',
// Qwen2.5-Coder's among the second.
//
// A reply is capped at MaxTokens, DefaultLocalMaxTokens unless set, when the
// request sets no cap of its own.
//
// The caller sets Temperature. A request with none leaves llama-server
// sampling at its own default, 0.8. A caller wanting greedy, repeatable
// decoding sets 0.
func NewLlamaCpp(cfg LlamaCppConfig) (*OpenAI, error) {
	if cfg.BaseURL == "" {
		cfg.BaseURL = DefaultLlamaCppBaseURL
	}
	if cfg.Model == "" {
		cfg.Model = "llama.cpp"
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = localClient(&http.Client{Transport: noKeepAlive()}, cfg.IdleTimeout)
	}
	return NewOpenAI(OpenAIConfig{
		NoImages:      cfg.NoImages,
		Audio:         cfg.Audio,
		BaseURL:       cfg.BaseURL,
		Model:         cfg.Model,
		APIKey:        cfg.APIKey,
		HTTPClient:    cfg.HTTPClient,
		GuidedDialect: GuidedDialectLlamaCpp,
		Penalties:     []string{agent.PenaltyRepeat, agent.PenaltyFrequency, agent.PenaltyPresence, agent.PenaltyDRY},
		ExtraBody:     llamaCppBody(cfg.Thinking),
		TextToolCalls: true,
		MaxTokens:     localMaxTokens(cfg.MaxTokens),
	})
}

// OllamaConfig configures a provider for Ollama's OpenAI-compatible API.
type OllamaConfig struct {
	// BaseURL is Ollama's OpenAI-compatible API root, including /v1. Empty
	// means DefaultOllamaBaseURL.
	BaseURL string

	// Model names the pulled model to run, e.g. "qwen2.5-coder:7b".
	// Required, since Ollama serves many.
	Model string

	// APIKey, when set, is sent as a Bearer token, for an Ollama behind an
	// authenticating proxy.
	APIKey string

	// HTTPClient overrides the preset's client, which has no time limit.
	HTTPClient *http.Client

	// IdleTimeout is how long to wait for the next byte of a reply, as in
	// IdleTimeoutClient. Zero sets no limit, because a local model can read a
	// long prompt for minutes before its first token. Ignored when HTTPClient
	// is set.
	IdleTimeout time.Duration

	// MaxTokens caps each reply's length when a request sets no cap, as in
	// LlamaCppConfig: 0 means DefaultLocalMaxTokens, and a negative value
	// sends none.
	MaxTokens int

	// NoImages and Audio are OpenAIConfig's (#489). Set NoImages for a
	// model that can't read images, and Audio for one that reads wav or mp3.
	NoImages bool
	Audio    bool
}

// DefaultOllamaBaseURL is Ollama's default address.
const DefaultOllamaBaseURL = "http://localhost:11434/v1"

// NewOllama returns an OpenAI for Ollama's /v1 endpoint
// (#180), in the Ollama guided dialect. A GuidedDecoding.JSONSchema holds the
// reply to that schema. The schema is sent as response_format, and Ollama
// decodes under it. Ollama takes no grammar or regex, so a request with either
// is refused with ErrUnsupportedParam before anything is sent. Seeds are sent
// as given. Of the SamplingPenalties, Ollama's /v1 reads Frequency and
// Presence. It ignores repeat_penalty there and has no DRY sampler, so those
// are refused. A reply is capped as NewLlamaCpp caps one.
func NewOllama(cfg OllamaConfig) (*OpenAI, error) {
	if cfg.Model == "" {
		return nil, fmt.Errorf("agent: OllamaConfig requires Model")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = DefaultOllamaBaseURL
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = localClient(http.DefaultClient, cfg.IdleTimeout)
	}
	return NewOpenAI(OpenAIConfig{
		NoImages:      cfg.NoImages,
		Audio:         cfg.Audio,
		BaseURL:       cfg.BaseURL,
		Model:         cfg.Model,
		APIKey:        cfg.APIKey,
		HTTPClient:    cfg.HTTPClient,
		GuidedDialect: GuidedDialectOllama,
		MaxTokens:     localMaxTokens(cfg.MaxTokens),
	})
}

// VLLMConfig configures a provider for vLLM's OpenAI-compatible server, or
// for anything that forwards to one, such as iplane's router (#438).
type VLLMConfig struct {
	// BaseURL is the server's OpenAI-compatible API root, including /v1.
	// Empty means DefaultVLLMBaseURL. Through iplane, it is iplane's
	// address, and the router picks the deployment by Model.
	BaseURL string

	// Model is the served model's name, such as "Qwen/Qwen3-14B". Required,
	// since vLLM refuses a name it doesn't serve and iplane routes by it.
	Model string

	// APIKey, when set, is sent as a Bearer token, for a server started
	// with --api-key or a proxy in front of one.
	APIKey string

	// HTTPClient overrides the preset's client, which has no time limit.
	HTTPClient *http.Client

	// IdleTimeout is how long to wait for the next byte of a reply, as in
	// IdleTimeoutClient. Zero sets no limit, because a local model can read a
	// long prompt for minutes before its first token. Ignored when HTTPClient
	// is set.
	IdleTimeout time.Duration

	// MaxTokens caps each reply's length when a request sets no cap, as in
	// LlamaCppConfig: 0 means DefaultLocalMaxTokens, and a negative value
	// sends none.
	MaxTokens int

	// Thinking, when set, switches the model's built-in thinking on or off
	// through the chat template's enable_thinking, as in LlamaCppConfig.
	Thinking *bool

	// NoImages and Audio are OpenAIConfig's (#489). Set NoImages for a
	// model that can't read images, and Audio for one that reads wav or mp3.
	NoImages bool
	Audio    bool
}

// DefaultVLLMBaseURL is vllm serve's default address.
const DefaultVLLMBaseURL = "http://localhost:8000/v1"

// NewVLLM returns an OpenAI for vLLM (#438). A grammar, regex or JSON
// schema goes out as vLLM's structured_outputs. Seeds and logprobs are sent
// as given. Of the SamplingPenalties, it sends Frequency and Presence. vLLM
// names its repeat penalty repetition_penalty and has no DRY sampler, so a
// request with either is refused with ErrUnsupportedParam. It sends no
// cache_prompt, since vLLM caches shared prefixes on its own. It reads tool
// calls a model writes as text, since vLLM parses them only when started
// with a tool-call parser. A reply is capped as NewLlamaCpp caps one.
func NewVLLM(cfg VLLMConfig) (*OpenAI, error) {
	if cfg.Model == "" {
		return nil, fmt.Errorf("agent: VLLMConfig requires Model")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = DefaultVLLMBaseURL
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = localClient(http.DefaultClient, cfg.IdleTimeout)
	}
	var extra map[string]any
	if cfg.Thinking != nil {
		extra = map[string]any{"chat_template_kwargs": map[string]any{"enable_thinking": *cfg.Thinking}}
	}
	return NewOpenAI(OpenAIConfig{
		NoImages:      cfg.NoImages,
		Audio:         cfg.Audio,
		BaseURL:       cfg.BaseURL,
		Model:         cfg.Model,
		APIKey:        cfg.APIKey,
		HTTPClient:    cfg.HTTPClient,
		GuidedDialect: GuidedDialectVLLM,
		ExtraBody:     extra,
		TextToolCalls: true,
		MaxTokens:     localMaxTokens(cfg.MaxTokens),
	})
}

// llamaCppBody is the fields every llama.cpp request carries: prompt
// caching, and the template's enable_thinking when thinking is set.
func llamaCppBody(thinking *bool) map[string]any {
	body := map[string]any{"cache_prompt": true}
	if thinking != nil {
		body["chat_template_kwargs"] = map[string]any{"enable_thinking": *thinking}
	}
	return body
}

// localClient is base with limit, where zero sets none.
func localClient(base *http.Client, limit time.Duration) *http.Client {
	if limit == 0 {
		return base
	}
	return IdleTimeoutClient(base, limit)
}

// noKeepAlive is http.DefaultTransport's settings, with connection reuse off.
func noKeepAlive() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DisableKeepAlives = true
	return t
}
