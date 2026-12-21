# durable

`durable` runs workflows that survive a restart. A workflow is Go code that calls steps. Each step's
result goes into a journal before the step returns. After a restart the workflow runs again from
the top, and each finished step returns its recorded result instead of running. Temporal, DBOS and
Restate use the same model.

- `Step` runs a function once and records its result. `Go` and `All` run steps in parallel.
- `Await` waits for a signal, such as an approval. The run stops, and nothing is kept in memory.
  `Signal` records the signal, and `Resume` runs the workflow again.
- `RunGraph` runs a graph of nodes as data, from a model's plan or a config file. A node starts
  once the nodes in its `After` list finish, and a running node can add nodes.
- `MemoryJournal` keeps journals in memory. A durable `JournalStore` keeps them across a real
  restart.

The journal holds names and results, never code. At startup, a resuming program registers the
same workflow and kind names. Constraint A8 in [CONSTRAINTS.md](../CONSTRAINTS.md) sets
the limits: no cycles, no conditional edges and no workflow language.
[Workflow patterns](../docs/WORKFLOWS.md#durable-steps) has two complete programs.

## A workflow's states

A workflow ID moves through these states. Only some transitions write to the journal. The rest
return an error and leave the journal as it was, so a later `Resume` can continue.

```mermaid
flowchart LR
    none(["No journal"]) -- Start --> running["Running"]
    none -. "Resume, Signal<br/>ErrNotFound" .-> none
    running -- "Await finds no signal<br/>(ErrWaiting)" --> waiting["Waiting"]
    running -- "returns a value" --> done["Done"]
    running -- "returns an error" --> failed["Failed"]
    running -- "stops unrecorded" --> stopped["Stopped"]
    waiting == Resume ==> running
    stopped == Resume ==> running
    waiting -. Signal .-> waiting
    done -. "Resume returns<br/>the output" .-> done
    failed -. "Resume returns<br/>the error" .-> failed
```

- **Start** fails with `ErrUnknownWorkflow` when the name is not registered, and with `ErrExists`
  when the ID already has a journal.
- **Resume** of a waiting or stopped workflow fails with `ErrVersion` or `ErrUnknownWorkflow` when
  this program registered another version or no workflow by that name. The state does not change.
- **Resume** of a done or failed workflow returns the recorded output or error without running.
- **Stopped** means the run returned `ErrConflict`, `ErrUnknownKind`, `ErrNondeterministic` or a
  cancelled context. None of them is the workflow's outcome, so nothing is recorded.
- **Failed** covers any error the workflow returns that the engine does not stop on, such as a
  `*StepError`, `ErrDuplicateStep` or `ErrBadGraph`.

| State | In the journal | How a run gets there |
|---|---|---|
| Running | a start entry and no end entry | `Start`, or `Resume` of a waiting or stopped workflow. This state exists only in the process running it. |
| Waiting | no end entry | `Await` found no signal, and the workflow returned `ErrWaiting`. `Status.Waiting` lists the signals. |
| Stopped | no end entry | the run returned an error without recording it. See the next table. |
| Done | an end entry with the output | the workflow returned a value. |
| Failed | an end entry with the error | the workflow returned any other error, such as a `*StepError`, `ErrDuplicateStep` or `ErrBadGraph`. |

Waiting and Stopped look the same in the journal. Both have no end entry, and `Resume` handles both
the same way.

## Which errors are recorded

The workflow's own outcome goes into the end entry, and every later `Resume` returns it.
An error from the engine or the deploy is returned and never recorded, so fixing the cause and
calling `Resume` continues the run.

| Error | Returned by | Recorded? | What it means |
|---|---|---|---|
| `ErrExists` | `Start` | no | the ID already has a journal. Call `Resume`. |
| `ErrNotFound` | `Resume`, `Signal` | no | the ID has no journal. |
| `ErrUnknownWorkflow` | `Start`, `Resume` | no | this program has not registered the workflow's name. |
| `ErrVersion` | `Resume` | no | the journal started on another version. A deploy changed the workflow. |
| `ErrUnknownKind` | a run | no | a graph node refers to a kind this program has not registered. Register it and resume. |
| `ErrConflict` | a run | no | another engine wrote a step to the journal. That engine now runs the workflow. |
| `ErrNondeterministic` | a run | no | a finished or waiting run skipped a step the journal recorded. The code changed. |
| context cancelled | a run | no | the engine is stopping. The step that was running will run again. |
| `ErrWaiting` | `Await` | no | the run stops as Waiting. The workflow returns this error unchanged. |
| `*StepError` | `Step`, `Go` | yes, in the step | a step's function failed. A replay returns the same error without running it. |
| `ErrDuplicateStep` | `Step`, `Go` | yes, if the workflow returns it | one run used a step name twice. Put the index or task ID in the name. |
| `ErrBadGraph` | `RunGraph` | yes, if the workflow returns it | a cycle, a repeated ID, or an `After` edge the rules don't allow. |

## What a step does

`Step` checks the journal first. Only a step with no recorded result runs its function. A step's
result is appended at the journal's current length. If the journal grew in the meantime, the step
looks at what was added.

```mermaid
flowchart TD
    call["Step(ctx, x, name, fn)"] --> used{"name already used<br/>in this run?"}
    used -- yes --> dup["ErrDuplicateStep"]
    used -- no --> rec{"result recorded<br/>in the journal?"}
    rec -- "yes, a value" --> val["return the value;<br/>fn does not run"]
    rec -- "yes, an error" --> serr["return *StepError;<br/>fn does not run"]
    rec -- no --> run["run fn with Key(ctx) = id/name"]
    run --> cancelled{"ctx cancelled?"}
    cancelled -- yes --> ctxerr["return fn's error;<br/>nothing recorded"]
    cancelled -- no --> app["append the result<br/>at the journal's length"]
    app --> conflict{"journal grew<br/>since this run read it?"}
    conflict -- no --> ok["return fn's value,<br/>or *StepError"]
    conflict -- "only signals were added" --> absorb["take the signals in"] --> app
    conflict -- "a step was added" --> cerr["ErrConflict:<br/>another engine runs it"]
```

A step runs at least once. Suppose the process dies after the step's side effect, before its result
is recorded. A resume then runs the step again. `Key(ctx)` returns `<workflow id>/<step name>`. The rerun is
safe when the tool drops a second call with the same key.

## Two processes and a signal

A signal can arrive while the workflow is waiting, or while another process is running it. Either
way it goes into the journal, and the next `Await` on that name returns it.

```mermaid
sequenceDiagram
    participant P1 as process 1
    participant J as journal
    participant P2 as process 2
    P1->>J: start entry (refund, v1)
    P1->>J: step "eligible" = true
    P1-->>P1: Await("manager") finds no signal
    Note over P1: returns Waiting. Nothing is kept in memory
    P2->>J: signal "manager" = dana
    P2->>J: Resume reads the journal
    Note over P2: "eligible" returns true without running
    P2->>J: step "refund" = done
    P2->>J: end entry with the output
```

## A graph node's states

`RunGraph` checks each batch of nodes before any of them runs: the starting nodes, and each set of
nodes a running node adds. A node then waits for its `After` nodes, runs as a step named
`node:<ID>`, and records its output with the nodes it added.

```mermaid
stateDiagram-v2
    direction LR
    [*] --> Checked: batch passes the checks
    [*] --> Refused: ErrBadGraph or ErrUnknownKind
    Checked --> Ready: every After node finished
    Ready --> Running: a slot is free under Parallel
    Running --> Finished: output and additions recorded
    Running --> Failed: the kind returned an error
    Finished --> [*]
    Failed --> [*]
    Refused --> [*]
```

- **Finished** adds the node's new nodes as a batch, and each one starts at Checked.
- **Failed** stops new nodes from starting. `RunGraph` waits for the running ones, then returns the
  first error.
- **Refused** fails the whole graph before the batch runs.

An added node may follow a starting node, the node that added it, that node's ancestors, or a node
in its own batch. A resume finishes recorded nodes in any order, and only those nodes exist in
every order. Edges into a batch come only from the batch, so a cycle can only lie inside it.

## Example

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
	e.Register("greet", "v1", func(ctx context.Context, x *durable.Exec) (any, error) {
		name, err := durable.Await[string](x, "name")
		if err != nil {
			return nil, err
		}
		return durable.Step(ctx, x, "greet", func(ctx context.Context) (string, error) {
			return "hello, " + name, nil
		})
	})

	st, err := e.Start(ctx, "w1", "greet", nil)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(st.State, st.Waiting) // waiting [name]

	if err := e.Signal(ctx, "w1", "name", "dana"); err != nil {
		log.Fatal(err)
	}
	st, err = e.Resume(ctx, "w1")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(st.State, string(st.Output)) // done "hello, dana"
}
```
