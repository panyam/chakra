```mermaid
flowchart LR
  subgraph code["your code picks the next step"]
    PC[prompt chaining]
    PA[parallelization]
    DS[durable steps]
  end
  subgraph model["the model picks"]
    RT[routing]
    OW[orchestrator-workers]
  end
  EO[evaluator-optimizer] --- C2([a second model picks])
  SU[durable suspend] --- EV([an outside event picks])
```

| Pattern | Built from | Use when |
|---|---|---|
| Prompt chaining | sequential `Runner` turns, a gate between | steps are fixed and ordered |
| Routing | a `Team` with handoff tools | one specialist should own the reply |
| Parallelization | `FanOutSource`, `think.Consensus` | subtasks don't depend on each other |
| Orchestrator-workers | `AgentSource` tools in a `MultiSource` | subtasks appear while working |
| Evaluator-optimizer | a generator and a critic in a loop | quality needs a second opinion |
| Durable suspend | a `RunStore` and a `TriggerPolicy` | the wait outlives the process |
| Durable steps | `durable.Step`, `durable.Await`, `durable.RunGraph` | a crash must not repeat finished work |

Every example runs on `chakratest.NewStubProvider`, with no key. Swap in a provider from the `provider` package to use a real model. The patterns follow Anthropic's [Building Effective Agents](https://www.anthropic.com/engineering/building-effective-agents).

## Item 1: Chain turns when each step needs the last one's answer

```mermaid
flowchart LR
  T([task]) --> O[outliner turn] --> G{gate in Go} -->|pass| W[writer turn] --> A([answer])
  G -->|fail| X([stop early])
```

Each step is one `Runner.Run` on its own runner, with its own instructions, tools and model. Plain Go checks the result between steps.

```go run
package main

import (
	"context"
	"fmt"
	"log"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
)

// ask runs one turn on a runner and returns the answer.
func ask(ctx context.Context, r *agent.Runner, prompt string) string {
	res, err := r.Run(ctx, []agent.Message{{Role: agent.RoleUser, Text: prompt}}, nil)
	if err != nil {
		log.Fatal(err)
	}
	return res.Text
}

func newRunner(instructions string, model agent.Provider) *agent.Runner {
	r, err := agent.NewRunner(agent.RunnerConfig{Provider: model, Instructions: instructions})
	if err != nil {
		log.Fatal(err)
	}
	return r
}

func main() {
	ctx := context.Background()
	outliner := newRunner("Write a three-point outline.", chakratest.NewStubProvider(
		chakratest.StubTurn{Text: "1. Why tests\n2. Table tests\n3. Fuzzing"},
	))
	writer := newRunner("Turn the outline into a paragraph.", chakratest.NewStubProvider(
		chakratest.StubTurn{Text: "Tests catch regressions. Table tests keep cases short, and fuzzing finds the cases you missed."},
	))

	// Step 1, then a gate in plain code, then step 2 on step 1's output.
	outline := ask(ctx, outliner, "A blog post on testing in Go.")
	if strings.Count(outline, "\n")+1 != 3 {
		log.Fatalf("gate: want three points, got:\n%s", outline)
	}
	post := ask(ctx, writer, outline)
	fmt.Println(post)
	// Tests catch regressions. Table tests keep cases short, and fuzzing finds the cases you missed.
}
```

## Item 2: Route with a Team when the model picks the specialist

```mermaid
flowchart LR
  U([request]) --> TR[triage]
  TR -->|transfer_to_billing| BI[billing]
  TR -.->|transfer_to_tech| TE[tech]
  BI --> A([answer])
```

Each member lists who it may hand off to, and the `Team` gives it one `transfer_to_<name>` tool for each. The specialist takes over the same history, and control never returns to triage.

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
	team, err := agent.NewTeam(agent.TeamConfig{
		Start: "triage",
		Members: []agent.TeamMember{
			{
				Name:      "triage",
				HandoffTo: []string{"billing", "tech"},
				Config: agent.RunnerConfig{
					Instructions: "Hand billing questions to billing and everything else to tech.",
					Provider: chakratest.NewStubProvider(
						chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "t1", Name: "transfer_to_billing"}}},
					),
				},
			},
			{
				Name: "billing",
				Config: agent.RunnerConfig{
					Instructions: "You handle refunds and invoices.",
					Provider:     chakratest.NewStubProvider(chakratest.StubTurn{Text: "I've refunded the duplicate charge."}),
				},
			},
			{
				Name: "tech",
				Config: agent.RunnerConfig{
					Instructions: "You handle bugs and outages.",
					Provider:     chakratest.NewStubProvider(),
				},
			},
		},
		OnHandoff: func(from, to string) { fmt.Printf("%s -> %s\n", from, to) },
	})
	if err != nil {
		log.Fatal(err)
	}

	res, err := team.Run(context.Background(), "I was charged twice this month.", nil)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(res.Text)
	// triage -> billing
	// I've refunded the duplicate charge.
}
```

For a fixed set of labels, a classifier turn is cheaper. Set `RunnerConfig.ResponseSchema`, then `switch` on `TurnResult.Structured`.

## Item 3: Fan out when subtasks don't depend on each other

```mermaid
flowchart LR
  L[lead] -->|one tool call| F[FanOutSource]
  F --> S[security]
  F --> P[performance]
  F --> Y[style]
  S & P & Y --> AG[Aggregate] -->|one result| L
```

`FanOutSource` is one tool that runs several sub-agents at once and joins their answers. A failed member comes back with `IsError` set in its `FanOutResult`, and the others still run.

```go run
package main

import (
	"context"
	"fmt"
	"log"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
)

// reviewer is a sub-agent with one scripted answer.
func reviewer(name, focus, answer string) *agent.AgentSource {
	r, err := agent.NewRunner(agent.RunnerConfig{
		Instructions: "Review the change for " + focus + " only.",
		Provider:     chakratest.NewStubProvider(chakratest.StubTurn{Text: answer}),
	})
	if err != nil {
		log.Fatal(err)
	}
	src, err := agent.NewAgentSource(agent.AgentSourceConfig{Name: name, Description: "Reviews " + focus + ".", Runner: r})
	if err != nil {
		log.Fatal(err)
	}
	return src
}

func main() {
	// One tool call runs every reviewer at once. Aggregate joins their answers.
	review, err := agent.NewFanOutSource(agent.FanOutConfig{
		Name:        "review",
		Description: "Review a change for security, performance and style at once.",
		Members: []*agent.AgentSource{
			reviewer("security", "security", "No secrets or injection risks."),
			reviewer("performance", "performance", "The loop allocates per item; hoist the buffer."),
			reviewer("style", "style", "Names are fine."),
		},
		Aggregate: func(results []agent.FanOutResult) string {
			var b strings.Builder
			for _, r := range results {
				fmt.Fprintf(&b, "%s: %s\n", r.Name, r.Text)
			}
			return b.String()
		},
	})
	if err != nil {
		log.Fatal(err)
	}

	model := chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{
			ID: "c1", Name: "review",
			Args: agent.ToolCallArgsFromJSON([]byte(`{"task":"Review the diff in PR 12."}`)),
		}}},
		chakratest.StubTurn{Text: "One change needed: hoist the buffer out of the loop."},
	)
	lead, err := agent.NewRunner(agent.RunnerConfig{Provider: model, Tools: review})
	if err != nil {
		log.Fatal(err)
	}
	res, err := lead.Run(context.Background(), []agent.Message{{Role: agent.RoleUser, Text: "Review PR 12."}}, nil)
	if err != nil {
		log.Fatal(err)
	}

	// The lead's second model call saw all three reviews as one tool result.
	msgs := model.Requests()[1].Messages
	fmt.Print(msgs[len(msgs)-1].Text)
	fmt.Println(res.Text)
	// security: No secrets or injection risks.
	// performance: The loop allocates per item; hoist the buffer.
	// style: Names are fine.
	// One change needed: hoist the buffer out of the loop.
}
```

To run the same task several times and vote, use `think.Consensus`.

## Item 4: Delegate to workers when the subtasks appear as you go

```mermaid
flowchart LR
  O[orchestrator] -->|task 1| R[research]
  R -->|answer| O
  O -->|task 2, from answer 1| C[code]
  C -->|answer| O
```

Each worker is an `AgentSource` that the orchestrator calls as a tool. A worker sees only its task, never the orchestrator's conversation.

```go run
package main

import (
	"context"
	"fmt"
	"log"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
)

func worker(name, description string, model *chakratest.StubProvider) *agent.AgentSource {
	r, err := agent.NewRunner(agent.RunnerConfig{Provider: model})
	if err != nil {
		log.Fatal(err)
	}
	src, err := agent.NewAgentSource(agent.AgentSourceConfig{Name: name, Description: description, Runner: r})
	if err != nil {
		log.Fatal(err)
	}
	return src
}

func call(id, tool, task string) agent.ToolCall {
	return agent.ToolCall{ID: id, Name: tool, Args: agent.ToolCallArgsFromJSON([]byte(`{"task":"` + task + `"}`))}
}

func main() {
	researcherModel := chakratest.NewStubProvider(chakratest.StubTurn{Text: "The API rate-limits at 10 requests a second."})
	coderModel := chakratest.NewStubProvider(chakratest.StubTurn{Text: "Added a token bucket at 10/s in client.go."})

	workers := agent.NewMultiSource()
	if err := workers.Add("research", worker("research", "Find facts the task depends on.", researcherModel)); err != nil {
		log.Fatal(err)
	}
	if err := workers.Add("code", worker("code", "Make a code change.", coderModel)); err != nil {
		log.Fatal(err)
	}

	// The orchestrator decides the subtasks as it goes: what to ask the coder
	// depends on what the researcher found.
	orchestrator, err := agent.NewRunner(agent.RunnerConfig{
		Instructions: "Break the task down and delegate each part to a worker.",
		Tools:        workers,
		Provider: chakratest.NewStubProvider(
			chakratest.StubTurn{ToolCalls: []agent.ToolCall{call("c1", "research", "What limits does the API impose?")}},
			chakratest.StubTurn{ToolCalls: []agent.ToolCall{call("c2", "code", "Throttle the client to 10 requests a second.")}},
			chakratest.StubTurn{Text: "Done. The client now stays under the API's 10/s limit."},
		),
	})
	if err != nil {
		log.Fatal(err)
	}
	res, err := orchestrator.Run(context.Background(),
		[]agent.Message{{Role: agent.RoleUser, Text: "Stop our client getting 429s."}}, nil)
	if err != nil {
		log.Fatal(err)
	}

	// Each worker saw only its own task, never the orchestrator's conversation.
	fmt.Println(coderModel.Requests()[0].Messages[0].Text)
	fmt.Println(res.Text)
	// Throttle the client to 10 requests a second.
	// Done. The client now stays under the API's 10/s limit.
}
```

| Worker | Returns |
|---|---|
| `AgentSource` | its answer, in the same step |
| `AsyncAgentSource` | at once; the answer arrives on a later turn |
| `AgentPool` | a handle to await or cancel |

## Item 5: Loop a critic over a generator, and cap the rounds

```mermaid
flowchart LR
  G[generator] -->|draft| C[critic]
  C -->|ACCEPT| D([done])
  C -->|note| G
```

The loop is a plain `for` in your code. The generator keeps its history, so it sees each note, and the critic sees only the draft.

```go run
package main

import (
	"context"
	"fmt"
	"log"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
)

func newRunner(instructions string, model agent.Provider) *agent.Runner {
	r, err := agent.NewRunner(agent.RunnerConfig{Provider: model, Instructions: instructions})
	if err != nil {
		log.Fatal(err)
	}
	return r
}

func main() {
	ctx := context.Background()
	generator := newRunner("Write a commit message for the change.", chakratest.NewStubProvider(
		chakratest.StubTurn{Text: "Fixed stuff"},
		chakratest.StubTurn{Text: "Retry a closed idle connection once before failing the turn"},
	))
	critic := newRunner("Reply ACCEPT, or say what to fix.", chakratest.NewStubProvider(
		chakratest.StubTurn{Text: "Too vague. Say what was fixed and why."},
		chakratest.StubTurn{Text: "ACCEPT"},
	))

	// The generator keeps its own history, so each round sees the critic's last note.
	history := []agent.Message{{Role: agent.RoleUser, Text: "The diff retries a closed idle HTTP connection."}}
	const maxRounds = 3
	for round := 1; round <= maxRounds; round++ {
		draft, err := generator.Run(ctx, history, nil)
		if err != nil {
			log.Fatal(err)
		}
		history = append(history, draft.Messages...)

		// The critic sees only the draft, not the generator's reasoning.
		verdict, err := critic.Run(ctx, []agent.Message{{Role: agent.RoleUser, Text: draft.Text}}, nil)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("round %d: %q -> %s\n", round, draft.Text, verdict.Text)
		if strings.HasPrefix(verdict.Text, "ACCEPT") {
			return
		}
		history = append(history, agent.Message{Role: agent.RoleUser, Text: "Reviewer: " + verdict.Text})
	}
	log.Fatalf("no accepted draft after %d rounds", maxRounds)
	// round 1: "Fixed stuff" -> Too vague. Say what was fixed and why.
	// round 2: "Retry a closed idle connection once before failing the turn" -> ACCEPT
}
```

## Item 6: Suspend to a RunStore when the wait outlives the process

```mermaid
sequenceDiagram
  participant R as Runner
  participant S as RunStore
  participant T as TriggerPolicy
  R->>S: turn 1 ends, run saved
  Note over R: process may exit
  T->>T: approval.granted matches a binding
  T->>S: LoadRun
  S->>R: history + event note, turn 2
```

Nothing waits in memory. The event goes through a `TriggerPolicy`, then the code loads the run and calls `Runner.Run` again.

```go run
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/store"
	"github.com/panyam/mcpkit/core"
)

func main() {
	ctx := context.Background()
	// Swap in store/redis or store/gorm, and the wait survives a restart.
	runs := store.NewInMemoryRunStore()
	model := chakratest.NewStubProvider(
		chakratest.StubTurn{Text: "This refund is over $500, so it needs a manager's approval. I've asked for it."},
		chakratest.StubTurn{Text: "Approved by dana. I've issued the $750 refund."},
	)
	runner, err := agent.NewRunner(agent.RunnerConfig{Provider: model})
	if err != nil {
		log.Fatal(err)
	}

	// Turn 1 runs until the agent has to wait, and the run is saved. Nothing
	// is left running: no goroutine, no open turn.
	user := agent.Message{Role: agent.RoleUser, Text: "Refund order 1182, $750."}
	res, err := runner.Run(ctx, []agent.Message{user}, nil)
	if err != nil {
		log.Fatal(err)
	}
	if _, err := runs.CreateRun(ctx, agent.CreateRunRequest{RunID: "order-1182"}); err != nil {
		log.Fatal(err)
	}
	if _, err := runs.AppendMessages(ctx, agent.AppendMessagesRequest{
		RunID: "order-1182", Messages: append([]agent.Message{user}, res.Messages...),
	}); err != nil {
		log.Fatal(err)
	}
	fmt.Println("suspended:", res.Text)

	// Later, perhaps in another process, an approval event arrives. The binding
	// says which events may start a turn, and with what instruction.
	triggers := agent.NewTriggerPolicy(agent.TriggerPolicyConfig{Bindings: []agent.TriggerBinding{{
		Server:       "approvals",
		Event:        "approval.granted",
		Instructions: "The approval you asked for arrived. Finish the task.",
	}}})
	data, _ := json.Marshal(map[string]string{"run": "order-1182", "by": "dana"})
	firing := triggers.OnEvent(agent.IncomingEvent{
		Server: "approvals", Name: "approval.granted", Time: time.Now(), Data: core.NewRawJSON(data),
	})
	if firing == nil {
		log.Fatal("the event matched no binding")
	}

	// Resume: load the run, add the event as a message, and run another turn.
	var ev struct{ Run, By string }
	if err := firing.Event.Data.Bind(&ev); err != nil {
		log.Fatal(err)
	}
	loaded, err := runs.LoadRun(ctx, agent.LoadRunRequest{RunID: ev.Run})
	if err != nil {
		log.Fatal(err)
	}
	note := agent.Message{Role: agent.RoleUser, Text: firing.Binding.Instructions + " Approved by " + ev.By + "."}
	res, err = runner.Run(ctx, append(loaded.Run.Messages, note), nil)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("resumed:", res.Text)
	// suspended: This refund is over $500, so it needs a manager's approval. I've asked for it.
	// resumed: Approved by dana. I've issued the $750 refund.
}
```

A binding fires once, then waits for `TriggerPolicy.NotifyEngagement` and its cooldown. In a host, `App.Deliver` feeds webhook, queue and timer events through the same policy.

## Item 7: Journal each step when a crash must not repeat work

```mermaid
flowchart LR
  E[Step: eligible] --> W{Await: manager}
  W -->|signal| F[Step: refund]
  W -.->|ErrWaiting: process exits| J[(journal)]
  J -.->|Resume: eligible replays| E
```

`durable` records each step's result before the step returns. A resume runs the workflow from the top, and finished steps return their recorded results.

```go run
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/panyam/chakra/durable"
)

type approval struct{ By string }

func refund(ctx context.Context, x *durable.Exec) (any, error) {
	ok, err := durable.Step(ctx, x, "eligible", func(ctx context.Context) (bool, error) {
		fmt.Println("checking eligibility")
		return true, nil
	})
	if err != nil || !ok {
		return nil, err
	}
	ap, err := durable.Await[approval](x, "manager")
	if err != nil {
		return nil, err // durable.ErrWaiting: the run stops here and nothing stays in memory
	}
	return durable.Step(ctx, x, "refund", func(ctx context.Context) (string, error) {
		// durable.Key(ctx) is "order-1182/refund". A payment API that drops a
		// second call with the same key makes a rerun after a crash safe.
		return "refunded $750, approved by " + ap.By, nil
	})
}

func main() {
	ctx := context.Background()
	journal := durable.NewMemoryJournal() // a durable store survives a real restart

	first := durable.New(journal)
	first.Register("refund", "v1", refund)
	st, err := first.Start(ctx, "order-1182", "refund", nil)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(st.State, st.Waiting)

	// Later, in another process with the same code registered.
	second := durable.New(journal)
	second.Register("refund", "v1", refund)
	if err := second.Signal(ctx, "order-1182", "manager", approval{By: "dana"}); err != nil {
		log.Fatal(err)
	}
	st, err = second.Resume(ctx, "order-1182")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(st.State, string(st.Output))
}
```

## Item 8: Pass the graph as data when a planner picks the steps

```mermaid
flowchart LR
  P[plan] --> A[parse.go]
  P --> B[lex.go]
```

A node runs once the nodes in its `After` list finish, so independent nodes run in parallel. A node can add nodes, and the journal records them.

```go run
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/panyam/chakra/durable"
)

func main() {
	ctx := context.Background()
	e := durable.New(durable.NewMemoryJournal())
	e.RegisterKind("fix", func(ctx context.Context, in durable.NodeInput) (durable.Result, error) {
		return durable.Result{Value: "fixed " + in.Node.ID}, nil
	})
	e.RegisterKind("plan", func(ctx context.Context, in durable.NodeInput) (durable.Result, error) {
		// A planner agent would choose these. They run after the plan, in parallel.
		return durable.Result{Value: "2 files", Add: []durable.Node{
			{ID: "parse.go", Kind: "fix", After: []string{"plan"}},
			{ID: "lex.go", Kind: "fix", After: []string{"plan"}},
		}}, nil
	})
	e.Register("fix-all", "v1", func(ctx context.Context, x *durable.Exec) (any, error) {
		return durable.RunGraph(ctx, x, []durable.Node{{ID: "plan", Kind: "plan"}})
	})
	st, err := e.Start(ctx, "pr-17", "fix-all", nil)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(st.State, string(st.Output))
}
```

| Limit (constraint A8) | Why |
|---|---|
| no cycles, no conditional edges | a graph stays data a resume can replay |
| no workflow language | steps are Go, registered by name |
| version checked on resume | changed steps can't replay an old journal |

For retries across machines, schedules over weeks or an operations console, use Temporal or Step Functions. That engine then calls a `Runner` for each model step.

## See also

- [Workflow patterns reference](../../../WORKFLOWS.md): the same programs with longer notes
- [Composition](composition.md): sub-agents, teams and budgets
