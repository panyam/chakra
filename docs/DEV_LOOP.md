# make dev: every demo, with live reload

Suppose you change how `host` runs a tool call and want to see it in agentweb and in the copilot
board. Before #652 you started each demo from its own make target and restarted it after every
edit. `make dev` runs every demo at once under [devloop](https://github.com/panyam/devloop). A Go
edit rebuilds the demos it reaches and restarts them in a few seconds. One page lists them all.

## Starting it

Once per machine:

```sh
go install github.com/panyam/devloop@latest
```

Then:

```sh
make dev
```

Open <http://localhost:8088/>. Ctrl-C stops every demo. Each rule's output shows in the terminal,
prefixed with the rule's name, and devloop also writes it to `logs/<rule>.log`.

## What runs where

| Rule | Address | What it is |
|---|---|---|
| `index` | `:8088` | the page that lists the demos and checks each one every 5 seconds |
| `agentweb` | `:8090` | agentweb on this repo, as `make dogfood-serve` runs it |
| `coding` | `:8096/code/` | the coding agent on a fresh copy of `examples/coding-harness`'s fixture, with chat beside it at `/chat/` |
| `copilot` | `:8781`, `:8782` | the kanban board, with copilot on the second port |
| `host-exercise` | `:8790/mcp` | the host exercise's MCP server, with no page |
| `helpdesk` | `:8789/mcp` | the work agent's fake helpdesk, an MCP server with no page. `make -C examples/agents/helpdesk desk LIVE=<connection>` chats with it |
| `ui-builder` | `:8097` | one screen that the agent and you edit together |
| `docs` | `:8085/chakra/` | the docs site |

The coding demo uses :8096 because the shared llama-servers from `make llm-serve` listen on 8091 to
8094.

## Stub or real model

Each demo runs on a stub model by default, so `make dev` needs no key:

- agentweb runs `--demo`, the offline streaming demo.
- The coding demo runs `--coding-demo`. Its scripted model reads `stats/stats.go`, runs the tests,
  patches `Sum` and runs them again. The file tools, shell and approval prompts are real.
- copilot runs `--stub`.
- ui-builder runs the exercise's scripted model, which knows only the sample requests on the page.

`make dev DEV_LIVE=haiku` runs agentweb, the coding demo, copilot and ui-builder on a real model instead.
`DEV_LIVE` picks a connection from `DEV_PROFILE`, as `LIVE` does for the exercises.
`DEV_PROFILE` defaults to `~/.agentchat/exercise-agents.json`. For a local model, start it
first with `make llm-serve MODEL=qwen3-4b`, then pass `DEV_LIVE=qwen3-4b`. Each demo keeps its own
config, and `scripts/dev/run.sh` swaps in the profile's connections.

## What reloads

- A Go edit runs `scripts/dev/build.sh`. It builds every demo's binary into `bin/dev` and
  touches `bin/dev/<name>.built` only when the binary's bytes changed. Each demo rule watches its
  stamp. So a `host/` edit restarts agentweb, the coding demo, copilot and host-exercise, and the
  docs site keeps running. Those demos answer again about 7 seconds after the edit.
- A rule watches the stamp and not the binary. Running a binary changes its access time, and
  devloop counts that as a change (panyam/devloop#126).
- An edit to a demo's config, such as `examples/dogfood/config.json`, restarts that demo.
- The docs site rebuilds its pages as `docs/site/content` changes, with no restart.
- A failed build leaves every demo on its last binary. The error shows under `[build]`.

## Adding a mission's demo

A mission adds its demo in the PR that builds it. That takes three edits:

1. Build its binary in `scripts/dev/build.sh`, with one line in `DEMOS`: a name, its module
   directory and its package.
2. Start it in `scripts/dev/run.sh`, with one case. Pick a fixed port no other demo uses,
   outside 8091 to 8099. The llama-servers and the web e2e tests (`ports.ts`) use those. Run a stub
   model when `DEV_LIVE` is empty, and `live_dir` gives a copy of the demo's config on the live
   connection.
3. Add a rule to `.devloop.yaml` that watches `bin/dev/<name>.built` and `scripts/dev/run.sh`, and a
   line to `scripts/dev/demos.txt` with the URL a person opens.

Two shapes have come up:

- **A demo with its own MCP server and its own agent process.** Give the server and the
  agent a rule each, so each gets its own log prefix and restarts on its own. The agent's case in
  `run.sh` waits until the server answers before it starts.
- **A demo app in Docker**, such as the screen agent's web app for #616. Run the app with
  `docker compose` outside devloop, since a Go edit doesn't rebuild it. devloop runs only the agent
  side.

## What it leaves out

The exercises (`make host-exercise`, `make coding-harness-exercise` and the rest) still run on their
own and are what CI checks. `make dev` is for looking at a demo by hand.
