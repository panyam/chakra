```mermaid
flowchart LR
  subgraph CTX["Context in"]
    EV[server events] --> INJ[[injection]]
    MEM[memory recall] --> INJ
    TASK[sub-agent task] --> INJ
  end
  subgraph CTL["Control"]
    DOWN["cancel: down"] --> RUN
    UP["signals: up"] --> RUN
    MT["spawn, await, transfer tools"] --> RUN
  end
  INJ --> RUN["Runner.Run<br/>fan out, then join"]
  RUN -.->|events out| SURF[surfaces]
```

| Pattern | Go type | Context | Control |
|---|---|---|---|
| Sub-agent as a tool | `AgentSource` | fresh slice per call | blocks this turn |
| Background sub-agent | `AsyncAgentSource` | result injected later | ack now |
| Same task to N agents | `FanOutSource` | N fresh slices | parallel, joined |
| Model-run agent pool | `AgentPool`, `NewSpawnSource` | fresh slice | spawn, await, cancel |
| Handoff | `Team` | one shared thread | transfer tool |
| Server-advertised agent | `NewServerAgentSource` | fresh slice, scoped tools | blocks this turn |

## Item 1: Compose around the Runner, never inside it

`Run` stays a function of its inputs, so resume, fork and eval work.

| Wrapper | How it wraps `Run` |
|---|---|
| `AgentSource` | runs a child Runner inside one tool call |
| `Team` | loops `RunTurn`, swaps the active Runner |
| `think.Consensus`, `think.Cascade` | loop `RunTurn` several times |
| `RunnerConfig.Interruptible` | the one exception, opt-in |

## Item 2: Send context in through injection

| Context | Arrives as |
|---|---|
| server event | injected `RoleSystem` message |
| memory recall, summary | transient turn-start message |
| sub-agent task | the child's user message |
| handoff | the shared thread a `Team` passes on |

## Item 3: Give a sub-agent only its task

```mermaid
flowchart LR
  P[parent] -->|task arguments| C[child Runner]
  C -->|final answer| P
  C -.->|SubAgentEvent| S[surface]
  C -.->|Signal| P
  M[(parent memory)] -.-x|never| C
```

A child may run elsewhere, so nothing shared crosses (A7).

| Child needs | Do |
|---|---|
| memory | give it its own store and namespace |
| parent context | put it in the task |
| to report progress | `OnEvent` with `SubAgentEvent` |

## Item 4: Pick blocking, async or durable by how long the work lives

| Need | Use | Survives restart |
|---|---|---|
| answer this turn | `AgentSource` | no |
| answer on a later turn | `AsyncAgentSource` | no |
| model can poll or cancel | `AgentPool` tools | no |
| work outlives the process | an MCP task (`ext/tasks`) | yes |

The host injects an `AsyncAgentSource` result as a `subagent.completed` event.

## Item 5: Hand off with a Team when agents share one thread

```mermaid
sequenceDiagram
  participant U as user
  participant T as Team
  participant A as triage
  participant B as billing
  U->>T: turn
  T->>A: RunTurn(history)
  A-->>T: transfer_to_billing
  T->>B: RunTurn(same history)
  B-->>U: answer
  Note over T: billing stays active next turn
```

`HandoffTo` fixes the graph at construction.

## Item 6: Let a child signal up, and let the parent decide

A child calls `signal_parent` and names no sibling.

| Kind | Breaks an interruptible join |
|---|---|
| `escalate` | always |
| `preempt` | only if `PreemptGrant` says yes |
| `custom` | never |

A break cancels the sibling calls. `AbortOnEscalate` ends the parent turn.

## Item 7: Cap the whole tree, not each Runner

| Guard | Bounds |
|---|---|
| `TreeBudget` | steps and tokens across every Runner in the turn |
| `AgentSourceConfig.MaxDepth` | nesting depth |
| `WithAgentCallBudget` | sub-agent calls |
| `MaxSteps`, `MaxHandoffs` | one Runner, one Team |

## Item 8: Mix models by giving each Runner its own Provider

```go
package compose

import agent "github.com/panyam/chakra"

// NewSupervisor runs on a big model and delegates research to a small one.
func NewSupervisor(big, small agent.Provider) (*agent.Runner, error) {
	child, err := agent.NewRunner(agent.RunnerConfig{
		Provider:     small,
		Instructions: "Research the task. Answer in five bullets.",
		Tools:        agent.NewSignalSource(),
	})
	if err != nil {
		return nil, err
	}
	researcher, err := agent.NewAgentSource(agent.AgentSourceConfig{
		Name:        "researcher",
		Description: "Delegate one focused research question.",
		Runner:      child,
	})
	if err != nil {
		return nil, err
	}
	tools := agent.NewMultiSource()
	if err := tools.Add("researcher", researcher); err != nil {
		return nil, err
	}
	return agent.NewRunner(agent.RunnerConfig{
		Provider:     big,
		Instructions: "Plan, delegate research, then answer.",
		Tools:        tools,
		TreeBudget:   agent.TreeBudget{MaxSteps: 40, MaxTokens: 200_000},
		SignalPolicy: agent.AbortOnEscalate,
	})
}
```

Within one agent, switch models with `provider.Failover` or a step route.

## See also

- [Composition design doc](../../../COMPOSITION.md): history, deferred work and the server-agents bridge
- [Hook points](hooks.md): where `Consensus` and `Cascade` sit
