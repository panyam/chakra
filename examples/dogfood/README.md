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
started, on this checkout. Set `CHAKRA_PROFILE_FOLDER` and `DOGFOOD_ADDR` to run
a second checkout beside it. Without them the two checkouts take turns on the
same sessions.

This folder is a [profile](../../surfaces/chat/README.md#keep-one-server-with-a-profile),
and each target is a build and one command, such as
`agentchat up --profile examples/dogfood --workspace . --preset coding`.

## What you need

- `gopls` on PATH (`go install golang.org/x/tools/gopls@latest`). It drives the
  diagnostics after each edit and the repo map in the system prompt.
- A model. `config.json` makes Claude the active connection and reads
  `ANTHROPIC_API_KEY`. `DOGFOOD_ACTIVE` starts on another one instead:
  `make dogfood DOGFOOD_ACTIVE=deepseek` (reads `DEEPSEEK_API_KEY`),
  `gpt-5.5` (reads `OPENAI_API_KEY`, and gets line-range edits through its `editTools`),
  `openrouter` (reads `OPENROUTER_API_KEY`), or `local` (an LM Studio model on
  `http://localhost:1234/v1`). `/provider <name>` switches mid-session. Edit
  `connections` to change the models.
- macOS for the sandbox. `workspace.json` asks for the platform sandbox, and
  only darwin has one so far (issue 32). On Linux, set `"sandbox": "unconfined"`
  in a copy of the file if you accept running the commands without one.

## What is in the files

- The prompt isn't here. It comes from `--preset coding`
  (`surfaces/presets/coding.md`), which every chakra coding agent shares (#695).
- `config.json` holds the host settings. Those are the
  connections, the stuck detector, offloading, and `read-only-auto` approval.
  Offloading stores any result over 16 KiB and hands the model a stub. So when
  a long test run fails, the model still sees all of it, by grepping the stored
  copy with `read_tool_result`. The store is in memory, so a resumed session's
  stubs point at nothing. There is no `maxSteps`, so a session you watch has no
  [step limit](../../surfaces/chat/README.md#there-is-no-step-limit), and `agentchat exec` stops at 250.
  A lower one cuts off real work: 150 steps in place of 40 raised gpt-5.5 from 17/34 checks to 28/34
  on the coding-agent exercise, and deepseek from 9/34 to 21/34 (#686). The biggest task took
  deepseek 209 to 248 steps ([the numbers](../coding-agent/README.md#the-shared-prompt)). `stuck`
  tells a model when it repeats itself. `deepseek` and `gpt-5.5` have
  windows of about 1M tokens, so their `compactAt` is 150000. At the shared limit
  of 60000, a summary replaced files they had just read, and they read them again
  ([the numbers](../coding-agent/README.md#when-to-compact)). Under `read-only-auto`, reads,
  searches and the test, vet and build commands run without asking. Edits and
  writes ask.
- `workspace.json` holds what the CLI flags cannot express. `"from": ["claude"]`
  reads your own `~/.claude/CLAUDE.md`, rules and skills, so the agent follows them
  here too. They go to whichever model is active. Remove the line to keep them out,
  or name `codex`, `copilot` or `cursor`. The rest is gopls, the
  repo map, the `run_*` tools (`run_test`, `run_test_one`, `run_test_all`,
  `run_vet`, `run_fmt_check`, `run_build`), and the rules for `shell`.

## What the shell may do

The agent runs git, gh and any other command with its `shell` tool. Tools belong
to the session, so a terminal, a browser and a phone all get the same ones, and
any of them can approve a call. Each command runs in a sandbox with no network.

| Command | What happens |
|---|---|
| `git status`, `diff`, `log`, `show`, `add`; `ls`, `cat`, `rg`; `go test`, `vet`, `build` | runs |
| `cd`, in front of any of those, as in `cd host && go test ./...` | runs |
| `git commit`, `git switch`, and any command without a rule | asks, then runs in the sandbox |
| `git push`, `gh` | asks, then runs outside the sandbox, since both need the network |
| `git push --force` | refused |
| a command that reaches outside the repo, such as `cat ~/.zshrc` | asks |

A rule matches how a command starts. So `git push origin x --force` asks, and you
see the whole command before you answer.

Commands don't get your API keys, and they can't change `.git/hooks` or
`.git/config`. "Never run unconfined by accident" in `ext/exec/README.md` lists
what isn't covered. This suits a server that you and people you trust can reach.
Anyone who can open the page can approve a command, so run a public one in a
container.

Ask for a pull request and the agent makes a branch, commits, pushes and opens a
draft. You approve each of those steps.

The workspace root is the repo itself, from `--workspace`. Checkpoints and
sessions live under `~/.chakra/profiles/dogfood` (`CHAKRA_PROFILE_FOLDER` moves them), so
they sit outside anything the agent can edit.

That store persists, and agentweb's default session resumes from it. So a
second run starts with the first run's turns in context. You want that when
using the agent, but not for a repeatable exercise. For a clean run, give each
run its own directory. Both the session and the checkpoints then start empty:

```bash
CHAKRA_PROFILE_FOLDER=$(mktemp -d) make dogfood DOGFOOD_ADDR=:8098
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
