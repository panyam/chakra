# replay

A transcript shows that deepseek-chat got `edit_file` wrong. It doesn't show why. Maybe the
description is too long, or a key has a bad name. This tool takes the moment before such a call,
changes one thing, and sends both versions to the model many times (#769).

```sh
# 1. Run a task and keep each model call's exact request.
make coding-agent-exercise LIVE=deepseek CA_ONLY=544 CA_OUT=~/runs/ranges CA_EDIT_TOOLS=edit_ranges,apply_patch CA_SAVE_REQUESTS=1
# 2. List the moments where the model changed a file. This sends nothing.
make replay REPLAY_TASK=~/runs/ranges/544
# 3. See how many tokens a replay would send. This sends nothing either.
make replay REPLAY_TASK=~/runs/ranges/544 MOMENTS=41,57
# 4. Send it.
make replay REPLAY_TASK=~/runs/ranges/544 MOMENTS=41,57 LIVE=deepseek REPLAY_OUT=answers.jsonl
```

Any run works, not only the exercise's. `agentchat exec --save-requests <dir>` writes the files, and
`go run ./replay -requests <dir> -repo <repo> -base <commit>` reads them. The files have everything
the agent read, so don't publish them. They have no API key.

## What runs

Only four tools run: `edit_file`, `apply_patch`, `write_file` and `delete_file`. They run on a scratch
clone, to see whether each call is refused. No shell command runs, and your repo isn't touched.

The clone starts at `-base` and gets every edit in the request's history again. Each of those has to
return the same text and file hash as in the run. So does the run's own answer. A shell command may
have changed a file in between, and then the moment is listed as "can't be graded".

## Variants

A variants file is a JSON list. [edit-ranges.json](edit-ranges.json) is the one for `edit_ranges`.
Every run also sends the unchanged request, and compares the rest with it.

| Field | What it changes |
|---|---|
| `editTools` | offers the edit tools a connection with this setting gets |
| `without` | drops tools by name |
| `rename` | gives a tool's keys other names, also in the history's calls |
| `tools` | merges a patch into a tool's `description` and `inputSchema`. `null` removes a key |
| `instructions` | adds text at the end of the system prompt |

## Reading the report

- `refused` counts answers, out of the ones that changed a file. An answer with two bad edits counts once.
- `p` says how often chance alone gives a gap this big. With six variants, one will often get under
  0.1 by luck. Run a promising one again on other moments.
- A replay tests one step. A variant that wins here still needs a full exercise run, since a whole
  task also depends on what the model reads and when it stops.
- Calls made with the old keys are still in the history. They pull the model toward what it did before,
  most of all late in a run. So include moments from early in a run.
