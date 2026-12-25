# coding-agent

Mission #604's exercise. chakra's coding agent works on closed issues with nobody at the keyboard. Each
task is an issue that one merged PR closed. The exercise checks out the PR's parent commit in a
scratch worktree. It gives the agent the issue's title and body through `agentchat exec`. When the
agent stops, the task's behavior checks grade the change. The PR's own tests run too, as a
second signal.

```sh
make coding-agent-exercise LIVE=deepseek          # every task in tasks/chakra.json
make coding-agent-exercise LIVE=deepseek CA_ONLY=661,641
make coding-agent-exercise                        # one stub task on a scripted model; CI runs this
```

`LIVE` picks a connection in the task file's config. For chakra that file is
`examples/dogfood/config.json`, so `LIVE=deepseek` reads `DEEPSEEK_API_KEY`. The agent gets
dogfood's tools and allowlist from `examples/dogfood/workspace.json`, and runs under
`--approve reversible-auto`. Nobody answers an approval prompt in a headless run, so exec refuses
each one, and the report counts them as asks.

## The report

```
#661  checks=0/3 tests=FAIL pr_tests=FAIL asks=0 diff=+54/-12 tools=47 exit=2 tokens=2021772/5281 $? 56s
total tasks=1 checks=0/3 tests=0/1 pr_tests=0/1 median_asks=0 $0.00 56s
```

| Field | Meaning |
|---|---|
| `checks` | behavior checks that passed, or `-` for a task with none |
| `tests` | the task's test command passed on the agent's change |
| `pr_tests` | it passed again with the PR's test files copied in. These fail to compile when the agent calls its code something other than the PR did |
| `asks` | approval prompts exec refused |
| `diff` | lines added and removed, new files included |
| `exit` | `agentchat exec`'s exit code: 2 means it hit the step limit |
| `tokens`, `$` | input and output tokens over every call, and their price. `$?` means the connection has no `price` |

Each task's directory under the output keeps `transcript.jsonl`, `agent.diff`, `tests.log`,
`checks/<name>.log`, `pr_tests.log` and `exec.stderr`. `-keep` also keeps the worktree.

## Tasks

A task file names the repo, the config, the workspace and the test command, then the tasks. Paths
are relative to the file.

- `go run . -pick 150` lists candidates from the last 150 merged PRs. A candidate closed exactly
  one issue and changed a Go test file. Choose by hand, since a PR graded by a benchmark run
  isn't a coding task.
- `go run . -check` runs no agent. It shows that each check fails at the base commit and passes at
  the fix. A check that passes at base can't tell a fix from no fix. A task with no checks is
  judged on its PR tests instead.

## Behavior checks

Take #661. Its PR's tests build a `StuckDetectorConfig`. Suppose the agent calls the type
`StuckConfig`. It could fix the issue and still fail those tests, because they don't compile. So
each task gets a few checks. A check reaches the change only through names that exist at the base
commit, or that the issue gives. #661's checks read `HostEvent.ToolSource`, which exists at base.
They also load a config with `"stuck": {}`, and the issue gives that key.

- A check file lives under `tasks/testdata/checks/<issue>/`, so this module doesn't compile it.
  `checkFiles` says where it goes in the worktree. Use an external test package such as
  `host_test`, so its helpers can't collide with the agent's.
- Each entry in `checks` gives one behavior and the command that runs it.
- The files go in after the agent stops, and come out before the PR's tests go in.
- One check file compiles as one unit. Suppose a check calls a function the agent didn't write.
  That check fails, and so does every other check in its package.

The worktrees share the repo's object store, so the fix commit is in reach of `git log --all`.
Dogfood's tools have no git access, so the agent can't read it today. A repo whose workspace
offers git or a shell needs a clone at the base commit instead.
