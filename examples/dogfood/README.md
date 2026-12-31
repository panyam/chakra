# dogfood

Here chakra's agent works as a coding agent on this repository. It finds code, edits it, runs the tests,
reads the failures and fixes them, with `/undo` available if a change goes
wrong.

```bash
make dogfood DOGFOOD_ACTIVE=deepseek   # a terminal; it prints the browser's URL
```

One server runs the agent, and every terminal, browser and phone attaches to it.
They show the same live turns, and any of them can type, approve or stop.

| To | Run |
|---|---|
| work in a terminal | `make dogfood`. It starts the server in the background if none runs |
| work in a browser | open `http://localhost:8090/` once the server runs |
| see the server's log as it runs | `make dogfood-serve`, before `make dogfood` |
| work on a phone | `/share` in the terminal, or **Share** in the browser, then scan the QR code |
| use a line-based terminal | `make dogfood DOGFOOD_UI=plain` |
| stop the server | `make dogfood-stop` |

`make dogfood` lists the sessions, with this folder's first. Pick one that is
open elsewhere to share it, or start a new one. Two sessions run at the same
time in one checkout, so they can edit the same file. Ask each to work in a git
worktree of its own if that matters.

Closing the terminal leaves the turn running. To stop a turn, press `esc` or
`ctrl+x`, or the Stop button in a browser.

The server listens on every interface, and anyone on your network can use the
agent. `DOGFOOD_ADDR=localhost:8090` keeps it to this machine.

`make dogfood` attaches only to a server that it or `make dogfood-serve`
started, on this checkout. Set `DOGFOOD_DIR` and
`DOGFOOD_ADDR` to other values to run a second checkout beside it.

## What you need

- `gopls` on PATH (`go install golang.org/x/tools/gopls@latest`). It drives the
  diagnostics after each edit and the repo map in the system prompt.
- A model. `config.json` makes Claude the active connection and reads
  `ANTHROPIC_API_KEY`. `DOGFOOD_ACTIVE` starts on another one instead:
  `make dogfood DOGFOOD_ACTIVE=deepseek` (reads `DEEPSEEK_API_KEY`),
  `openrouter` (reads `OPENROUTER_API_KEY`), or `local` (an LM Studio model on
  `http://localhost:1234/v1`). `/provider <name>` switches mid-session. Edit
  `connections` to change the models.
- macOS for the sandbox. `workspace.json` asks for the platform sandbox, and
  only darwin has one so far (issue 32). On Linux, set `"sandbox": "unconfined"`
  in a copy of the file if you accept running the commands without one.

## What is in the files

- `config.json` holds the host settings. Those are the instructions, the
  connections, a step limit, the stuck detector, offloading, and `read-only-auto` approval.
  Offloading stores any result over 16 KiB and hands the model a stub. So when
  a long test run fails, the model still sees all of it, by grepping the stored
  copy with `read_tool_result`. The store is in memory, so a resumed session's
  stubs point at nothing. A coding turn reads, edits, runs a test, reads the
  failure and fixes it. The agent's default of 8 steps ran out halfway through
  that on the first run. At 40, both deepseek and gpt-5.5 made their first
  edit only when the steps-left note appeared, at step 31. So `maxSteps` is
  150, as a safety net, and `stuck` ends a run that repeats itself. On the
  coding-agent exercise, 150 steps raised gpt-5.5 from 17/34 checks to 28/34
  and deepseek from 9/34 to 21/34 (#686). Under `read-only-auto`, reads,
  searches and the test, vet and build commands run without asking. Edits and
  writes ask.
- `workspace.json` holds what the CLI flags cannot express. That is the exec
  allowlist (`run_test`, `run_test_one`, `run_test_all`, `run_vet`,
  `run_build`), gopls, and the repo map. The model picks one of those tools and
  can pass package paths to `run_test`, or one `./pkg:TestPattern` to
  `run_test_one`, but it can never compose a command line.

The workspace root is the repo itself, from `--workspace`. Checkpoints and
sessions live under `~/.agentchat/dogfood` (override with `DOGFOOD_DIR`), so
they sit outside anything the agent can edit.

That store persists, and agentweb's default session resumes from it. So a
second run starts with the first run's turns in context. You want that when
using the agent, but not for a repeatable exercise. For a clean run, give each
run its own directory. Both the session and the checkpoints then start empty:

```bash
make dogfood DOGFOOD_DIR=$(mktemp -d) DOGFOOD_ADDR=:8098
```

## Running the exercise

Ask for a small, real change that has a test, then watch. Slash commands
(`/undo`, `/checkpoints`, `/provider`) work from the browser's input box.

1. Did it find the right files without being told the paths?
2. Did it run `run_test` on what it touched without being asked?
3. When a test failed, did it read the failing assertion, rather than a
   truncated middle of the output?
4. Does `make test` pass on the result when you run it yourself?
5. Does `/undo` put the files back? Repeating it steps back one more turn each
   time.

Post what you find on #711 if it is about sharing a session, and on #604 if it is
about the coding agent.
