```mermaid
flowchart LR
  subgraph APP["your application"]
    S[surface<br/>CLI, web, desktop]
  end
  S -->|history| R[Runner]
  R -->|events| S
  R <-->|one call| P[Provider]
  R <-->|list, call| T[MultiSource]
  T --> CS[ClientSource] --> MCP[(MCP servers)]
  T --> FS[FuncSource] --> GO[Go funcs]
  MCP -.->|elicitation| E[ElicitationCoordinator] -.-> S
  MCP -.->|events| POL[injection, trigger<br/>policies] -.-> R
```

| Seam | Go type | Built in |
|---|---|---|
| Model | `Provider` | OpenAI-compatible, Anthropic, `chakratest.StubProvider` |
| Turn loop | `Runner` | `Run(ctx, history, emit)` |
| Tools | `ToolSource` | `ClientSource`, `FuncSource`, `MultiSource`, `FilterSource` |
| User questions | `ElicitationUI` | `ElicitationCoordinator` |
| Outside events | injection and trigger policies | none by default |
| Storage | `RunStore`, `BlobStore`, `MemoryStore` | `store/redis`, `store/gorm` |

## Item 1: Keep history in the host, and send every request cold

The Runner holds no conversation. Each turn takes the full history and returns the messages to append.

| Choice | Why |
|---|---|
| chat completions, not Responses | every compatible server speaks it |
| host keeps history | failover needs any endpoint to accept a cold request |
| tools from MCP | the model platform never owns a tool |

```mermaid
sequenceDiagram
  participant H as host
  participant R as Runner
  participant P as Provider
  participant T as ToolSource
  H->>R: Run(history)
  loop until an answer has no tool calls
    R->>P: Stream(request)
    P-->>R: text, tool calls
    R->>T: Call(each tool, in parallel)
    T-->>R: results, in call order
  end
  R-->>H: TurnResult.Messages
```

## Item 2: Send tool failures to the model, not to the caller

| Failure | What happens |
|---|---|
| unknown tool, bad args, transport error | model reads it as text |
| tool result with `IsError` | model reads it as text |
| ctx cancelled, provider failure | turn ends with an error |
| `MaxSteps` hit (default 8, negative for none) | partial `TurnResult` and `ErrMaxSteps` |

```go run
package main

import (
	"context"
	"fmt"
	"log"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
)

func main() {
	model := chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "no_such_tool"}}},
		chakratest.StubTurn{Text: "That tool is missing, so here is my best answer."},
	)
	runner, err := agent.NewRunner(agent.RunnerConfig{Provider: model})
	if err != nil {
		log.Fatal(err)
	}
	history := []agent.Message{{Role: agent.RoleUser, Text: "Look it up."}}
	result, err := runner.Run(context.Background(), history, nil)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(result.Text)
}
```

## Item 3: Narrow tools with FilterSource for safety, and Selector for focus

| Narrower | Scope | A hidden tool is |
|---|---|---|
| `FilterSource` | static, per source | neither listed nor callable |
| `RunnerConfig.Selector` | per step, sees history | still callable |

```go
package design

import (
	"context"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

type City struct {
	Name string `json:"name"`
}

func Tools() (agent.ToolSource, error) {
	local := agent.NewFuncSource()
	err := agent.AddFunc(local, "weather", "weather for a city",
		func(ctx context.Context, in City) (string, error) { return "sunny in " + in.Name, nil })
	if err != nil {
		return nil, err
	}
	all := agent.NewMultiSource()
	if err := all.Add("local", local); err != nil {
		return nil, err
	}
	return agent.NewFilterSource(all, func(d core.ToolDef) bool { return d.Name != "delete_city" }), nil
}
```

Two sources may offer the same name. The model then sees both, as `sourceID_name`.

## Item 4: Keep a Selector a pure function of history and tools

The tool list changes through one channel only:

```mermaid
flowchart LR
  N[tools/list_changed] --> H[client handler] --> I[MultiSource.Invalidate] --> L[next step re-lists]
```

A caching selector keys on the tool list's content, never on time.

## Item 5: Ask the user through ElicitationUI, not through events

Events flow one way. A question needs an answer, so it has its own seam.

```mermaid
sequenceDiagram
  participant A as server A
  participant B as server B
  participant C as ElicitationCoordinator
  participant U as ElicitationUI
  A->>C: request 1
  B->>C: request 2
  C->>U: request 1
  U-->>C: accept
  C->>U: request 2
  U-->>C: decline
```

| Rule | Reason |
|---|---|
| one request at a time, FIFO | parallel calls never stack dialogs |
| decline and cancel are results | only a failure is an error |
| one registration point | stateful, stateless and legacy servers look the same |

## Item 6: Project the wire from the in-process contract

| Surface | Mode |
|---|---|
| CLI | in-process: events plus the elicitation callback |
| Web | wire: events mapped 1:1 onto WebSocket or SSE |
| Desktop | Go shells in-process, webview shells over the wire |

Every event type serializes to JSON with a stable `kind`. The wire layer moves into chakra only after a second application needs it.

## Item 7: Report storage state on the response, not as an error

```go sketch
Method(ctx context.Context, req XRequest) (XResponse, error)
```

| Call | Not found is |
|---|---|
| `LoadRun` on an unknown id | `Found=false` |
| `CreateRun` on an existing id | `Created=false` |
| forget an unknown memory key | `Deleted=false` |

An `error` means the storage layer failed. Each store has its own narrow interface.

## Item 8: Prefix every vendor `_meta` key with `io.github.panyam.mcpkit/`

MCP reserves `io.modelcontextprotocol/` for the spec.

## See also

- [Design doc](../../../DESIGN.md): scope, the reasons behind each seam, and history
- [Hook points](hooks.md): where new behavior goes in a turn
