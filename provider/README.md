# provider

`provider` holds chakra's model providers. All but one implement `agent.Provider`, so the Runner
works the same over any of them. None of them uses a vendor SDK. They speak HTTP and parse the
stream themselves.

| Constructor | Talks to |
|---|---|
| `NewOpenAI` | any OpenAI-compatible `/chat/completions` endpoint: OpenAI, LM Studio, vLLM, and others |
| `NewOllama`, `NewLlamaCpp`, `NewVLLM` | presets of `NewOpenAI` for those servers, with their default URLs and a `MaxTokens` cap |
| `NewResponses` | OpenAI's Responses API, which keeps reasoning across tool steps on the server |
| `NewOpenAIRealtime` | OpenAI's Realtime API, for voice. It implements `agent.Realtime`, for `Runner.RunRealtime`, and not `agent.Provider` |
| `NewAnthropic` | Anthropic's Messages API |
| `NewGemini` | Gemini's own `generateContent` API, or a gateway that serves it (connection type `gemini-native`) |
| `NewFailover` | a primary and a backup provider behind one `agent.Provider` |
| `NewThinking` | wraps a provider whose model writes its reasoning between tags such as `<think>`, and reports that text as reasoning |
| `NewOpenAIEmbedder` | an OpenAI-compatible `/embeddings` endpoint, for semantic memory |
| `NewTEIClassifier` | Hugging Face Text Embeddings Inference's `/predict`, for a classifier model that screens messages. It implements `agent.Classifier` |

Every provider retries a 429 or a 5xx before the error reaches the turn. It waits as long as the
endpoint asks, or backs off when the endpoint does not say. `NewFailover` moves to the backup when
the primary fails before sending anything, and tries the primary again after a cooldown.

A call fails with `agent.ErrReplySilent` when the server sends nothing for ten minutes. Every byte
starts the wait again. The llama.cpp, vLLM and Ollama presets set no limit unless `IdleTimeout` says so.
An `HTTPClient` of your own has no limit either. Wrap it in `IdleTimeoutClient` to get one.

A call fails with `agent.ErrReplyCut` when the connection breaks after the reply began, or when the
reply ends without its finish marker. An OpenAI-compatible server has to send a `finish_reason` or
`[DONE]`. The Runner sends a silent or cut call once more. An error that the server sends partway
isn't retried. It fails the turn with the server's message.

Set `MaxTokens` on every connection. `NewAnthropic` falls back to 4096 without it. A local server
with no cap runs until its context is full. A reply cut off at the cap looks finished, so the turn
carries on with a half-written file or patch.

Gemini is reachable two ways. The `gemini` connection type uses Gemini's OpenAI-compatible endpoint
through `NewOpenAI`. `gemini-native` uses `NewGemini` on Gemini's own wire. A thinking Gemini model
signs each tool call and refuses the next request without the signature. Both providers keep the
signatures by call ID, and send `PlaceholderThoughtSignature` for a call they never saw, such as
one from a resumed session. Not every model streams its thinking: `gemini-3.5-flash-lite` thinks
and sends no thought summaries, and `gemini-3.5-flash` sends them.

`ToolNames` is for a provider built outside this module. It maps MCP tool names, which can hold
characters the model APIs refuse, to safe names and back.

Prompt caching and Anthropic's extended thinking are not in these providers, because the loop
cannot see them. [`provider/anthropic`](anthropic) is a separate module over Anthropic's official
SDK, and it caches every request. It keeps the SDK out of the root module's dependencies.

For tests and a first run, use `chakratest.NewStubProvider`, which plays scripted replies.

## Example

A hosted model as the primary, and a local Ollama model as the backup.

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/provider"
)

func main() {
	hosted, err := provider.NewAnthropic(provider.AnthropicConfig{
		APIKey:    os.Getenv("ANTHROPIC_API_KEY"),
		Model:     "claude-sonnet-5-5",
		MaxTokens: 16000,
	})
	if err != nil {
		log.Fatal(err)
	}
	local, err := provider.NewOllama(provider.OllamaConfig{Model: "qwen3:14b", MaxTokens: 8192})
	if err != nil {
		log.Fatal(err)
	}
	model, err := provider.NewFailover(provider.FailoverConfig{Primary: hosted, Backup: local})
	if err != nil {
		log.Fatal(err)
	}

	runner, err := agent.NewRunner(agent.RunnerConfig{Provider: model})
	if err != nil {
		log.Fatal(err)
	}
	result, err := runner.Run(context.Background(),
		[]agent.Message{{Role: agent.RoleUser, Text: "Name three prime numbers."}}, nil)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(result.Text)
}
```
