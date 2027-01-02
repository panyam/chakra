# memory

`memory` gives an agent a working memory, and puts relevant context in front of the model before
each turn. It works over any `agent.MemoryStore`, such as the in-process stores in
[`store`](../store/README.md) or the Redis and SQL ones in the satellite modules.

- `Source` is a tool source with three tools: `remember`, `recall` and `forget`. The model
  keeps its own notes through ordinary tool calls. `WithNamespaceFunc` gives each session or
  user its own notes, and `WithRecallLimit` caps what one `recall` returns.
- `Source.Summary` renders the notes as a block, and `Source.RecallRelevant` renders only the ones
  that match a query. A host can inject either before a turn, so the model sees what it stored
  without calling `recall`.
- `NewRetrievalStage` runs before each turn's first model call. It asks every `Retriever` in
  parallel, merges their snippets by score, trims them to a token budget, and adds them as one
  message just before the user's. A `Retriever` can sit over the memory store, a vector index, a
  repo map or a database. `NewRetriever` makes one from a function.
- `RetrievalConfig.Principal` returns the signed-in person, and every retriever gets it in its
  query. `NewInMemoryRetriever` searches a small set of documents and returns only what that
  person may read. Each document lists its readers, and `Everyone` marks a public one:

  ```go sketch
  docs, err := memory.NewInMemoryRetriever("desk", []memory.Document{
  	{Source: "hours.md", Text: "The desk opens at nine.", Readers: []string{memory.Everyone}},
  	{Source: "maya.md", Text: "Maya's refund is $34.", Readers: []string{"maya"}},
  })
  stage := memory.NewRetrievalStage(memory.RetrievalConfig{
  	Retrievers: []memory.Retriever{docs},
  	Principal:  signedIn, // the same function as host.PolicyConfig.Principal
  })
  ```

Injected context never goes into the history. The stage adds it to the request for that turn
only, so it does not pile up across turns or in a stored run.

Memory is not shared with sub-agents. A child that needs memory gets its own store and namespace.

## Example

The model saves a note in turn 1. In turn 2 the retrieval stage puts the note in front of it.

```go run
package main

import (
	"context"
	"fmt"
	"log"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/memory"
	"github.com/panyam/chakra/store"
)

func main() {
	ctx := context.Background()
	notes := store.NewInMemoryMemoryStore()
	mem, err := memory.NewSource(notes)
	if err != nil {
		log.Fatal(err)
	}

	// Before each turn's first model call, put every stored note in front of the model.
	allNotes := memory.NewRetriever("notes", func(ctx context.Context, q memory.RetrievalQuery) ([]memory.Snippet, error) {
		resp, err := notes.ListMemories(ctx, agent.ListMemoriesRequest{})
		if err != nil {
			return nil, err
		}
		var out []memory.Snippet
		for _, it := range resp.Items {
			out = append(out, memory.Snippet{Source: "memory:" + it.Item.Key, Text: it.Item.Value, Score: it.Score})
		}
		return out, nil
	})

	model := chakratest.NewStubProvider(
		// Turn 1: the model saves a note, then answers.
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{
			ID:   "c1",
			Name: memory.RememberToolName,
			Args: agent.ToolCallArgsFromJSON([]byte(`{"key":"editor","value":"The user prefers vim."}`)),
		}}},
		chakratest.StubTurn{Text: "Noted."},
		// Turn 2: a plain answer.
		chakratest.StubTurn{Text: "You use vim."},
	)
	runner, err := agent.NewRunner(agent.RunnerConfig{
		Provider:   model,
		Tools:      mem,
		StepStages: []agent.StepStage{memory.NewRetrievalStage(memory.RetrievalConfig{Retrievers: []memory.Retriever{allNotes}})},
	})
	if err != nil {
		log.Fatal(err)
	}

	history := []agent.Message{{Role: agent.RoleUser, Text: "I edit in vim."}}
	res, err := runner.Run(ctx, history, nil)
	if err != nil {
		log.Fatal(err)
	}
	history = append(history, res.Messages...)
	history = append(history, agent.Message{Role: agent.RoleUser, Text: "Which editor do I use?"})
	if _, err := runner.Run(ctx, history, nil); err != nil {
		log.Fatal(err)
	}

	// The third model call is turn 2's first. The stage put the note in it,
	// just before the user's question.
	for _, m := range model.Requests()[2].Messages {
		if m.Role == agent.RoleSystem {
			fmt.Println(m.Text)
		}
	}
	// Context gathered for this task, most relevant first. Each part names its source.
	//
	// [1] memory:editor
	// The user prefers vim.
}
```
