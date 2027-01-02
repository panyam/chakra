```mermaid
flowchart LR
  subgraph KINDS["Kinds of memory"]
    EP[episodic<br/>RunStore]
    WK[working<br/>memory.Source]
    SEM[semantic<br/>Embedder + store]
    SL[slots<br/>agent.Slots]
  end
  subgraph PATHS["Existing seams"]
    INJ[injection]
    TOOL[tools]
    HIST[history rewrite]
  end
  WK -->|summary| INJ
  SEM -->|recall| INJ
  WK -->|remember, recall, forget| TOOL
  EP -->|offloaded results| TOOL
  EP -.->|compaction| HIST
  SL -->|every call| INJ
  INJ --> RUN([Runner.Run])
  TOOL --> RUN
  HIST --> RUN
  RUN -->|appends the turn| EP
```

| Kind | Go type | Reaches the model | Lives for |
|---|---|---|---|
| Episodic | `RunStore` | as history, compacted | the run |
| Working | `memory.Source` over a `MemoryStore` | tools, plus a turn-start summary | the store's namespace |
| Semantic | `MemoryStore` with an `Embedder` | top-k recall at turn start | the store's namespace |
| Slots | `Slots` | before every model call | the run |
| Retrieved context | `memory.NewRetrievalStage` | step 1, under a token budget | the turn |

## Item 1: Feed memory through an existing seam, never a new one

`Runner.Run` stays stateless, so resume, fork and compaction still work.

| Seam | Memory that uses it |
|---|---|
| injection | working-memory summary, semantic recall, slots |
| tools | `remember`, `recall`, `forget`, `read_tool_result` |
| history rewrite | `SummarizingCompactor` |

## Item 2: Keep the record whole, and compact only the view

Compaction rewrites the view. The `RunStore` log keeps every message.

```mermaid
flowchart LR
  R[(RunStore log)] -->|full history| C[SummarizingCompactor]
  C -->|summary + recent| V[model's view]
  R -.->|unchanged| R
```

| `SummarizingConfig` field | Sets |
|---|---|
| `KeepRecent` | messages kept verbatim at the tail |
| `MaxTokens` | the budget that triggers a summary |
| `Provider` | the model that writes the summary |

## Item 3: Let the model choose what to keep

Working memory gives the model three tools.

```go
package mem

import (
	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/memory"
	"github.com/panyam/chakra/store"
)

// Notes gives the model remember, recall and forget, one scratchpad per session.
func Notes(sessionID func() string) (agent.ToolSource, error) {
	src, err := memory.NewSource(store.NewInMemoryMemoryStore(), memory.WithNamespaceFunc(sessionID))
	if err != nil {
		return nil, err
	}
	return src, nil
}
```

| Host switch | Effect |
|---|---|
| `MemoryConfig.InjectSummary` | scratchpad summary before each turn |
| `MemoryConfig.InjectRecall` | top-k semantic recall before each turn |
| `MemoryConfig.SessionScoped` | one namespace per run |

## Item 4: Scope memory by namespace, and never share it with a child

Recall never crosses a `Namespace`. A sub-agent gets its own store.

| Backend | Recall | Durable |
|---|---|---|
| `store.InMemoryMemoryStore` | substring | no |
| `store.InMemorySemanticStore` | embedding top-k | no |
| `redisstore.MemoryStore` | substring, optional TTL | yes |
| `gormstore.SemanticMemoryStore` | pgvector top-k in SQL | yes |

## Item 5: Put mid-turn state in a slot, not in memory

Compaction can drop a fact from step 3. A slot sits outside the messages, so it survives.

```mermaid
sequenceDiagram
  participant M as Model
  participant S as Slots
  participant R as Runner
  M->>S: write_slot facts "build needs make -j1"
  Note over R: step 20 compacts history
  R->>S: StepStage before the call
  S-->>R: plan and facts, request scope
  R->>M: history + slots
```

```go
package mem

import agent "github.com/panyam/chakra"

func WithSlots(cfg agent.RunnerConfig) (agent.RunnerConfig, error) {
	slots, err := agent.NewSlots(
		agent.SlotSpec{Name: "plan"},
		agent.SlotSpec{Name: "facts", Mode: agent.SlotAppend},
	)
	if err != nil {
		return cfg, err
	}
	cfg.StepStages = append(cfg.StepStages, slots.StepStage())
	return cfg, nil
}
```

| | Memory | Slots |
|---|---|---|
| Model sees it | once per turn, or on `recall` | every model call |
| Amount | a ranked selection | all of it, each slot capped |
| Lifetime | the namespace | the run, restored on resume |

## Item 6: Gather turn context once, under a budget

| Part | Role |
|---|---|
| `memory.Retriever` | one source, such as a repo map |
| `RetrievalConfig.Budget` | token cap on what gets injected |
| `RetrievalConfig.Principal` | who is asking, passed to every retriever |
| `memory.NewInMemoryRetriever` | a small document set, with readers listed on each document |
| `memory.NewRetrievalStage` | runs the retrievers before step 1 |

## See also

- [Memory flow design doc](../../../MEMORY_FLOW.md): prior art, the deferred write path, and admin queries
- [Hook points](hooks.md): where each seam runs in a turn
