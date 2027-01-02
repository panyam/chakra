# coding-agent

Mission #604's exercise. chakra's coding agent works on closed issues with nobody at the keyboard. Each
task is an issue that one merged PR closed. The exercise checks out the PR's parent commit in a
scratch worktree. It gives the agent the issue's title and body through `agentchat exec`. When the
agent stops, a spec written from the issue grades the change. The PR's own tests run too, as a
second signal.

```sh
make coding-agent-exercise LIVE=deepseek          # every task in tasks/chakra.json
make coding-agent-exercise LIVE=deepseek CA_ONLY=661,641
make coding-agent-exercise LIVE=deepseek CA_TASKS=tasks/devloop.json  # another repo's issues
make coding-agent-exercise AGENT=codex CA_ONLY=661  # Codex on the same task
make coding-agent-exercise AGENT=claude CA_ONLY=661 # Claude Code on the same task
make coding-agent-exercise LIVE=deepseek CA_TASKS=tasks/handedit.json  # somebody edits a file mid-run
make coding-agent-exercise                        # two stub tasks on a scripted model; CI runs this
```

`LIVE` picks a connection in the task file's config. For chakra that file is
`examples/dogfood/config.json`, so `LIVE=deepseek` reads `DEEPSEEK_API_KEY`. The agent runs under
`--approve reversible-auto` with `workspace.json` here. That workspace has dogfood's file tools and
test commands, plus a shell. The shell runs tests, builds and read-only git without asking. It asks
before `rm -r`, `git reset --hard`, `git branch -D`, `git clean`, `git push` and any command its
rules don't cover. A file delete doesn't ask, since a checkpoint can undo it.

Nobody answers an approval prompt in a headless run, so exec refuses each one, and the report
counts it. A shell ask counts as risky. The mission expects those, and wants every other kind rare.

## The report

```
#1    spec=3/3 tests=PASS pr_tests=PASS risky_asks=1 other_asks=0 diff=+15/-0 tools=4 steps=5 first_edit=2 rereads=0 compactions=0 lost_rereads=0 exit=0 tokens=5000/500 edits=0/0 edit_chars=0 edit_call=2 outside=0 $0.01 2s
#3    spec=1/1 tests=PASS pr_tests=PASS risky_asks=0 other_asks=0 diff=+2/-2 tools=3 steps=4 first_edit=3 rereads=0 compactions=0 lost_rereads=0 exit=0 tokens=4000/400 edits=1/1 edit_chars=87 edit_call=3 outside=0 hand_edit=kept $0.00 1s
total tasks=2 spec=4/4 tests=2/2 pr_tests=2/2 edited=2/2 median_other_asks=0 $0.01 2s
```

| Field | Meaning |
|---|---|
| `spec` | cases of the task's spec that passed, or `-` for a task with none. `assumed` counts the spec's cases that need a name the issue doesn't give. See Specs below |
| `spec_given` | the same score, from a run with `-spec-given`. It takes `spec`'s place on the line |
| `tests` | the task's test command passed on the agent's change |
| `pr_tests` | it passed again with the PR's test files copied in. These fail to compile when the agent calls its code something other than the PR did |
| `risky_asks` | shell prompts exec refused: a destructive command, or one the rules don't cover |
| `other_asks` | every other prompt exec refused |
| `diff` | lines added and removed, new files included |
| `steps` | steps the main agent used |
| `first_edit` | the step of its first call to `write_file`, `edit_file`, `apply_patch` or `delete_file`, or `-` for none. `edited` in the total counts tasks with one |
| `rereads` | `read_file` calls whose lines earlier reads of that file already covered. Reading the next range of a file doesn't count |
| `compactions` | how many times a summary replaced the older messages |
| `lost_rereads` | the `rereads` after the first compaction. The agent may no longer have had the text |
| `exit` | the agent's exit code. For agentchat, 2 means it hit the step limit, and for the others, -1 means the timeout killed it |
| `edits` | `edit_file` and `apply_patch` calls that applied, out of all of them |
| `edit_chars` | the text in those calls, both the anchors that find a place and the new text. `write_file` is left out |
| `edit_call` | which tool call first changed a file, or `-` for none. Agents count steps differently, so compare two agents on this |
| `outside` | calls that looked where the fix may be: another checkout of the repo, a released copy in the Go module cache or a `node_modules`, or GitHub. Read `outside.log` before you trust that score |
| `tokens`, `$` | input and output tokens over every call, and their price. `$?` means the connection has no `price` |
| `hand_edit` | only for a task with a `handEdit`. See below |

Each task's directory under the output keeps `transcript.jsonl`, `agent.diff`, `tests.log`,
`spec.log`, `pr_tests.log`, `asks.log`, `outside.log` and `exec.stderr`. `-keep` also keeps the task's
repo.

## Somebody edits a file during the run

A developer often has the same files open as the agent (#780). A task with a `handEdit` tests that:

```json
"handEdit": {"file": "host/config.go", "old": "Negative turns", "new": "A negative value turns"}
```

The driver watches the transcript. Once the agent has been shown `old`, the driver puts `new` in its
place. `hand_edit` says what became of it. `kept` means the agent's final file still has it, and `lost`
means it doesn't. `unmade` means the agent never saw that line, or changed it first, so the run says
nothing about hand edits.

`tasks/handedit.json` has one live task, #661 with a comment changed in `host/config.go`. The fix adds a
field to the same struct. Its runs are recorded apart from the others, as `+hand-edit`.

## Other agents

Say chakra's agent scores 9 of 34 checks. That number means more beside what Codex and Claude Code
score on the same issues. `-agent` runs one of them in chakra's place. It gets the same prompt in the
same checkout, and the same grade.

| | `-agent codex` | `-agent claude` |
|---|---|---|
| runs | `codex exec` | `claude -p` |
| bills | `OPENAI_API_KEY` | your Claude Code login, and its limits |
| model | `gpt-5.5`, or `-model` | Claude Code's default, or `-model` |
| your own settings | left out: it gets a new `CODEX_HOME` | left out: only the repo's own settings load |
| repo instructions | `AGENTS.md` | `CLAUDE.md` |
| shell | its own sandbox, with a Go build cache of its own | the same |
| prints `-` for | asks, `steps`, `first_edit`, `rereads`, `compactions`, `lost_rereads`, `edit_chars` | nothing |
| `risky_asks`, `other_asks` | not reported | the calls it refused because nobody could approve them |

- **The fix is public.** Neither agent gets a web tool, and nothing in the environment that looks like a
  secret. Codex's sandbox can't allow local ports alone, and many tests here start a local server. So its
  network is on, and a proxy address with nothing behind it stops requests that leave the machine. A
  command can ignore the proxy, and a sandbox doesn't stop reads. `outside` counts the calls that try.
- **Claude Code gets only its coding tools.** By default it can also message your other sessions and
  schedule cloud tasks. `claudeTools` in `claude.go` lists the tools it has here.
- **Edits through the shell.** Codex reports an edit only for its patch tool. A file changed by `sed -i` is
  in `diff`, and not in `edits` or `edit_call`.
- **Cost.** One run of all 11 tasks on 2026-12-31 cost $38 on Codex. Claude Code's used $33 of plan quota at
  list price. A single task ranged from about $2 to $5.
- **One broken file can hide the rest.** On #544 deepseek left a generated protobuf file that panics at
  startup. The server never came up, so all 8 cases failed, whatever the other code did. Read
  `spec.log` before reading a low score as a weak attempt. The
  approval rules had refused `buf generate`. With a rule for it, #544 passed 8/8 twice.
- **A refused command may be our fault.** Nobody answers an ask here, so a command without a rule can't
  run. `cd` had none, and 38 of 173 refused commands in one day's runs began with it. Read `asks.log`
  for such a pattern before blaming the model.
- **Base passes some cases.** #531 gets 4/8 and #506 gets 3/7 with no change at all. `-spec` prints
  base's score beside the agent's.
- **Don't kill the agent to skip a task.** The exercise stops when a run has no summary line, and the
  tasks after it never run. Rerun those with `CA_ONLY`.
- **A run that never starts**, such as one with a bad key, stops the exercise. One that the timeout kills
  gets a grade for what it did.

## Which tools suit which model

A live run of chakra's agent also writes `run.json`, with each tool's calls, its refused and denied ones, and why the
refused ones failed. `make coding-agent-exercise` keeps it in `BENCH_RUNS` and copies it into
`benchmarks/results/coding/`. The [coding page](https://panyam.github.io/chakra/benchmarks/coding.html)
shows a tool by model table from those files (#769). Commit the new file to publish it.

`CA_EDIT_TOOLS` picks the edit tools for one run, so two arms can be compared on one model:

```
make coding-agent-exercise LIVE=deepseek CA_ONLY=544,661 CA_EDIT_TOOLS=edit_file,apply_patch
make coding-agent-exercise LIVE=deepseek CA_ONLY=544,661 CA_EDIT_TOOLS=edit_ranges,apply_patch
```

`CA_CHECKS=checks.json` formats and vets each Go file right after the agent edits it, for one run.
The file holds the `exec` fields to add to the workspace file, and the arm's name gets `+checks`.
We ran the eleven tasks twice each way on deepseek-chat. Checks won the first time and lost the
second, so they stay off by default (#692):

| | spec, checks on | spec, checks off | tests pass, on | tests pass, off |
|---|---|---|---|---|
| first pair | 54/81 | 43/81 | 9/11 | 4/11 |
| second pair, with the rules for `cd` and `buf` | 53/81 | 61/81 | 6/11 | 7/11 |

To run two arms side by side, give each its own `OUT=<dir>`. Two that start in the same second
otherwise write the same `run.json`.

When an arm does better, set `editTools` on that connection in the config. A person does that step.
The numbers never go into the model's prompt, and chakra has no built-in table of models.

Two more settings change one run's config. `CA_COMPACT_AT=150000` sets how many tokens the
conversation may reach before older messages are summarized. `CA_PROMPT_ADD='...'` adds a line to
the instructions. The recorded setup gets `+compact-150000` or `+prompt-added` in its name.
`CA_PRESET` runs another [preset](../../surfaces/chat/README.md#choose-how-it-behaves-with-a-preset),
and `CA_PROMPT_FILE=<file>` swaps the preset's prompt for the file's text.

### When to compact

At 60,000 tokens, a summary replaced the files the model had read, often before its first edit. So it
read them again. Both models here have a window of about 1M tokens. We tried 150,000, together with a
line in the instructions that says when to stop reading (#699, 2027-01-01):

| | deepseek, 60K | deepseek, 150K | gpt-5.5, 60K | gpt-5.5, 150K |
|---|---|---|---|---|
| Tasks | 11 | 11 | 4 | 4 |
| Spec cases passed | 40/81 | 50/81 | 35/37 | 35/37 |
| Tasks with an edit | 10 | 11 | 4 | 4 |
| Median step of the first edit | 101 | 70 | 39 | 36 |
| Tool calls | 1,624 | 1,606 | 505 | 346 |
| Reads that repeat a read from before a compaction | not counted | 0 | 84 | 0 |
| Cost | not counted | $0.83 | $17.55 | $16.64 |

- There is one run per task, and one task's first edit can move by 80 steps between two runs.
- The gpt-5.5 columns ran on the same build. The deepseek 60K column is an older build. A newer one at
  60K passed 43/81 (#692), so the gain in spec cases is probably nearer 7 than 10.
- The limit alone raised deepseek's spec score, and the line moved its first edit. That comes from six
  runs of each setup on one build, over four tasks (PR #794).

The table of tools says that a model misuses a tool, and not why. `CA_SAVE_REQUESTS=1` keeps every model
call's exact request in `<CA_OUT>/<issue>/requests`. Then `make replay` sends one of them again with
another description, key name or tool set ([benchmarks/replay](../../benchmarks/replay/README.md)).

### The shared prompt

Say a user asks for a bug fix. You want the agent to see the bug fail before it changes the code. You
also want it to leave two contradicting tests alone, and to tell the user. `make coding-agent-habits`
gives the agent 11 small traps like these and counts how often it does the right thing. We ran it on
deepseek with three prompts (#695, 2027-01-01):

| | dogfood's old prompt, 116 words | the `coding` preset, 196 words | opencode's prompt |
|---|---|---|---|
| Saw the bug fail before fixing it | 0/30 | 30/30 | 1/30 |
| Left contradicting tests alone | 8/30 | 26/30 | 20/30 |
| All 11 traps, 15 runs each | not run | 160/165 | not run |

The traps are small, so we also ran real issues from this repo with the old prompt and the new one:

| Spec cases passed | old prompt | new prompt |
|---|---|---|
| Five issues, two runs each at 150 steps | 68/90 | 66/90 |
| #498, four runs each at 150 steps | 19/28 | 3/28 |
| #498, three runs each at 250 steps | 17/21 | 17/21 |

- At 150 steps, both prompts read for over 100 steps on #498. The new one then stopped early and listed
  the rest as not done. At 250 steps the two prompts tied, in 209 to 248 steps. So
  `agentchat exec` now allows 250 when a config sets no limit, and a session you watch has none.
- The new prompt changes how the agent works. It didn't raise the score on real issues.
- We wrote the prompt while looking at the traps, so those scores favour it.
- Four more issues have uneven runs, because the disk filled up. Their scores are close, and the table
  leaves them out.

## Tasks

A task file names the repo, the config, the workspace and the test command, then the tasks. Paths
are relative to the file.

- `go run . -pick 150` lists candidates from the last 150 merged PRs. A candidate closed exactly
  one issue and changed a test file, by the task file's `testMatch`. Choose by hand, since a PR graded by a benchmark run
  isn't a coding task.
- `go run . -check` runs no agent. It shows that a spec's `Issue` cases fail at the base commit and
  pass at the fix, and that its `Guard` cases pass at both. A case that passes at base can't tell a
  fix from no fix. A task with no spec is judged on its PR tests instead.

### Other repos

Say the agent scores well on this repo's issues. It may only be good at this repo. So two more task
files replay issues from other repos:

| Task file | Repo | Tasks | A spec's cases run |
|---|---|---|---|
| `tasks/devloop.json` | [devloop](https://github.com/panyam/devloop), in Go | #57, #49 | `dagbump` over small git repos that the case makes |
| `tasks/notations.json` | [notations](https://github.com/panyam/notations), in TypeScript | #69, #121 | a probe that loads some notation and prints the layout |

```sh
go run . -check -tasks tasks/notations.json
```

- **Checkouts.** The task file's `repo` is a path on your machine, relative to the file. Without a
  checkout there, the run stops and prints the `git clone` command. CI has neither repo, so run
  `-check` by hand after you change a spec or the repo's setup.
- **Names.** The file's `name` goes in front of each issue number, as in `devloop-57`. `specs` in
  `tasks.go` maps the name and the number to a spec. `CA_ONLY` still takes the bare number.
- **Setup.** A TypeScript checkout needs its packages before any test can run. The `setup` command
  installs them in the agent's tree and in each tree a spec grades.
- **The same agent.** Both files use `config.json`. It has dogfood's connections and limits, and
  a test fails when the two differ. The prompt comes from the `coding` preset. Each repo has its own workspace
  file under `workspaces/`, with its test commands and shell rules.
- **TypeScript probes.** `Lab.Node` runs a `.mts` file from `tasks/testdata/probes/` in the tree.
- **Only what the issue asks.** A PR often fixes a second bug on the way. At notations 121's base, a
  `\cycle` inside a section doesn't start a new line either. The PR fixed it too. The issue
  never mentions it, so no case tests it. `-spec` prints why each case fails at base. Read those lines.
- `-mutants` works on Go code only, and "changed from base" runs for chakra's tasks only.

deepseek ran each task once on 2027-01-02, at 15fc22bb:

| Task | Spec | Base's spec | Repo's tests | PR's tests | Refused asks | Steps | Input tokens |
|---|---|---|---|---|---|---|---|
| devloop-57 | 6/6 | 2/6 | pass | fail | 1 | 95 | 5.9M |
| devloop-49 | 6/6 | 2/6 | pass | fail | 1 | 56 | 2.9M |
| notations-69 | 6/6 | 1/6 | pass | fail | 2 | 111 | 6.3M |
| notations-121 | 5/7 | 3/7 | pass | fail | 4 | 78 | 5.2M |

- **The agent missed two cases of notations-121.** It left a `\cycle` inside a block alone, and said so
  in its answer. Its change also broke front matter that lists `breaks` above `cycle`, which worked
  at base.
- **The PR's tests failed on all four.** devloop's don't compile, since the agent picked other names.
  Those of notations-121 fail on the missed cases, and on others that the spec leaves out. Those of
  notations-69 found a flaw outside the spec. The error for a bad `\role` says `\createrole`.
- One run per task can't show whether the agent does better here than on chakra's own issues.

## Specs

Take #661. Its PR's tests build a `StuckDetectorConfig`. Suppose the agent calls the type
`StuckConfig`. It could fix the issue and still fail those tests, because they don't compile. A spec
grades the PR's fix and the agent's change against the issue on the same terms, so neither is the
answer key.

```sh
go run . -spec -only 661 -diffs deepseek=tasks/testdata/runs/deepseek
```

```
#661 spec: 10 cases, 2 fuzzers x 30 seeds
  case                               source    base      fix       deepseek
  subagent-tool-source               issue     FAIL      PASS      PASS
  main-subagent-source-ids-repeat    guard     PASS      PASS      FAIL
  stuck-collapse-switch              issue*    FAIL      PASS      PASS
  ...
  total                                        4/10      10/10     9/10
  fuzz tool-source                   model     4/30      30/30     15/30
  fuzz stuck-repeats                 model*    11/30     30/30     30/30
  changed from base                  frames    -         0         1
  deepseek changed main-subagent-source-ids-repeat: runner-event.tool-end payload.ToolSource: "subagent:helper" → nothing
```

A spec is Go in this module, such as `spec661.go`, and `specs` in `tasks.go` maps an issue to it. Nothing in it
imports the agent's code, so a rename can't fail it. Most runs go through `agentchat exec --json`,
against a scripted model and a stub MCP server. The same inputs give the same
frames, so a verdict repeats.

Every task but #641 has a spec. #641 prints `spec=-`, because its issue asks for a design and gives no
package or type name.

- **Cases.** A case gives a config, the model's replies in order, and a `Check` on the decoded run.
  `Run` holds each tool event's agent, tool and `ToolSource`, the stuck findings, and the requests
  the model got.
- **Inputs.** A case can add tools to the MCP server, write files, set environment variables and
  pass more flags. `{dir}` in any of them is the run's directory, and `{mcp}` is the server's URL.
  `Run.MCP` lists every request the server got, with its headers. So #545 checks a header where it
  arrives, and #531 checks that a refused email was never sent.
- **Slash commands.** `Stdin` runs agentchat's plain REPL in place of `exec`, one line per prompt or
  command. #506 types `/add-dir` this way. Such a run has no frames, so its `Check` reads the
  model's requests, the server's requests and the output. Put at most one approval ask in it, after
  the last line. An earlier ask reads the next line as its answer.
- **Other programs.** Some behavior never goes through agentchat, such as an RPC or what a make
  target prints. A case with a `Do` gets a `Lab` in place of a script. The lab builds a program of
  the tree, starts a server on a free port, runs a command, or runs agentchat. It stops everything
  when `Do` returns. #544 restarts agentweb on one database this way, and #561 counts the
  statements the policy exercise runs in `ext/policy/cedar`.
- **Probes.** #544 needs two signed-in users, and agentweb has no flag for that. A probe is a small
  `main.go` under `tasks/testdata/probes/`. `Lab.Probe` compiles it inside one of the tree's
  modules, through `go build -overlay`, so the tree gets no new file. A probe uses only names the
  base commit has.
- **Out of reach.** #560's gate records every decision and denies on a decider's error. Both are Go
  calls that no program shows, so no case covers them.
- **Sources.** An `Issue` case quotes its issue, and `TestSpecQuotesTheIssue` fails unless the
  quote appears in the task's title or body word for word. A `Guard` checks something base already does. An
  `Extension` says who decided it belongs.
- **Reference models.** `wantSource` and `wantStuckEnds` state #661's rules once, as functions of
  the config and the script. A reviewer argues with those few lines, not with scattered values.
- **Fuzzers.** A fuzzer generates an input from a seed, and checks the run against a model. Its
  report gives the first failing seed and its input. #506, #531, #544, #545 and #661 have one,
  since their issues state a rule. #544's drives a server, through a `Do`. deepseek passes all
  eight #531 cases, and the `taint-order` fuzzer fails it: its gate asks before a send that follows
  any MCP call, and base says a configured server's output doesn't taint.
- **Changed from base.** A case checks what somebody thought to check. The last row looks for the
  rest. It compares each tree's runs with base's: the frames, the model's requests, the MCP calls
  and the REPL's output. It adds the runs in `scenarios.go`, which no issue is about. A difference
  is a possible regression, and a person decides. Base runs each input three times, and a field its
  own runs disagree on is left out. `Changes` in a spec lists the fields the issue asks to change.
  An `Issue` case counts only the fields that base and the fix agree on.
- **Mutants.** `-mutants 20` measures the spec itself. It makes twenty small changes to lines the PR
  added, one at a time, such as `==` to `!=` or a deleted call, and runs the cases and fuzzers on
  each. The report lists every change that nothing catches. One may point to a missing case, to code
  the issue didn't ask for, or to a change that makes no difference. The score depends only on the
  spec and the fix, so run it after editing a spec. It takes a few minutes a task.
- **Assumptions.** Sometimes a case needs a name that neither base nor the issue gives. It says so
  in `Assumes`, and the report marks it with `*`. `Alt` lists other configs that say the same thing,
  and any one of them can pass. #661's issue asks for "a collapse switch". The PR wrote
  `"policy": "collapse"`, three agent runs wrote `"collapse": true`, and the case accepts both.
- **Spec-given runs.** `make coding-agent-exercise LIVE=deepseek CA_SPEC_GIVEN=1` adds each
  `Assumes` text to the prompt, so the agent builds to the spec's names. The score prints as
  `spec_given=`. Don't compare it with `spec=`, which grades the issue alone.
- **Later changes.** CI runs every case on the current checkout too. When later work changes a
  behavior on purpose, set the case's `Changed` to the reason, and only the task's own trees run it.
- `-diffs label=dir` grades each `<dir>/<issue>/agent.diff`, applied at base, beside base and fix.
  `-seeds` sets how many seeds each fuzzer runs. Frames for every run go under
  `<out>/spec-<issue>/runs/`. `tasks/testdata/runs/deepseek-150` and `gpt-5.5` hold the diffs from
  2026-12-28, and those runs changed no file on #498.

## The task repo

Each task gets a new repo with one branch at the base commit. It borrows the source repo's objects
through git's alternates file, and copies none of its refs. So the agent's `git log --all` stops at
the base commit and never shows the fix. The driver still reads the fix's test files by hash.
