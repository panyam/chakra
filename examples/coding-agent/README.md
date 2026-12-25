# coding-agent

Mission #604's exercise. chakra's coding agent works on closed issues with nobody at the keyboard. Each
task is an issue that one merged PR closed. The exercise checks out the PR's parent commit in a
scratch worktree. It gives the agent the issue's title and body through `agentchat exec`. When the
agent stops, the PR's own test files are copied over its worktree, and they grade the change.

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
#661  tests=PASS pr_tests=FAIL asks=1 diff=+84/-12 tools=31 exit=0 tokens=412000/9100 $0.41 6m12s
total tasks=10 tests=7/10 pr_tests=4/10 median_asks=1 $3.80 52m40s
```

| Field | Meaning |
|---|---|
| `tests` | the task's test command passed on the agent's change |
| `pr_tests` | it passed again with the PR's test files copied in. A change that does nothing passes `tests` and fails this |
| `asks` | approval prompts exec refused |
| `diff` | lines added and removed, new files included |
| `exit` | `agentchat exec`'s exit code: 2 means it hit the step limit |
| `tokens`, `$` | input and output tokens over every call, and their price. `$?` means the connection has no `price` |

Each task's directory under the output keeps `transcript.jsonl`, `agent.diff`, `tests.log`,
`pr_tests.log` and `exec.stderr`. `-keep` also keeps the worktree.

## Tasks

A task file names the repo, the config, the workspace and the test command, then the tasks. Paths
are relative to the file.

- `go run . -pick 150` lists candidates from the last 150 merged PRs. A candidate closed exactly
  one issue and changed a Go test file. Choose by hand, since a PR graded by a benchmark run
  isn't a coding task.
- `go run . -check` runs no agent. It shows that each task's PR tests fail at the base commit and
  pass at the fix. A task that passes at base can't tell a fix from no fix.

The worktrees share the repo's object store, so the fix commit is in reach of `git log --all`.
Dogfood's tools have no git access, so the agent can't read it today. A repo whose workspace
offers git or a shell needs a clone at the base commit instead.
