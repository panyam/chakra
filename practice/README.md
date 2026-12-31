# practice

A practice is a rule that a turn has to meet before its answer is accepted. Say an agent edits a
file and answers "done" while the tests fail. The practice runs the tests, sends the output back,
and the agent keeps working.

```go
p := practice.Practice{Name: "tests-pass-before-done", Check: runTests}
hook, err := p.Hook()
// ...
cfg.TurnEnd = append(cfg.TurnEnd, hook)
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

`docs/HOOKS.md` says when to write a practice, a policy or a plain hook.
