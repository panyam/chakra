# chakratest

`chakratest` holds a scripted model and a scripted embedder. Use them in tests, and for a first run
before you pick a real model. Neither needs a key, a server or the network.

- `StubProvider` plays a list of `StubTurn`s in order, one per model call. A turn can carry text,
  tool calls, logprobs, raw deltas or an error. `Requests()` returns every request the provider
  received, so a test can check what the Runner sent the model. A call past the end of the
  script fails, which catches a loop that runs longer than expected.
- `StubEmbedder` turns text into a bag-of-words vector. Texts that share words come out close, so
  a semantic store ranks them in a stable order, with no embedding model.

Reach for it when a test needs the agent loop to run for real (tools dispatched, results fed
back, events emitted) with the model's side fixed. A test of one provider's wire format belongs
with that provider instead, against a recorded server.

## Example

The script asks for one tool call, then answers. The second request shows the tool's result going
back to the model.

```go run
package main

import (
	"context"
	"fmt"
	"log"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
)

func main() {
	tools := agent.NewFuncSource()
	err := tools.AddToolFunc(core.ToolDef{Name: "time", Description: "The current time."},
		func(ctx context.Context, args map[string]any) (*core.ToolResult, error) {
			r := core.TextResult("12:00")
			return &r, nil
		})
	if err != nil {
		log.Fatal(err)
	}

	model := chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "time"}}},
		chakratest.StubTurn{Text: "It is noon."},
	)
	runner, err := agent.NewRunner(agent.RunnerConfig{Provider: model, Tools: tools})
	if err != nil {
		log.Fatal(err)
	}

	result, err := runner.Run(context.Background(),
		[]agent.Message{{Role: agent.RoleUser, Text: "What time is it?"}}, nil)
	if err != nil {
		log.Fatal(err)
	}

	reqs := model.Requests()
	last := reqs[1].Messages[len(reqs[1].Messages)-1]
	fmt.Println(len(reqs), "model calls")          // 2 model calls
	fmt.Println(last.Role, last.Text)              // tool 12:00
	fmt.Println(result.Text)                       // It is noon.
}
```

In a test, replace the prints with assertions. A Runner test that uses two stubs at once, such as
a parent and a sub-agent, should give each its own `StubProvider`. Two runners that pull from one
shared script race for its turns.
