# procedure

A procedure is a job with both code steps and model steps. Say an agent refunds a broken kettle.
Code counts the days since delivery and works out the amount, and it makes no mistakes. Only a model
can tell from "it drips" that the kettle is faulty. So the model answers that one question, and code
does the rest.

```go run
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/durable"
	"github.com/panyam/chakra/procedure"
)

type sorted struct {
	Reason string `json:"reason" jsonschema:"enum=faulty,enum=changed_mind"`
}

func main() {
	// Stands in for a real provider.
	model := chakratest.NewStubProvider(chakratest.StubTurn{Text: `{"reason":"faulty"}`})

	e := durable.New(durable.NewMemoryJournal())
	e.Register("refund", "v1", func(ctx context.Context, x *durable.Exec) (any, error) {
		var message string
		if err := x.Input(&message); err != nil {
			return nil, err
		}
		s, err := procedure.Ask[sorted](ctx, x, "reason", procedure.Question{
			Provider: model, Instructions: "Say why the customer wants a refund.", Text: message,
		})
		if err != nil {
			return nil, err
		}
		return durable.Step(ctx, x, "decide", func(context.Context) (string, error) {
			if s.Reason == "faulty" {
				return "refund $34.00", nil
			}
			return "refund $25.50", nil
		})
	})

	// The second Run has the same id, so it returns the recorded answer.
	for range 2 {
		out, err := procedure.Run[string](context.Background(), e, "T103/v1", "refund", "It drips.")
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(out)
	}
	fmt.Println(len(model.Requests()), "model call")
	// refund $34.00
	// refund $34.00
	// 1 model call
}
```

| To | Use |
|---|---|
| ask a model one typed question | `procedure.Ask` |
| run code once and record its result | `durable.Step` |
| give a step tools, or several model calls | a `Runner` inside `durable.Step` |
| start a job, or go on with it after a restart | `procedure.Run` |
| wait for a person | `durable.Await`, and `Run` returns `durable.ErrWaiting` |

## The id decides what runs again

`Run` returns the recorded output for an id it has finished. So put everything the answer depends on
into the id, such as a hash of the ticket's text. A changed ticket is then a new job.

| What happened | The next `Run` with the same id |
|---|---|
| it finished | returns the recorded output |
| the process died | goes on after the last finished step |
| the model was down, or gave two answers that don't fit | asks the model again |
| the workflow returned an error | returns the same error |

`durable.MemoryJournal` lasts as long as the process. Give `durable.New` a `JournalStore` that saves
to disk or a database, and a job goes on after a real restart.

## From a tool

Run a procedure inside a tool, so the model decides when to start it. The tool may have to read
something first, such as the ticket. `agent.CallTool` reads it through the agent's own read-only
tools. The policy then sees the read, and the audit has a record of it.

A tool can't make the model use it. So add a middleware that runs the same procedure on the call that
matters. The
[helpdesk example](../examples/agents/helpdesk/README.md#the-refund-procedure) refuses a refund that
its procedure doesn't give.
