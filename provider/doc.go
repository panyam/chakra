// Package provider holds chakra's model providers. Each one implements
// agent.Provider over HTTP with no vendor SDK: OpenAI-compatible chat
// completions (NewOpenAI, and the NewOllama and NewLlamaCpp presets), OpenAI's
// Responses API (NewResponses), Anthropic's Messages API (NewAnthropic), and
// Gemini's generateContent API (NewGemini).
//
// NewOpenAIRealtime is for voice. It implements agent.Realtime over a WebSocket,
// for Runner.RunRealtime.
//
// Every provider retries a 429 or a 5xx, waiting as long as the endpoint asks,
// before the error reaches the turn. NewFailover puts a backup behind a
// primary. NewThinking reports tagged inline reasoning as reasoning. Set
// MaxTokens on every connection, since a reply cut off at a cap looks finished.
//
// Prompt caching is left out, because the loop cannot see it. The separate
// provider/anthropic module caches over Anthropic's SDK.
package provider
