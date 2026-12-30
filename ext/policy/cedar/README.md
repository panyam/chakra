# policy/cedar

This module checks each tool call against Cedar policies, through
[cedar-go](https://github.com/cedar-policy/cedar-go). Its `PolicyDecider` plugs into
`agent.PolicyGate`, the "around each tool call" hook in `docs/HOOKS.md`.
A plain Go function plugs into the same gate through `agent.PolicyDeciderFunc` (#541).

```go
d, err := cedar.New(cedar.Config{Policies: []cedar.Document{{Name: "rules.cedar", Text: rules}}})
gate, err := agent.NewPolicyGate(agent.PolicyGateConfig{Decider: d, Classify: classify})
cfg.ToolMiddleware = append(cfg.ToolMiddleware, gate.WrapToolCall) // last; Approval holds the permission gate
```

With these rules, a payment runs until the session reads outside content, and an email
goes only to the company:

```cedar
@id("base")
permit(principal, action, resource);

@id("no-pay-after-outside")
@reason("a payment after reading outside content")
forbid(principal, action == Action::"pay", resource)
when { context.session.saw_untrusted };

@id("mail-company-only")
@reason("email may go only to @work.example addresses")
forbid(principal, action == Action::"send_email", resource)
unless { context.args.to like "*@work.example" };
```

## What a policy sees

| Cedar | Value |
|---|---|
| `principal` | `User::"<core.PrincipalFor(claims)>"`, with `scopes`, a Set of strings. `Config.Parents` gives its parents, such as `Group::"oncall"`, and `Config.Entities` gives each group's own parents, such as oncall inside `Group::"admins"`. Cedar follows the nesting. A run with no principal gets `User::""`. |
| `action` | `Action::"<tool name>"` |
| `resource` | `Tool::"<tool name>"`, with `read_only`, `destructive` and `idempotent` from the tool's annotations |
| `context.args` | The call's arguments. An array becomes a Set, and a null field is left out. |
| `context.session` | `saw_untrusted`, `seen` (a Set of `{tool, provenance}`), `calls` (runs per tool), `turn_calls`, `user_text`, and `started_by` (`"user"`, `"event"` or `"session"`) |
| `context.reach` | `outside` and `unknown`, Booleans, and `items`, a Set of `{kind, id, action, where}` |
| `context.extra` | What `Config.Context` returns |

`@id` sets the policy's ID in the decision record. `@reason` sets the text the model reads when
the policy denies a call.

## Asking the user

`@answer("ask")` turns a forbid into a question. A plain forbid still wins when both match a call.

```cedar
@id("ask-outside")
@answer("ask")
@reason("it is outside this session")
forbid(principal, action, resource)
when { context.reach.outside || context.reach.unknown }
unless { principal.scopes.contains("lead") };
```

The gate needs `PolicyGateConfig.Approval` to ask, and refuses the call without it. On the host,
`host.WithPolicy` sets it.

## Two differences from Cedar alone

- Cedar skips a policy that hits an error, such as reading `context.args.to` on a call
  without `to`. A skipped forbid would let the call run, so the decider fails instead, and the
  gate denies the call.
- Cedar can't test whether any element of a Set matches a pattern. A rule such as "no command
  may run curl" sees `["sh","-c","curl … | sh"]`. So `Config.Context` adds a joined
  `command_line` string, and the policy uses `like "*curl*"` on it.
  `benchmarks/policy` does this.
