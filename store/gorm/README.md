# store/gorm

`store/gorm` keeps runs, offloaded tool results and semantic memory in a SQL database through
GORM. Postgres is the target. SQLite also works for runs and tool results, and the tests use it by
default. It implements the same seams as the in-process stores in [`store`](../README.md).

| Type | Seam | Tables |
|---|---|---|
| `RunStore` (`New`) | `agent.RunStore` | `agent_runs`, `agent_run_messages`, `agent_run_events`, with one JSON body per row |
| `ToolResultStore` | `agent.ToolResultStore` | `agent_tool_results`, with an optional retention window |
| `SemanticMemoryStore` | `agent.MemoryStore` | `agent_memories`, ranked by pgvector similarity. Postgres only, with the `vector` extension already created |

Each constructor creates its tables unless you pass its `Without...AutoMigrate` option. Use that
when a migration tool owns the schema. `ForkRun` copies a run inside one transaction, so a message
appended at the same moment lands wholly before or wholly after the cut. Schema changes ship with
no migration recipe, so an upgrade that changes a column means recreating the tables.

It is a separate module, so only code that imports it depends on GORM and the drivers.
`agentchat --session-store sqlite://path.db` and `postgres://...` use it.

```bash
go get github.com/panyam/chakra/store/gorm
```

## Example

```go run
package main

import (
	"context"
	"fmt"
	"log"

	agent "github.com/panyam/chakra"
	gormstore "github.com/panyam/chakra/store/gorm"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func main() {
	ctx := context.Background()

	// SQLite in memory, so this runs anywhere. For Postgres, open
	// postgres.Open("postgres://user:pass@host:5432/db") from gorm.io/driver/postgres.
	db, err := gorm.Open(sqlite.Open("file::memory:?cache=shared"), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		log.Fatal(err)
	}
	runs, err := gormstore.New(db) // creates the tables unless WithoutAutoMigrate is passed
	if err != nil {
		log.Fatal(err)
	}

	if _, err := runs.CreateRun(ctx, agent.CreateRunRequest{RunID: "main"}); err != nil {
		log.Fatal(err)
	}
	_, err = runs.AppendMessages(ctx, agent.AppendMessagesRequest{RunID: "main", Messages: []agent.Message{
		{Role: agent.RoleUser, Text: "Plan a trip to Lisbon."},
		{Role: agent.RoleAssistant, Text: "Three days: Alfama, Belém, Sintra."},
		{Role: agent.RoleUser, Text: "Make it two days."},
	}})
	if err != nil {
		log.Fatal(err)
	}

	// Branch after the assistant's first answer, and keep the original as it was.
	fork, err := runs.ForkRun(ctx, agent.ForkRunRequest{RunID: "main", NewRunID: "what-if", AtMessage: 2})
	if err != nil {
		log.Fatal(err)
	}
	for _, id := range []string{"main", fork.RunID} {
		loaded, err := runs.LoadRun(ctx, agent.LoadRunRequest{RunID: id})
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(id, len(loaded.Run.Messages), loaded.Run.ParentID)
	}
	// main 3
	// what-if 2 main
}
```
