```mermaid
flowchart LR
  U([user message]) --> TS
  TS["① Turn start<br/>once"] --> MC["② Before each model call<br/>every step"]
  MC --> M{{"model<br/>③ While it replies"}}
  M -->|a check stops the reply| MC
  M -->|tool calls| TC["④ Around each tool call<br/>parallel"]
  TC --> MC
  M -->|answer| TE["⑤ Turn end<br/>accept or refuse"]
  TE -->|refuse| MC
  TE -->|accept| D([turn done])
  EV([server events]) -.-> SE["⑥ Signals and events"]
  SE -.->|next turn| TS
  SE -.->|critical| MC
```

| Point | Go type | Typical use |
|---|---|---|
| ① Turn start | `TurnStartHook`, host `ContextStage` | recall, summary, input screening |
| ② Before each model call | `StepStage` | compaction, tool selection, routing |
| ③ While the model replies | `ReplyCheck` | a reply stuck on one phrase |
| ④ Around each tool call | `ToolMiddleware` | rewrite args, policy, approval |
| ⑤ Turn end | `TurnEndHook` | "tests still red", missing artifact |
| ⑥ Signals and events | `SignalPolicy`, injection policy | server events, child agents |

## Choosing a point

Ask in order. The first yes wins.

| Question | Point |
|---|---|
| Does the model decide when? | a tool, not a hook |
| Is it context for the whole turn? | ① `TurnStartHook` |
| Does it change what one call sends? | ② `StepStage` |
| Can the first part of a reply show the rest is no use? | ③ `ReplyCheck` |
| Does it act on one tool call? | ④ `ToolMiddleware` |
| Does it judge whether the turn is done? | ⑤ `TurnEndHook` |
| Does it react to something outside the turn? | ⑥ signal or event policy |

## Item 1: Make it a tool when the model decides when

A hook fires when the code says. A tool fires when the model asks.

| Looks like a hook | Is a tool |
|---|---|
| fork, delegate | sub-agent `ToolSource` |
| call a remote agent | `ext/a2a` |
| read a server resource | `WithResourceTools` |

## Item 2: Pick the lifetime before you write the hook

| Lifetime | `StepScope` | Seen by | Example |
|---|---|---|---|
| Session | `ScopeSession` | every later step and turn | user message, tool results |
| Turn | `ScopeTurn` | rest of this turn | compaction summary, recall |
| Request | `ScopeRequest` | one model call | narrowed tools, budget note |

| Mistake | Silent result |
|---|---|
| view message kept in the record | re-injected next turn, summarized as talk |
| record message kept only in the view | record loses why the model acted |

## Item 3: Do turn-wide work once, at turn start

A `StepStage` repeats its work every step. A `TurnStartHook` runs once.

```go
package hooks

import (
	"context"

	agent "github.com/panyam/chakra"
)

var Recall = agent.TurnStartHook{
	Name: "example.recall",
	Run: func(ctx context.Context, info agent.TurnStartInfo) ([]agent.Message, error) {
		return []agent.Message{{Role: agent.RoleSystem, Text: "User prefers metric units."}}, nil
	},
}
```

## Item 4: Shape one model call with a request-scoped StepStage

A request stage may change one call's messages, tools, provider, grammar or sampling.

```go
package hooks

import (
	"context"

	agent "github.com/panyam/chakra"
)

// ReadOnlyAfterStep5 offers only read-only tools once a turn runs long.
var ReadOnlyAfterStep5 = agent.StepStage{
	Name:  "example.readonly",
	Scope: agent.ScopeRequest,
	Run: func(ctx context.Context, info agent.StepInfo, v agent.StepView) (agent.StepView, error) {
		if info.Step <= 5 {
			return v, nil
		}
		kept := v.Tools[:0:0]
		for _, t := range v.Tools {
			if ro, _ := t.Annotations["readOnlyHint"].(bool); ro {
				kept = append(kept, t)
			}
		}
		v.Tools = kept
		return v, nil
	},
}
```

## Item 5: Put the gate last in the tool chain

```mermaid
flowchart LR
  C([call]) --> S[spotlight] --> X[extension middleware] --> K[critique] --> P[policy gate] --> G[permission gate] --> O[offloading] --> T([tool])
```

| Placement | Why |
|---|---|
| rewrites before the gate | the human approves the arguments that run |
| critique, policy before the gate | a forbidden call never reaches a human |
| offloading after the gate | result readers see the stub |

```go
package hooks

import (
	"context"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

func NoDelete(ctx context.Context, info agent.ToolCallInfo, next agent.ToolCallFunc) (*core.ToolResult, error) {
	if info.Call.Name == "delete_file" {
		return nil, agent.DenyTool("deletes are off in this session")
	}
	return next(ctx, info)
}
```

Middleware runs in parallel, so make it safe for concurrent use. Put a human decision in an `ApprovalClassifier`, not new middleware.

## Item 6: Judge "done" in a TurnEndHook, not in the prompt

```mermaid
sequenceDiagram
  participant R as Runner
  participant M as Model
  participant H as TurnEndHook
  R->>M: step n
  M-->>R: answer, no tool calls
  R->>H: TurnEndInfo
  alt accept
    H-->>R: zero verdict
  else refuse
    H-->>R: Continue: "tests are red"
    R->>M: step n+1, note in record
  end
```

```go
package hooks

import (
	"context"
	"strings"

	agent "github.com/panyam/chakra"
)

func RequireReport(ctx context.Context, info agent.TurnEndInfo) (agent.TurnEndVerdict, error) {
	if !strings.Contains(info.Text, "## Report") {
		return agent.TurnEndVerdict{Continue: "End with a ## Report section."}, nil
	}
	return agent.TurnEndVerdict{}, nil
}
```

Each refusal costs a step, so a hook that never accepts ends in `ErrMaxSteps`.

## Item 7: Hold text back when you can't take it back

A screen can remove text. A voice can't unsay it, so hold the reply until the checks pass it.

| `HoldReply` | Shown | A stopped reply leaves |
|---|---|---|
| `HoldNone` | each piece as it comes | nothing, the screen removes it |
| `HoldSentence` | one sentence at a time | the sentences already out |
| `HoldAll` | the whole reply at once | nothing |

```go
package hooks

import (
	"context"
	"strings"

	agent "github.com/panyam/chakra"
)

// NoFalseApproval stops "your refund is approved" before anyone hears it.
func NoFalseApproval(approved func() bool) agent.ReplyCheck {
	return func(ctx context.Context, r agent.PartialReply) (agent.ReplyVerdict, error) {
		if strings.Contains(r.Ready, "approved") && !approved() {
			return agent.ReplyVerdict{Retry: "Nobody approved this refund yet. Ask for approval first."}, nil
		}
		return agent.ReplyVerdict{}, nil
	}
}

func SpokenAgent(p agent.Provider, approved func() bool) agent.RunnerConfig {
	return agent.RunnerConfig{
		Provider:    p,
		ReplyChecks: []agent.ReplyCheck{NoFalseApproval(approved)},
		HoldReply:   agent.HoldSentence,
	}
}
```

`Ready` is the text about to be shown. It is empty while a sentence is unfinished, so a slow check can skip that call.

## Item 8: Wrap the turn when one run is not enough

No hook sees other runs of a turn. Loop around `Runner.RunTurn`.

| Wrapper | Does |
|---|---|
| `think.Consensus` | runs N times, votes, reports a split |
| `think.Cascade` | runs a cheap tier, escalates when a check fails |

## See also

- [Hook points reference](../../../HOOKS.md): every hook in use today, with tickets
- [Design](../../../DESIGN.md): the Runner loop
