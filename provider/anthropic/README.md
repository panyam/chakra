# provider/anthropic

`provider/anthropic` is an `agent.Provider` over Anthropic's official Go SDK. It asks the API to
cache every request. An agent resends the whole conversation on each step, so most of each request
is a prefix the API has already seen, and a cached prefix is billed at a tenth of the input price.

It is a separate module, so only code that imports it depends on the SDK. The root module's
[`provider.NewAnthropic`](../README.md) talks to the Messages API over plain HTTP and sends no
caching settings, because caching is invisible to the agent loop (constraint A9).

Reach for this one when you run Claude for long sessions and the input bill matters, or when you
need the SDK's platforms (the Claude API, Vertex or Bedrock). You build the SDK client, so auth,
retries, timeouts and the base URL are the SDK's options. `Config` sets the model, `MaxTokens`,
and the reasoning settings (`Effort`, `Thinking`).

```bash
go get github.com/panyam/chakra/provider/anthropic
```

## Example

```go
package main

import (
	"context"
	"fmt"
	"log"

	sdk "github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/provider/anthropic"
)

func main() {
	// With no key option, the SDK reads ANTHROPIC_API_KEY or an `ant auth login` profile.
	client := sdk.NewClient(option.WithMaxRetries(3))
	model, err := anthropic.New(&client, anthropic.Config{
		Model:     "claude-sonnet-5-5",
		MaxTokens: 16000,
	})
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
	fmt.Println(result.Text, result.Usage)
}
```

`agentchat` and `agentweb` build every `"type": "anthropic"` connection with this provider, through
`surfaces.ConnectionTypes`. A host of your own gets the same by passing
`host.WithConnectionTypes(surfaces.ConnectionTypes())`.
