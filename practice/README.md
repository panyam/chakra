# practice

A practice is a rule that a turn has to meet before its answer is accepted. Say an agent edits a
file and answers "done" while the tests fail. The practice runs the tests, sends the output back,
and the agent keeps working.

```go run
package main

import (
	"context"
	"fmt"
	"log"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/practice"
)

func main() {
	// Stands in for a test run that fails once and then passes.
	runs := 0
	tests := practice.Practice{
		Name: "tests-pass-before-done",
		Check: func(context.Context, agent.TurnEndInfo) (practice.Result, error) {
			runs++
			return practice.Result{OK: runs > 1, Report: "TestTotal: got 9, want 10"}, nil
		},
	}
	hook, err := tests.Hook()
	if err != nil {
		log.Fatal(err)
	}
	r, err := agent.NewRunner(agent.RunnerConfig{
		Provider: chakratest.NewStubProvider(
			chakratest.StubTurn{Text: "Done."},
			chakratest.StubTurn{Text: "Fixed the off-by-one in Total."},
		),
		TurnEnd: []agent.TurnEndHook{hook},
	})
	if err != nil {
		log.Fatal(err)
	}
	res, err := r.Run(context.Background(), []agent.Message{{Role: agent.RoleUser, Text: "Fix Total."}}, func(agent.Event) {})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(res.Messages[1].Text)
	fmt.Println(res.Text)
	// [tests-pass-before-done] failed (1 of 3). Fix it, then answer again.
	// TestTotal: got 9, want 10
	// Fixed the off-by-one in Total.
}
```

| The check | What happens |
|---|---|
| passes | The answer is accepted. |
| fails | The model gets the report and takes another step, up to `MaxRefusals` times a turn (3 by default). |
| fails at the limit, or on the turn's last step | The answer is accepted, and `TurnResult.Unverified` says why. |
| fails with `OnFail: Report` | The same, without sending the model back. |
| returns an error | The check couldn't run. The answer is accepted, and `Unverified` says so. |

`IfChanged` skips a check in a turn that changed nothing. `Kinds` and `Spec` build practices from
JSON, where a spec gives the check's kind. The checks themselves are Go functions that the program
registers.

`Screenshot` is a ready-made check for an agent that builds something people look at. The program
gives it a way to take a picture, and a vision model to look at it. The model names a part that
sticks out of its box, is cut off, or hides another part's text. The agent reads which part it is,
and never gets the picture. `examples/ui-builder` uses it on a screen.

`docs/HOOKS.md` says when to write a practice, a policy or a plain hook.
