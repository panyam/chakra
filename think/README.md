# think

`think` spends several model calls on one answer, for when a single turn is not reliable enough.
Each strategy runs whole turns through an ordinary `agent.Runner`, so tools, hooks and budgets
work inside it as usual.

- `Consensus` runs one turn several times and keeps the most common answer, which is
  self-consistency. `Key` reduces each answer to the part the draws should agree on, such as a
  number or a label. Each draw gets its own seed, so a rerun repeats the vote on a provider that
  honours seeds.
- `Cascade` tries tiers in order, cheapest first, and stops at the first answer its tier's
  `Accept` check passes. A small local model can answer most turns, and only the ones it is
  unsure of go to a larger hosted model.
- `Search` explores partial solutions step by step. The model proposes next steps (`Expand`)
  and scores them (`Verify`), and code picks which branch to extend (`Policy`: beam, best-first
  or MCTS), merges branches that reached the same state (`Key`), and stops at a checked answer
  or the budget.

Set `RunnerConfig.TreeBudget` on the runner to cap the steps and tokens across every call a
strategy makes.

These are strategies over turns, not a workflow engine. Orchestration in chakra stays with the
model, or with a dedicated engine the application integrates.

## Example

Three draws vote on an answer. One draw slips, and the majority wins.

```go run
package main

import (
	"context"
	"fmt"
	"log"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/think"
)

func main() {
	// Three draws of the same turn. One of them slips.
	model := chakratest.NewStubProvider(
		chakratest.StubTurn{Text: "The answer is 42."},
		chakratest.StubTurn{Text: "The answer is 41."},
		chakratest.StubTurn{Text: "The answer is 42."},
	)
	runner, err := agent.NewRunner(agent.RunnerConfig{Provider: model})
	if err != nil {
		log.Fatal(err)
	}

	vote := think.Consensus{
		Runner: runner,
		Draws:  3,
		// Key reduces an answer to what the draws should agree on.
		Key: func(res *agent.TurnResult) (string, bool) {
			fields := strings.Fields(strings.TrimSuffix(res.Text, "."))
			if len(fields) == 0 {
				return "", false
			}
			return fields[len(fields)-1], true
		},
	}
	result, err := vote.Run(context.Background(), agent.TurnRequest{
		History: []agent.Message{{Role: agent.RoleUser, Text: "What is 6 times 7?"}},
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%s won %d of %d\n", result.WinnerKey, result.Agree, result.Counted)
	fmt.Println(result.Winner.Text)
	// 42 won 2 of 3
	// The answer is 42.
}
```

[`examples/agents/wordprob`](../examples/agents/wordprob) runs these against a real model on 50
GSM8K word problems, from a single turn up to a vote and a search.
