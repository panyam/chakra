# store

`store` holds the in-process implementations of chakra's storage seams. None of them needs a
driver or a server, so they suit tests, a single process, and a first build of an agent.

| Type | Seam | Keeps |
|---|---|---|
| `InMemoryRunStore` | `agent.RunStore` | each session's messages and events, for resume and fork |
| `InMemoryToolResultStore` | `agent.ToolResultStore` | large tool results that `OffloadingSource` moved out of the context |
| `FileToolResultStore` | `agent.ToolResultStore` | the same, on disk under one directory, so they survive a restart |
| `InMemoryMemoryStore` | `agent.MemoryStore` | the model's working-memory notes, matched by substring |
| `InMemorySemanticStore` | `agent.MemoryStore` | the same notes, ranked by embedding similarity |

The Runner never touches a store. It is stateless over history, so the caller decides what to
keep. A surface appends each turn's messages to a `RunStore`, and resume is a `LoadRun` followed
by `Run` over the loaded messages.

A run can carry labels, short strings such as the user who owns it or a title
(`CreateRunRequest.Labels`, `SetRunLabels`). They come back on `LoadRun` and
`ListRuns`, a fork copies them, and they never reach the model. `RunInfo.UpdatedAt` is the time of
the last append, so a picker can sort by recent use. `Scoped(inner, labels)` is a view of a store
that holds only the runs carrying those labels, and it stamps them on every run it creates.
Picture two users whose sessions share one store. Each user's App gets a view scoped to them, and
neither can list or load the other's runs. Every backend runs `chakratest.CheckRunStoreLabels`,
so they all follow one rule for labels.

A store can also read part of a run, through the optional `agent.RunReader` (#717). Say a client
reconnects to a session with thousands of events and needs the last ten. `agent.ListRunEvents` reads
those ten. `agent.ListRunMessages` pages through the messages, and `agent.LoadRunInfo` reads the
header. The in-memory, gorm, redis and `Scoped` stores implement it, and each runs
`chakratest.CheckRunReader`. For any other store the three functions load the whole run.

A store can also remove a run, through the optional `agent.RunDeleter` (#544). Say a user deletes a
conversation. `DeleteRun` removes its messages, events and labels, so `LoadRun` and `ListRuns`
no longer find it, also after a restart. A fork of it keeps its own copy. The memory, gorm and
redis stores implement it, and each runs `chakratest.CheckRunDeleter`. A `Scoped` view deletes
only its own runs. Delete a run nothing is still writing to: an append racing the delete can leave
entries behind. DeleteRun leaves offloaded tool results in place, since they are stored by content
hash and runs share them.

When the data has to outlive the process or be shared between processes, use a satellite module.
[`store/redis`](redis) and [`store/gorm`](gorm) implement the same seams over Redis and SQL. They
live in their own modules, so their drivers stay out of the root module's dependencies.

## Example

Save a turn to a run, then load the run back as the history for the next turn.

```go run
package main

import (
	"context"
	"fmt"
	"log"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/store"
)

func main() {
	ctx := context.Background()
	runs := store.NewInMemoryRunStore()

	created, err := runs.CreateRun(ctx, agent.CreateRunRequest{RunID: "session-1"})
	if err != nil {
		log.Fatal(err)
	}

	runner, err := agent.NewRunner(agent.RunnerConfig{
		Provider: chakratest.NewStubProvider(chakratest.StubTurn{Text: "Hi! What's next?"}),
	})
	if err != nil {
		log.Fatal(err)
	}
	user := agent.Message{Role: agent.RoleUser, Text: "Hello."}
	result, err := runner.Run(ctx, []agent.Message{user}, nil)
	if err != nil {
		log.Fatal(err)
	}

	// Keep exactly what the turn added: the user message, then the turn's messages.
	_, err = runs.AppendMessages(ctx, agent.AppendMessagesRequest{
		RunID:    created.RunID,
		Messages: append([]agent.Message{user}, result.Messages...),
	})
	if err != nil {
		log.Fatal(err)
	}

	loaded, err := runs.LoadRun(ctx, agent.LoadRunRequest{RunID: created.RunID})
	if err != nil {
		log.Fatal(err)
	}
	for _, m := range loaded.Run.Messages {
		fmt.Println(m.Role, m.Text)
	}
	// user Hello.
	// assistant Hi! What's next?
}
```

`ForkRun` copies a run up to a point under a new ID, so a session can branch and the original
stays as it was.
