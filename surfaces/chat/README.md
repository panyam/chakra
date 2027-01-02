# agentchat

agentchat is a terminal chat harness over any set of MCP servers and an OpenAI-compatible model.
It is the reference terminal surface for chakra's `host.App` (`docs/DESIGN.md`, Surfaces). The agent
runs inside agentchat, or on a server that agentchat attaches to.

```mermaid
flowchart LR
  F["flags, AGENTCHAT_* env"] --> B[buildApp]
  C["--config JSON"] --> B
  W["--workspace,<br/>--workspace-config"] --> B
  B --> A["host.App"]
  A --> M["model connections"]
  A --> S["MCP servers"]
  A --> X["workspace tools:<br/>files, exec, lsp, git"]
  A --> U{surface}
  U --> T["tui / notebook / plain"]
  U --> E["agentchat exec"]
```

## Run it

### Quick start

Against a local model (lmstudio, vllm, any OpenAI-compatible endpoint) and one MCP server:

```bash
go run . --model qwen2.5-7b-instruct \
  --base-url http://localhost:1234/v1 \
  --url http://localhost:8080/mcp
```

Or with a config file:

```bash
go run . --config agentchat.json
```

```json
{
  "model": {
    "baseUrl": "http://localhost:1234/v1",
    "model": "qwen2.5-7b-instruct",
    "apiKeyEnv": "MODEL_API_KEY"
  },
  "instructions": "You are a helpful assistant with access to tools.",
  "servers": [
    { "id": "skills", "url": "http://localhost:18099/mcp" },
    { "id": "internal", "url": "https://tools.example.com/mcp",
      "auth": { "type": "bearer", "tokenEnv": "INTERNAL_MCP_TOKEN" },
      "allow": ["search", "lookup"] },
    { "id": "acme", "url": "https://mcp.acme.example/mcp",
      "headers": { "X-Api-Key": "${ACME_KEY}" },
      "deny": ["delete_project"] },
    { "id": "svc", "url": "https://svc.example.com/mcp",
      "auth": { "type": "client-credentials",
                "clientIdEnv": "SVC_CLIENT_ID",
                "clientSecretEnv": "SVC_CLIENT_SECRET",
                "scopes": ["mcp:basic"] } }
  ]
}
```

A session looks like this:

```
agentchat: 1 server(s), model qwen2.5-7b-instruct. /tools /history /quit; Ctrl-C cancels a turn.
> what tools do you have and what is 2+40?
⚙ add({"a":2,"b":40})
  ✓ add: 42
I have an add tool available. 2 + 40 = 42.
— 2 step(s), 812 in / 64 out tokens
>
```

### Keep secrets in the environment

| Config | Rule |
|---|---|
| `apiKeyEnv`, `tokenEnv`, `clientIdEnv`, `clientSecretEnv` | name a variable, never a value |
| a named variable unset | startup fails validation |
| header value `${NAME}` | reads the variable; unset skips the server, with a warning |
| `allow` | a `FilterSource`: other tools are neither offered nor callable |
| `deny` | hides the listed tools |
| `allow: ["*"]` | allows every tool |

The host README, "Headers and tool lists", has the full rules.

### Pick a surface with `--ui`

| `--ui` | Surface | Use when |
|---|---|---|
| `auto` (default) | `tui` on a terminal, else `plain` | you have no preference |
| `tui` | inline; output commits to native scrollback | you want native scroll and copy |
| `notebook` | alt-screen with collapsible cells | you want to fold tool calls |
| `plain` | line REPL, no markdown | pipes and CI |

| Behavior | `tui` | `notebook` |
|---|---|---|
| finished prose | formatted as markdown once it commits | same |
| tool lines, turn footer | verbatim | verbatim |
| `ctrl+o` | prints the last reply's raw markdown | toggles the whole transcript raw |
| screen | inline, native scroll and copy | alt-screen; clears on exit |

| Color input | Effect |
|---|---|
| `--no-color`, `NO_COLOR` (any value), `TERM=dumb` | no ANSI styling, no markdown |
| otherwise | truecolor, degrading to 256, 16, then mono |

Glyphs mark selections and status, so no meaning depends on color.

### Attach to a running server

Say agentweb has a session open in a browser, and you want to go on with it in a terminal:

```bash
agentchat --connect http://localhost:8090
```

The TUI and the notebook list the server's sessions, with a new one at the top. The sessions of the
folder you are in come next, then the other folders by their latest session. Plain mode starts a new
session. `--session <id>` skips the list.

The terminal and the browser then show the same turns and the same approval prompts. Either one can
answer, and the prompt closes in both.

| To | Do |
|---|---|
| leave the session running | `/quit`, `ctrl+c` in the TUI and the notebook, or close the terminal |
| stop a turn | `ctrl+x`, or `esc` in the TUI. `ctrl+c` in plain mode. It ends for every client |
| move to another session | `/sessions`, then `enter`. Other clients don't move |
| rename or delete a session | `/sessions`, then `r` or `d`, then `enter` |
| open the session on a phone | `/share`, then scan a [QR code](../web/README.md#open-a-session-on-a-phone) |
| give the server's access token | `AGENTCHAT_TOKEN`, or `--token` |

The server has its own model, tools and store, so agentchat refuses `--config`, `--workspace` and the
other setup flags next to `--connect`.

### Keep one server with a profile

Say you chat from a terminal at your desk and go on from your phone. Both need a server that is
still there when the terminal closes. `up` starts one, or attaches to the one that runs:

```bash
agentchat up --profile work --workspace ~/src/app
agentchat down --profile work
```

A profile is a folder with a `config.json` and, if you like, a `workspace.json`.

| `--profile` | Config from | Sessions in |
|---|---|---|
| `work` | `~/.chakra/profiles/work/` | the same folder |
| `examples/dogfood`, or any path | that folder | `~/.chakra/profiles/dogfood/` |
| either one, with `CHAKRA_PROFILE_FOLDER` set | the variable's folder for a name, that folder for a path | the variable's folder |

| Rule | Detail |
|---|---|
| a flag wins over the profile | `AGENTCHAT_*` variables do too |
| the workspace comes from `--workspace` | a profile can't set it |
| one server runs a profile | `up` attaches to an `agentweb --profile` that you started yourself |
| `up` passes `--workspace`, `--active` and the like to a new server | the server that already runs keeps its own. Another `--workspace` is an error |
| flags after `--` go to agentweb | `agentchat up --profile work -- --access-token s3cret` |
| a profile from an older version, in `~/.agentchat/<name>` | works from there, and a note gives the `mv` command. Stop its server before you move it |
| two folders with one name share sessions | you get a note, or an error while the other one's server runs |

`agentchat --profile work` and `agentchat exec --profile work` use the same setup and sessions with
no server. `up` finds agentweb beside agentchat or on PATH, and `make install` puts both in one
folder. The server's output is in `server.log`, beside the sessions.

### Choose how it behaves with a preset

Say your `work` profile has your keys and your sessions. In one session you want an agent that
writes code, and in another one that reviews it and can't touch a file. A profile says whose agent it
is. A preset says how it behaves, so one profile can run both.

```bash
agentchat --profile work --workspace ~/src/app --preset coding
agentchat --profile work --workspace ~/src/app --preset reviewer
```

| `--preset` | You get |
|---|---|
| `coding` | a prompt for coding, and the [stuck detector](#catch-a-model-that-repeats-itself) |
| `reviewer` | a prompt for reviewing, only the tools that read, git's included, and the stuck detector |
| `mine` | the folder `~/.chakra/presets/mine`. It wins over a built-in of the same name |
| `./presets/mine` | that folder |
| `coding,mine` | both, in order |
| `coding,-stuck` | `coding` without one part |

A preset's folder holds any of these:

| File | What it says |
|---|---|
| `prompt.md` | the prompt |
| `preset.json` | `{"description": "Reviews, can't edit", "tools": "read-only", "maxSteps": 40, "stuck": {}, "toolSearch": {}}` |
| `workspace.json` | [workspace settings](#add-commands-language-servers-and-a-repo-map), such as shell rules and checks |

| Rule | Detail |
|---|---|
| a preset wins over the config | its `maxSteps` replaces the config's |
| prompts add up | the preset's comes first, then the config's `instructions`. `coding,-prompt` leaves only yours |
| lists add up | commands and checks join. A later one with the same name replaces an earlier one |
| the stricter shell rule decides | a preset's `git push origin: allow` loses to your `git push: forbidden` |
| a preset can't turn the shell on | its shell rules count only when your workspace file has a `shell` |
| `read-only` can't be undone by a later preset | only `-tools` drops it |
| a part is a key of the two JSON files, or `prompt` | `-checks`, `-shell`, `-commands` and `-formatters` work too |
| no keys, connections or sandbox settings | those belong to the profile, and a preset with one doesn't load |

`read-only` goes by what each tool says about itself. A command marked `"readOnly": true`, such as the
tests, still runs.

On a server, each new session can pick a preset by name: on the web page, with `/sessions new reviewer`
here, or with `CreateSessionRequest.preset`. A session keeps its preset for good, also after a restart.

### Run headless with `agentchat exec`

`exec` runs one task with no UI and exits, for CI and scripts. It takes every flag below, plus its own.

```
agentchat exec --config agentchat.json --workspace . --approve reversible-auto \
  --output-schema result.schema.json --output-last-message result.json --json \
  -p "The tests fail. Make them pass." > events.jsonl
```

| Flag | Does |
|---|---|
| `-p`, `--prompt` | the task; also `--prompt-file`, the arguments, or stdin |
| `--approve` | required: `ask`, `read-only-auto`, `reversible-auto` or `allow` |
| `--json` | every event as a JSON line; without it, only the final message |
| `--output-schema` | the final answer must be JSON valid against this schema |
| `--output-last-message` | also writes the final message to this file |
| `--save-requests` | writes each model call's exact request to this empty directory, one JSON file per call. `benchmarks/replay` sends one again with something changed. The files have everything the agent read, and no API key. The config needs `connections` |
| `--session <id>` | continues a run; needs `--session-store` |
| `--max-steps` | overrides the config's `maxSteps`. With neither, exec stops at 250, since nobody is there to cancel it |

| Case | exec does |
|---|---|
| the mode would ask about a call | denies it and writes an `ask-denied` line |
| `--output-schema` answer invalid | shows the model the error and retries once |
| `--session-store` set | prints `agentchat exec: session <id>` to stderr |
| a configured server is down at turn start | exits 5 |
| no `--workspace` | reads nothing from your home directory |
| `--workspace` with a skills preset | adds the preset's `~/` folders |
| no `--config` | takes the model from flags |

| Exit | Meaning |
|---|---|
| 0 | done |
| 1 | the turn failed |
| 2 | it hit the step limit |
| 3 | `--output-schema` was set and no answer matched |
| 4 | a turn-end hook stopped the turn and refused its answer |
| 5 | the model connection or an MCP server could not start |
| 64 | bad usage: no `--approve`, no prompt, unreadable schema |

With `--json`, each line is `{"kind", "ts", "payload"}`. `kind` and `payload` match agentweb's Watch frames. `ts` is UTC to the millisecond, such as `2026-11-30T09:00:01.500Z`.

```mermaid
sequenceDiagram
  participant E as agentchat exec
  participant O as stdout
  E->>O: run-start
  loop each model call
    E->>O: runner events, then step
    E->>O: cost
  end
  E->>O: summary, on every exit
```

| Frame | Fields |
|---|---|
| `run-start` | `version`, connection, model, servers, `maxSteps`, approval mode, `env` |
| `cost` | `step`, `scope` (sub-agent; empty for main), `connection`, `usd` |
| `summary` | `modelCalls`, `steps`, `toolCalls`, `toolCallsByName`, `toolCallsDenied` |
| `summary`, continued | `usage`, `usageByConnection`, `usd`, `unpricedCalls`, `exitCode`, `unverified`, `durationMs` |

| Field | Note |
|---|---|
| `env` | `AGENTCHAT_` variables set; empty in a reproducible run |
| `usd` | null without a `price` or reported usage |
| tokens | on the `step` event before each `cost` |
| `summary` counts | include sub-agents and the schema finalize call |
| `toolCallsDenied` | calls the approval mode refused |
| `unverified` | checks the accepted answer didn't pass; the exit code is still 0 |

### Drive a benchmark with `exec`

Each arm is a connection in one config, and `--active` picks it.
[`benchmarks/exec-arms/agentchat.json`](../../benchmarks/exec-arms/agentchat.json) has gpt-5.5 at a reasoning effort, Sonnet, and a llama.cpp model:

```
agentchat exec --config benchmarks/exec-arms/agentchat.json --active gpt-5.5 \
  --approve read-only-auto --max-steps 30 --json -p "..." > run.jsonl
```

| Concern | How |
|---|---|
| pin agentchat | `make install VERSION=v0.4.0` from the repo root (installs agentweb too) |
| why not `go install ...@v0.4.0` | `surfaces/chat/go.mod` keeps relative `replace` lines at its tags |
| what the target does | clones the tag and its mcpkit side by side, then builds |
| `--version` | the tag; else `devel+<commit>`, with `-dirty` for a changed tree |
| installed at a tag | `--version` reports the module version |
| connection `price` | `{"input": 5, "cachedInput": 0.5, "output": 30}`, USD per million tokens |
| no `cachedInput` | cached tokens bill at `input` |

chakra keeps no price table, so a run's prices sit in its config. `usage` has no field for Anthropic's cache writes, which bill above the input rate. So a Sonnet run that writes the cache reports slightly less than it cost.

## Configure it

### Flags

Every flag reads an `AGENTCHAT_` variable too: `--base-url` is `AGENTCHAT_BASE_URL`. An explicit flag beats the variable.

| Flag | Default | Does |
|---|---|---|
| `--profile` | | a folder with the config, or a name under `~/.chakra/profiles`. See [profiles](#keep-one-server-with-a-profile) |
| `--config` | | agentchat JSON config |
| `--url` | | MCP server URL, repeatable, when no config |
| `--base-url` | `http://localhost:1234/v1` | OpenAI-compatible endpoint, when no config |
| `--model` | | model id, when no config |
| `--api-key-env` | | variable holding the model API key |
| `--instructions` | a helpful-assistant prompt | system prompt, when no config |
| `--active` | the config's `active` | chat connection at startup |
| `--persist-config` | off | saves `/provider`, `/approve` and `/compact-at` to `<config>.local.json` |
| `--max-steps` | 0 (the config's `maxSteps`, or [no limit](#there-is-no-step-limit)) | model calls per turn; overrides the config |
| `--max-tree-steps` | 0 (none) | steps across a turn's sub-agent tree; overrides the config |
| `--max-tree-tokens` | 0 (none) | tokens across the sub-agent tree; overrides the config |
| `--max-event-log` | 100000 | in-memory session event log cap; 0 is unbounded |
| `--pictures` | `auto` | images in the terminal: `auto`, `on`, `off` ([Pictures](#pictures-and-diagrams)) |
| `--draw` | | `<language>=<command>` that draws a diagram, repeatable |
| `--session-store` | off | `memory`, `sqlite://`, `redis://` or `postgres://` URL |
| `--connect` | | attaches to the chakra server at this URL |
| `--token` | | the server's access token; needs `--connect` |
| `--stop-key` | `ctrl+x` | the key that stops a turn in the TUI and the notebook, such as `alt+s` or `f2`. `AGENTCHAT_STOP_KEY` in a shell profile sets it for good |
| `--session` | | run id to create or resume; needs `--session-store`. With `--connect`, the server's session to open |
| `--ui` | `auto` | `auto`, `tui`, `notebook` or `plain` |
| `--notebook-max-lines` | 20 | rows the notebook prompt grows to |
| `--context-window` | 0 | tokens; adds a `N% context left` gauge |
| `--no-color` | off | no ANSI styling on any surface |
| `--offload-threshold` | 0 (off) | offloads tool results at or over N bytes |
| `--blob-dir` | beside the SQLite file | where images and big results go, as `<dir>/<session id>/blobs/`; needs `--session-store` |
| `--compact-tokens` | 0 (off) | summarizes the history head past N tokens |
| `--compact-keep-recent` | 6 | messages kept verbatim when compacting |
| `--memory` | off | `remember`, `recall`, `forget` tools, in-memory store |
| `--memory-inject-summary` | off | prepends a scratchpad summary each turn |
| `--memory-summary-max-items` | 0 (all) | newest N notes in that summary |
| `--memory-summary-max-chars` | 0 (no cap) | summary length cap |
| `--memory-embed-model` | | semantic recall; empty uses substring match |
| `--memory-embed-url` | `http://localhost:1234/v1` | `/embeddings` endpoint |
| `--memory-embed-api-key-env` | | variable holding the embeddings key |
| `--memory-embed-dim` | 1536 | pgvector width on a postgres store |
| `--memory-inject-recall` | off | injects notes relevant to each message |
| `--memory-recall-top-k` | 5 | notes that recall injects |
| `--memory-recall-min-score` | 0 (no floor) | drops recalled notes below this score |
| `--memory-session-scoped` | off | one scratchpad per session; needs `--session-store` |
| `--workspace` | off | file tools in these roots; repeatable, first is primary |
| `--workspace-exclude` | built-in list | directories `list_files` and `search_files` skip |
| `--no-checkpoint` | off | no snapshot before writes, so no `/undo` |
| `--checkpoint-store` | the first root | where snapshots live |
| `--workspace-config` | | commands, language servers, repo map (below) |
| `--preset` | | [how the agent behaves](#choose-how-it-behaves-with-a-preset), such as `coding` or `reviewer` |
| `--exporter` | off | telemetry: `stdout`, `otlp` or `auto` |
| `--otlp-endpoint` | `localhost:4317` | OTLP gRPC collector |

| Feature | Behavior |
|---|---|
| telemetry spans | `agent.turn`, `agent.step`, `agent.tool`, in one trace with client and server |
| telemetry logs | slog, to the same collector; the transcript always renders |
| `model.backup` | retries a cleanly failed call once on the backup |
| after a failover | the primary sits out a cooldown; `/health` shows it |
| a stream with output | is never replayed |

### Name every model as a connection

```mermaid
flowchart LR
  A[active] --> big["big: openai gpt-5.5"]
  R["agentRoles"] -->|large| big
  R -->|small| mini["mini: openai gpt-5.4-mini"]
  SR["stepRoutes, fromStep 2"] --> mini
  EM[embedder] --> embed["embed: ollama"]
```

```json
"connections": {
  "active": "big",
  "embedder": "embed",
  "connections": {
    "big":      { "type": "openai", "model": "gpt-5.5", "apiKeyEnv": "OPENAI_API_KEY", "temperature": false },
    "mini":     { "type": "openai", "model": "gpt-5.4-mini", "apiKeyEnv": "OPENAI_API_KEY" },
    "deepseek": { "baseUrl": "https://api.deepseek.com/v1", "model": "deepseek-chat", "apiKeyEnv": "DEEPSEEK_API_KEY", "responseSchema": false },
    "local":    { "type": "llamacpp" },
    "embed":    { "type": "ollama", "model": "nomic-embed-text", "dim": 768 }
  },
  "agentRoles": { "small": "mini", "large": "big" },
  "stepRoutes": [{ "fromStep": 2, "connection": "mini" }]
}
```

| Role field | Picks | Required |
|---|---|---|
| `active` | the chat connection; `/provider <name>` switches it | yes |
| `connections` | name to endpoint | yes |
| `embedder` | semantic memory's embedder; not `anthropic`; set `dim` | no |
| `agentRoles` | a connection per agent hint: `small`, `medium`, `large` | no |
| `stepRoutes` | step ranges on another connection (below) | no |

| Agent | Runs on |
|---|---|
| hinted, role set | its role |
| hinted, role unset or lacking `vision` it asks for | the next larger role |
| no hint | `active`, which agentweb's header picker also switches |

| Connection field | Does |
|---|---|
| `type` | a built-in endpoint; sets the base URL |
| `baseUrl` | API root with version prefix; overrides `type` |
| `model` | model id on every request; optional for `llamacpp` |
| `apiKeyEnv` | variable holding the key; omit for local servers |
| `maxTokens` | reply cap; without it most providers stop at 4096 |
| `temperature` | `false` if the model refuses one; `true` to send on `openai-responses`, or on the gateway's `anthropic` api |
| `responseSchema` | `false` if the endpoint refuses the `json_schema` format |
| `reasoningEffort` | `low`, `medium`, `high`; `gemini-native` adds `minimal`, `none` |
| `thinkingHint` | `{"openTag", "closeTag"}` for inline reasoning |
| `vision` | the model takes images; read only by `agentRoles` |
| `images` | `false` sends images as a note line |
| `audio` | `true` sends wav or mp3 as `input_audio` |
| `dim` | embedding width, for the `embedder` |
| `price` | USD per million tokens, for `exec --json` cost frames |
| `compactAt` | tokens the conversation may reach on this model before older messages are summarized, in place of `compaction.maxTokens`. Negative is off. The count is an estimate, so set `contextWindow` too, or leave room below the model's window |
| `contextWindow` | the most tokens one call to this model can hold. Compaction then starts early enough to fit, however high the limit is |
| `idleTimeoutSec` | seconds a call may go without a byte from the server before it is sent once more, and then fails. 0 is ten minutes, and no limit on `lmstudio`, `llamacpp`, `vllm` and `ollama`. Negative is no limit |
| `editTools` | edit tools for this model, in place of the workspace file's `editTools` (same values) |
| `api`, `entra` | `databricks-unity-ai-gateway` only (below) |

| `type` | Wire |
|---|---|
| `openai`, `openrouter`, `litellm`, `lmstudio` | OpenAI chat completions |
| `gemini` | Gemini's OpenAI-compatible endpoint |
| `openai-responses` | OpenAI Responses API |
| `anthropic` | Anthropic Messages |
| `gemini-native` | Gemini's own API |
| `llamacpp`, `vllm`, `ollama` | their own providers |
| none, with `baseUrl` | OpenAI chat completions |

| Setting | Suits | Then |
|---|---|---|
| `responseSchema: false` | DeepSeek | `json_object`, schema in the system message, Runner validates |
| `images: false` | llama.cpp with no vision projector | images go as a note line |
| default | most models | images sent; audio goes as a note line |
| `temperature: false` | OpenAI reasoning models on `openai` | no temperature sent |
| `reasoningEffort` | reasoning models on `openai-responses` | the effort level |
| `reasoningEffort` on `gemini-native` | Gemini 3 | thinking level; `none` skips thought summaries |
| `vllm` through iplane | iplane deployments | `baseUrl` is iplane, `model` the deployment's |

A refused image reads `[image/png, 12 KB: not sent, this connection takes no images]`. `ConnectionsConfig` and `ConnectionConfig` in `host/connections.go` have the full contract.

### Route steps to another model

`/provider` switches whole turns. `stepRoutes` switches steps inside a turn, such as planning on the active model and continuing on a cheaper one.

```json
"stepRoutes": [{ "fromStep": 2, "toStep": 6, "connection": "mini" }]
```

| Rule | Effect |
|---|---|
| steps count from 1 each turn | `fromStep: 2` leaves the first call on `active` |
| `toStep` | bounds a route; the first covering route wins |
| no route covers a step | the step runs on `active` |
| each switch | starts a cold prompt cache, so prefer a few long ranges |
| reporting | per connection on `TurnResult.UsageByModel` and the `step` event |

A routed turn prints a dim `↳ step 2 on mini` line after each step.

### There is no step limit

Say you ask for a big change, and the agent needs 300 model calls for it. You can see what it does, and
`Ctrl-C` stops it. So a session in the terminal or on the web has no step limit, and the model hears
nothing about steps running out. Set `maxSteps` when you want a limit.

| Turn | Limit when `maxSteps` isn't set |
|---|---|
| in the terminal or on a web page | none, and the stuck detector is on |
| `agentchat exec` | 250 model calls |
| a sub-agent of a session without a limit | 250 model calls |

`"maxSteps": -1` means no limit everywhere but in sub-agents. A run with a limit tells the model how many
steps it has left in the last quarter.

### Catch a model that repeats itself

A small model can call the same tool with the same arguments again and again. A `stuck` block turns on
the stuck detector for the main agent. It is already on in a session with [no step
limit](#there-is-no-step-limit), and the block changes its settings:

```json
"stuck": { "repeats": 3, "policy": "collapse" }
```

On a match agentchat prints a dim `⟲ stuck:` line, and the policy shapes the next call:

| `policy` | The next call |
|---|---|
| `note` (default) | gets a system message about the repeat |
| `collapse` | sees one copy of the repeated steps |
| `drop-tools` | is offered the tools minus the repeated ones |
| `stop` | never happens; the turn ends with an error |

`alternations`, `errors`, `window` and `windowRepeats` set the other checks (`host/README.md`).

### Databricks Unity AI Gateway

The gateway serves several model families from one Databricks workspace.

```json
"dbx-claude": {
  "type": "databricks-unity-ai-gateway",
  "baseUrl": "https://adb-1234567890.12.azuredatabricks.net",
  "api": "anthropic",
  "model": "system.ai.claude-sonnet-4-5",
  "maxTokens": 8192,
  "entra": { "kind": "workload-identity" }
}
```

| `api` | Path | Wire |
|---|---|---|
| `openai` | `/ai-gateway/mlflow/v1` | chat completions |
| `openai-responses` | `/ai-gateway/openai/v1` | Responses API |
| `anthropic` | `/ai-gateway/anthropic` | Messages |
| `gemini` | `/ai-gateway/gemini/v1beta` | the `gemini-native` provider |

| Credential | Source |
|---|---|
| `apiKeyEnv` | a personal access token; a scoped one needs `ai-gateway` with full access, and read access answers 403 |
| `entra.kind` | `client-secret`, `certificate`, `workload-identity`, `managed-identity` |
| `tenant`, `clientIdEnv`, `clientSecretEnv`, `tokenFileEnv` | fall back to the `AZURE_*` variables |
| `certificateFile`, `certificateKeyFile` | for `certificate` |
| managed identity endpoint | `IDENTITY_ENDPOINT`, `IDENTITY_HEADER`, else instance metadata |
| `entra.resource` | defaults to Azure Databricks |
| `entra.authority` | overrides `https://login.microsoftonline.com` |

| Concern | Behavior |
|---|---|
| `AZURE_*` fallbacks | `AZURE_TENANT_ID`, `AZURE_CLIENT_ID`, `AZURE_CLIENT_SECRET`, `AZURE_FEDERATED_TOKEN_FILE` |
| managed identity endpoint | never read from the config |
| credentials | a bearer token on every wire |
| Entra refresh | before expiry, and once after a 401 |
| GPT reasoning on `openai-responses` | kept across steps; history resent with encrypted reasoning |
| temperature on `openai-responses` and `anthropic` | sent only with `temperature: true`; Claude 4.7 and later refuse one |
| several Apps | share one `host.DefaultProviderBuilder` provider via `host.WithProvider` |

The tests run against fakes. A tool turn on the `openai` api also passed on a real workspace with a personal access token. Databricks Free Edition serves only open models, such as `system.ai.gpt-oss-120b`, and only on that api. Check one call before relying on Entra. `make responses-live` runs a tool turn on a real workspace (`connection/responses_live_test.go`).

### Authenticate to servers

| `auth.type` | Flow | Fields |
|---|---|---|
| `bearer` | static token | `tokenEnv` |
| `client-credentials` | OAuth machine to machine | `clientIdEnv`, `clientSecretEnv`, `scopes` |
| `oauth` | browser login with PKCE | `clientIdEnv` (optional), `clientSecretEnv`, `scopes` |

| Concern | `client-credentials` | `oauth` |
|---|---|---|
| discovery | PRM and authorization server | same, plus PKCE |
| tokens | cached and refreshed | cached and refreshed |
| empty `scopes` | the server's PRM `scopes_supported` | follows the 401 challenge |
| no `clientIdEnv` | | self-registers through DCR |
| when it runs | at connect | on the first 401 |
| unfinished login | | server waits at `needs-login` |
| `allowInsecure: true` | permits an `http://` authorization server | same |

### Load skills from servers

| Server field | Effect |
|---|---|
| `"skillsMode": "catalog"` (default) | names and descriptions, plus a `load_skill(name)` tool |
| `"skillsMode": "eager"` | full bodies in the system prompt |
| `"skills": false` | no skills from this server |

The host verifies each skill's digest. SEP-2640 forbids fetching a skill ahead of need, so `eager` is opt-in.

## Give it a workspace

`--workspace <dir>` adds file tools confined to that directory, plus a checkpoint before each write.

```bash
go run . --config chat.json --workspace ~/code/project
```

| Tool or command | Does |
|---|---|
| `read_file`, `edit_file`, `write_file`, `list_files`, `search_files` | file tools inside the roots |
| approval prompt | shows an edit as a diff |
| `/undo` | restores files to the last turn's start; repeat to step back |
| `/checkpoints` | lists restore points |
| `/add-dir <path>` | adds a root for files, exec, git, the language servers, `AGENTS.md` and `roots/list` |

**Name the directory.** There is no default root. A model can take instructions from content it reads, so an unnamed root would turn an injected instruction into a write there.

`/add-dir` resolves a relative path from the first root, needs a `--workspace` root, and lasts until exit.

### Add commands, language servers and a repo map

`--workspace-config <file.json>` adds what no flag can express. It applies only with `--workspace`, and it has no roots of its own.

```bash
go run . --config chat.json --workspace ~/code/project \
  --workspace-config workspace.json
```

```json
{
  "repoMap": true,
  "languageServers": [
    { "command": ["gopls"], "extensions": [".go"], "languageId": "go" }
  ],
  "exec": {
    "sandbox": "platform",
    "commands": [
      {
        "name": "test",
        "argv": ["go", "test", "-race"],
        "description": "Run the Go tests for the named package paths, e.g. ./host/...",
        "args": { "max": 3, "match": "\\./[\\w./-]*(\\.\\.\\.)?", "paths": true },
        "readOnly": true,
        "timeout": "5m"
      }
    ]
  }
}
```

| Field | Adds |
|---|---|
| `exec.commands` | one `run_<name>` tool per entry |
| `exec.sandbox` | `platform` (default) or `unconfined` |
| `exec.network` | `{"allow": [hosts], "ask": true}` through a local proxy |
| `exec.shell.rules` | a `shell` tool, and which commands it runs, asks about or refuses (below) |
| `exec.shell.processes` | `exec_command`, `write_stdin`, `list_processes`, `kill_process` |
| `exec.timeout`, `exec.maxOutput` | defaults `2m` and 1 MiB per stream |
| `exec.inlineOutput` | bytes of each stream the model sees in a result; default 32 KiB, or all of it with offloading. Negative means all of it |
| `exec.formatters`, `exec.checks` | commands that run after each file edit; their output joins the edit's result (below) |
| `exec.checkSwitch` | `set_checks`, so the model can switch a check off and back on |
| `exec.writePaths`, `exec.denyRead`, `exec.denyEnv` | override the defaults; `[]` means none |
| `instructions` | how `AGENTS.md` and the like load: `{"preset": "codex", "maxBytes": 65536}`, or `{"off": true}` for none. The presets are `chakra` (default), `codex`, `claude` and `cursor`, and [`ext/agentsmd`](../../ext/agentsmd/README.md) lists the other fields |
| `languageServers` | diagnostics after each edit, `goto_definition`, `find_references` |
| `repoMap` | a ranked repository map in the system prompt |
| `readOnly` | `true` leaves only the tools that change nothing. It drops the writing file tools, the shell, commands without `readOnly`, formatters, checks and git's writes, and turns on the read-only git tools. An MCP server's tools aren't filtered |
| `editTools` | `["edit_file"]`, `["apply_patch"]`, or both (default). `"edit_ranges"` in place of `"edit_file"` also takes line ranges and inserts, which gpt-5.5 uses well and deepseek-chat hardly uses (`ext/files/README.md`). A connection's own `editTools` wins |
| `plan` | `update_plan`, a checklist that survives compaction |
| `slots` | named notes on every call (below) |
| `git` | `git_status`, `git_diff`, `git_log`, and `/diff` |
| `practices`, `practiceSet` | checks the agent's answer has to pass (below) |
| `skills` | local skill folders (below) |

| Command entry field | Rule |
|---|---|
| `argv` | an argv, not a shell string; `argv[0]` resolves on PATH at start |
| `dir` | defaults to the first root |
| `args.max`, `args.match` | trailing arguments, each matching `match` end to end |
| `args.paths` | each argument must name a path inside a root |
| no `args` | the tool takes no arguments |
| `readOnly` | auto-allowed under `read-only-auto` and above |
| `reversible` | auto-allowed under `reversible-auto` |
| neither | treated as destructive; always asked |
| `allowNetwork` | network on for this command |
| `timeout` | Go duration; overrides `exec.timeout` |

This `exec` section runs `gofmt` on each Go file the agent edits, then vets its package:

```json
"exec": {
  "formatters": [{ "name": "gofmt", "argv": ["gofmt", "-w", "{file}"], "extensions": [".go"] }],
  "checks": [{ "name": "vet", "argv": ["go", "-C", "{dir}", "vet", "."], "extensions": [".go"] }]
}
```

| Formatter or check field | Rule |
|---|---|
| `argv` | `{file}` is the edited file and `{dir}` its directory, relative to `dir` |
| `dir` | defaults to the first root; a file outside it is skipped |
| `extensions` | the files that trigger it; absent means every file |
| `timeout` | Go duration; overrides `exec.timeout` |
| order | formatters, then checks, then the language server |

`go -C {dir} vet .` works in a repository with several modules, and `go vet {dir}` works only in
the module at `dir`. `ext/exec/README.md` lists what a check reports.

These shell rules let the agent read git history, ask before a push, and never force one:

```json
"exec": {
  "shell": {
    "rules": [
      { "prefix": ["git", ["status", "diff", "log"]], "decision": "allow" },
      { "prefix": ["git", "push"], "decision": "prompt", "justification": "publishes commits" },
      { "prefix": ["git", "push", "--force"], "decision": "forbidden", "justification": "rewrites shared history" }
    ]
  }
}
```

| Shell rule field | Rule |
|---|---|
| `prefix` | the command's first words; a list at one position means any of them |
| `decision` | `allow` runs under `read-only-auto` and above, `prompt` asks, `forbidden` refuses under every mode |
| `justification` | the reason shown when it asks or refuses |
| `match`, `notMatch` | example commands, checked at startup |
| two rules match | the longest prefix wins, then the stricter decision |
| no rule matches | it asks |

| Rule | Detail |
|---|---|
| the model picks a tool | it never composes a command line, except for `shell` and `exec_command` |
| `argv[0]` resolves from agentchat's start directory | write `["sh", "scripts/foo.sh"]`, not `["scripts/foo.sh"]` |
| `platform` sandbox | macOS `sandbox-exec`, Linux bwrap; no backend fails startup |
| `unconfined` | for a process already isolated, such as a container |
| sandbox defaults | network off, build caches writable, credentials unreadable |
| output to the model | 32 KiB per stream |
| with offloading | the store keeps all output; in the session's blobs, see `--blob-dir` |
| `processes: {"detach": true}` | `exec_command` may outlive the session |
| `apply_patch` | multi-file `*** Begin Patch` format (`ext/files/README.md`) |
| `git: {"review": true}` | a `review` tool and `/review` |
| `git: {"mutations": true}`, `"worktreeDir"` | commit, branch and worktree tools (`ext/git/README.md`) |
| `git`, after each turn | a line saying what the turn changed |
| unknown fields | fail at startup, so a misspelt `readOnly` can't slip by |

`examples/dogfood/workspace.json` is a working file for this repo.

`ext/exec/README.md` covers the network proxy and processes in full.

### Require a check before "done"

```json
"practices": [{"name": "tests-pass-before-done", "kind": "command_passes",
               "with": {"command": "test"}, "onFail": "continue",
               "prompt": "Run the tests before you finish."}]
```

The agent answers, and agentchat runs `exec.commands`' `test` entry. If it fails, the agent gets the
end of the output and keeps working.

| Practice field | Meaning |
|---|---|
| `name` | what the agent and the surfaces call it |
| `kind` | `command_passes`: the command exits 0 |
| `with.command`, `with.args` | an `exec.commands` name, and arguments its `args` rule permits |
| `{file}`, `{dir}` in `with.args` | runs once for each changed file or directory, as in `exec.checks` |
| `with.extensions` | only changed files with one of these endings count, e.g. `[".go"]` |
| `with.quiet` | printing anything is a failure; `gofmt -l` needs it, since it exits 0 either way |
| `when` | `turn_end`, the default and the only value |
| `onFail` | `continue` (default) sends the agent back; `report` only marks the answer |
| `maxRefusals` | times per turn it sends the agent back; default 3 |
| `prompt` | a line for the system prompt |
| `off` | `true` leaves the practice out; only `name` is needed |

`"practiceSet": "coding"` adds two practices by name. If the project has no command
of that name, the practice is left out.

| Practice | Command it runs |
|---|---|
| `tests-pass` | `test` |
| `format-clean` | `format_check` |

Say your tests take a package path, and you don't want the format check. An entry with the same name
replaces the set's:

```json
"practiceSet": "coding",
"practices": [
  {"name": "tests-pass", "kind": "command_passes",
   "with": {"command": "test", "args": ["{dir}"], "extensions": [".go"]}},
  {"name": "format-clean", "off": true}
]
```

| Case | What happens |
|---|---|
| the turn changed no files | the command doesn't run; a change made through the shell counts |
| a workspace folder is outside git | the command runs on every answer; with `{file}`, `{dir}` or `extensions` it can't run |
| only ignored files changed | counts as no change |
| it still fails at the limit, or on the last step | the answer is accepted and marked unverified |
| a timeout, or exit 126 or 127 | couldn't run: marked unverified, never sent back |
| unverified | a line under the answer; `exec` exits 0 and has `unverified` in its summary |
| approval | none; the operator wrote the command, and the sandbox applies |

### Keep state in slots

```json
"slots": [{"name": "facts", "mode": "append", "maxBytes": 3000,
           "description": "commands, paths and constraints you'll need again"}]
```

| Slot field | Meaning |
|---|---|
| `name` | the slot's name |
| `mode` | `replace` (default), or `append`: a line per write, oldest dropped |
| `maxBytes` | cap; default 2000 |
| `description` | what the model reads about the slot |

| Fact | Detail |
|---|---|
| writer | the model, with `write_slot` |
| visibility | every call, so slots survive compaction |
| with `plan` on | a `plan` slot that only `update_plan` writes |
| on resume | restored from the run's event log |

### Pick skill folders

With `--workspace`, skills in `<folder>/<name>/SKILL.md` join the catalog beside each server's.

```json
{"skills": {"dirs": [".agents/skills", "~/my-skills"]}}
```

| `skills` | Folders |
|---|---|
| absent | `.agents/skills` and `.claude/skills` in each root, plus `~/.agents/skills` |
| `"preset": "codex"` | `.agents/skills`, `~/.agents/skills` |
| `"preset": "claude"` | `.claude/skills`, `~/.claude/skills` |
| `"dirs": [...]` | replaces the list; `[]` reads none |

A relative folder is read under every workspace root. A skill's folder can be a symlink. In a repository, the link can't lead out of the workspace root. A skill found in several folders with the same files shows once.

### Read what you keep for another agent

`from` in the workspace file reads your home folder for other coding agents. agentweb takes it too.

```json
{"from": ["claude", "codex"]}
```

| `from` | Instructions | Rules | Skills |
|---|---|---|---|
| `claude` | `~/.claude/CLAUDE.md` | `~/.claude/rules` | `~/.claude/skills` |
| `codex` | `~/.codex/AGENTS.override.md`, else `~/.codex/AGENTS.md` | none | `~/.agents/skills`, `~/.codex/skills` |
| `copilot` | `~/.copilot/copilot-instructions.md` | none | `~/.copilot/skills` |
| `cursor` | none, since Cursor keeps them in its settings | none | `~/.cursor/skills` |

| Behavior | Detail |
|---|---|
| copies | none; an edit there applies here too |
| order | your files come before the repository's, and the repository's apply where they disagree |
| `--instructions off` | leaves out the instructions and rules, and keeps the skills |
| hooks, permissions, MCP servers | not read, since they run code or widen access |
| privacy | the text goes to the active model's provider |
| loading a skill | asks when the skill lists `allowed-tools`. A plain one loads unasked under `read-only-auto`, like any file the agent reads |

## Use it

### Slash commands

| Command | Does |
|---|---|
| `/tools` | lists the merged tool set |
| `/history` | shows the conversation |
| `/memory` | shows working memory |
| `/health` | shows the failover state |
| `/approve [mode]` | shows or sets `allow`, `reversible-auto`, `read-only-auto`, `ask`; the status line shows the mode on every client |
| `/provider [name]` | lists or switches connections |
| `/compact-at [150k \| off]` | shows or sets how many tokens the conversation may reach before older messages are summarized, for the active connection. It works during a turn |
| `/servers`, `/mcp` | server panel: `enter` reconnects, `t` lists tools, `l` logs in |
| `/servers reconnect <name>` | retries one server |
| `/servers tools <name>` | lists one server's tools |
| `/servers login <name>` | reruns the OAuth flow |
| `/tasks`, `/tasks cancel <id>` | lists or stops background tasks |
| `/session` | shows the active session id |
| `/sessions` | recent sessions, newest first |
| `/sessions more`, `/sessions find <text>` | pages older sessions; searches by id |
| `/sessions <id>`, `/resume <id>` | resumes a session |
| `/sessions new [preset]`, `/sessions rename <id> <title>`, `/sessions delete <id>` | with `--connect` |
| `/fork [new-id]` | forks the current session |
| `/add-dir <path>` | adds a workspace root |
| `/undo`, `/checkpoints` | with `--workspace` |
| `/diff`, `/review` | with `git` in the workspace file |
| `/show [n]` | shows result `n` of a tool whole, or the last one |
| `/keys` | prints the key cheatsheet |
| `/quit`, `/exit` | exits |
| `/d`, `/c` | during elicitation: decline, cancel |

`ctrl+c` cancels the running turn in `plain`, and quits the other two. There `ctrl+x` stops the turn (`--stop-key`), and `esc` does too in the TUI. `/servers` opens as an overlay, except in `plain`. Sessions sort by recency, except on redis, which lists them in SCAN order.

### Tool results

A result starts as about 10 lines, drawn by its type, as [agentweb does](../web/ts/README.md#tool-results):

```
⚙ picture({})
  ✓ picture
    dot · image/png · 70 B
    http://localhost:8090/chakra.web.v1.HostService/blobs/sha256:6b7f…
⚙ logs({})
  ✓ logs
    row 0
    …
    … /show 4 has the rest
```

An image or another file has a link:

| Session | Link |
|---|---|
| `--connect` | the file's address on the server |
| `--connect` and `--token` | none at first, since a browser has no token there. `/show <n>` downloads the file and links to it |
| in this terminal | a copy in a private temporary folder |

agentchat leaves the copies there when it exits, and the system deletes them later. An SVG or a web page is
saved as `.txt`, because it could run scripts when it opens from disk.

### Pictures and diagrams

An image shows in place in some terminals, above its link:

| Terminal | Shows images |
|---|---|
| Ghostty, Kitty, iTerm2 3.7 or later | yes |
| one of those in tmux | after `tmux set -g allow-passthrough on` |
| others, or an image over 8 MB | no, only the link |

`--pictures on` tries it in a terminal that isn't in the table. `--pictures off` shows only links.

A Mermaid block in a reply, or an SVG from a tool, becomes a picture with two links:

```
picture file:///…/9762f49553aa0746.png
source file:///…/99b3d9299e94b790.txt
```

Without images in the terminal, a reply shows the Mermaid source and then the links.

| Diagram | Drawn by |
|---|---|
| `mermaid`, `svg` | a Chrome, Chromium or Edge on this machine, in the background and with no network |
| any other language | the command that `--draw` gives it |

`--draw` can be repeated, and its command goes before Chrome. `{in}` is a file with the source, and
`{out}` is the PNG to write:

```
agentchat --draw 'dot=dot -Tpng {in} -o {out}' --draw 'mermaid=mmdc -i {in} -o {out}'
```

### Keys

A help bar sits under the status line. `?` on an empty prompt expands it, and in the notebook's NAV mode `?` always toggles it. One `key.Binding` set generates the bar, the `?` view and `/keys`, so they match what the surface handles.

| Key | Action |
|---|---|
| `←` / `→` | char back / forward |
| `ctrl+←` / `ctrl+→`, `alt+←` / `alt+→`, `alt+b` / `alt+f` | word back / forward |
| `ctrl+a` / `ctrl+e`, `Home` / `End` | start / end of line |
| `ctrl+w` / `alt+d` | delete previous / next word |
| `ctrl+k` / `ctrl+u` | delete to end / start of line |
| `ctrl+home` / `ctrl+end`, `alt+<` / `alt+>` | start / end of input |
| `↑` / `↓` | command history |
| `Tab` / `Enter` / `ctrl+c` | complete / send / quit |
| `ctrl+x` | stop the running turn; `--stop-key` changes it. `esc` works too in the TUI |
| `ctrl+o` | raw markdown |

`alt+*` keys need the terminal to send Option as Meta. The `ctrl+*` keys work without it.

| Notebook key | Mode | Action |
|---|---|---|
| `esc` | INS (default) | enter NAV |
| `↑↓`, `jk` | NAV | move the cell cursor |
| `space` | NAV | fold or unfold a cell. A cell with a shortened result first shows it whole |
| `g` / `G` | NAV | jump to the ends |
| `esc`, `i` | NAV | back to INS |
| `pgup` / `pgdn`, wheel | both | scroll |
| `↑` / `↓` | INS | prompt lines, then history, then scroll |
| `ctrl+j`, `shift+enter`, `alt+enter` | INS | newline |

Cells fold one by one: the assistant text, each tool call, and command lines. Parallel tool calls share one cell. The prompt box grows with its lines up to `--notebook-max-lines`, then shrinks back.

### Status line

Both TUI surfaces show `model <active> · session <id> · ctx <in>↑ <out>↓ tok`. The counts come from the last turn's `Usage`, and the line never enters scrollback.

`--context-window` adds a `N% context left` gauge, since a full context fails silently.

### Elicitation

Prompts render inline from the schema. Enums become numbered choices, booleans y/n, and required fields re-prompt. Every answer takes `enter`. A y/n question asks again on any other text.

```
⚙ log_service({"car":"honda"})

? What was the mileage at service time?
  mileage (integer): 42000
  ✓ log_service: recorded at 42000 miles
```

## Automate it

### Events, injection and triggers

```mermaid
flowchart LR
  S["server event stream"] --> P[injection policy]
  D["App.Deliver"] --> P
  P -->|next turn| I["system messages,<br/>priority-ordered"]
  S --> T[trigger policy]
  D --> T
  T -->|match| PT["proactive turn,<br/>labelled"]
  K["task completes"] --> D
```

```json
"servers": [{ "id": "grocery", "url": "...",
  "events": [{ "name": "cart.changed",
    "hint": { "priority": "high",
              "aggregate": { "windowMs": 2000, "strategy": "merge" },
              "template": "the cart now holds {{count}} items" } }] }],
"triggers": [{ "event": "cart.changed",
  "filter": { "count": "2" },
  "instructions": "The cart changed. Offer one recipe suggestion.",
  "label": "recipe-pitch", "cooldownSec": 300 }]
```

| Policy | Rule |
|---|---|
| injection | buffers per hint: `merge`, last-wins or debounce windows |
| injection | renders through `template`, joins the next turn under a budget |
| injection | sensitive events wait for consent |
| injection | config hints override server-advertised ones |
| trigger | a binding fires once |
| trigger | fires again only after the user engages and `cooldownSec` passes |
| trigger | a session budget applies on top |
| trigger | servers may suggest triggers; the host decides |

Both policies live in the agent module, and an embedder can replace either.

| Event field | Does |
|---|---|
| `arguments` | subscription arguments the event's `inputSchema` declares |
| same name, other `arguments` | a second subscription, with its own window and `hint` |
| a refused argument | shows as a startup warning |
| server `onConnect` | setup tool calls, in order, before any stream opens |

```json
"servers": [{ "id": "rooms", "url": "...",
  "onConnect": [{ "name": "attach", "arguments": { "room": "lobby" } }],
  "events": [{ "name": "room.event", "arguments": { "room": "lobby" } }] }]
```

| Case | Behavior |
|---|---|
| an `onConnect` call fails | none of the server's streams open; a warning prints |
| a stream drops | the calls rerun, then the stream reopens at its cursor |
| `onConnect` calls | must be safe to repeat; skip the approval gate |
| `App.Deliver` | feeds a webhook, queue or timer event through the same policies |
| streamed and delivered events | one goroutine consumes both, so no overlapping proactive turns |
| a delivered event's hint | `agent.MetaKeyContextHint` in its `Meta`; config `hint` wins |

### Let the model manage its own events

`metaTools: true` offers the model `subscribe_events`, `unsubscribe`, `list_subscriptions`, `create_trigger`, `remove_trigger`, `list_triggers`, `list_tasks` and `cancel_task`. Only that field offers them. Configured events and triggers subscribe without offering the tools.

```
> email me whenever a user is created
⚙ subscribe_events({"server":"crm","name":"user.created"})
⚙ create_trigger({"event":"user.created","instructions":"send a welcome email","label":"welcome"})
Done — I'll email new users.
  (later, a user is created)
· trigger: welcome
⚙ send_email({"to":"ada@example.com"})
Sent a welcome email to ada@example.com.
```

Task completions are `task.completed` events, so "tell me when the build finishes" uses the same tool.

### Background tasks

| `taskGraceSec` | A task-backed call |
|---|---|
| 0 (default) | runs inline 10s, then detaches |
| positive | runs inline that long, then detaches |
| negative | waits inline forever |

| Stage | What happens |
|---|---|
| detach | the model gets "moved to background", and the turn finishes |
| input pause | still prompts you |
| completion | prints `· task <id> completed: ...` |
| next turn | the outcome joins as `task.completed` context |
| a trigger on `task.completed` | the agent speaks up at once |

## Try the in-repo examples

Each assumes a local OpenAI-compatible model on `localhost:1234`.

| Example | Run | Shows |
|---|---|---|
| `examples/skills` (port 18099) | `go run . --model <m> --url http://localhost:18099/mcp` | skill discovery and digests |
| `examples/auth` | `auth: {"type": "bearer", "tokenEnv": ...}` with its token | a bearer token on every call |
| `examples/tasks-v2` | call `confirm_delete` or `multi_input` | task polling, status lines, input pauses |

In `tasks-v2`, agentchat polls a task-backed call to its end and honors poll hints. Status changes print as dim `· task <id>: <status>` lines. Ephemeral MRTR and task pauses share the elicitation prompts.

## Test it

Tests drive real in-process mcpkit servers with a scripted `chakratest.StubProvider`, with no network and no model. Scripted stdin exercises the elicitation UI. Before a release, run the session above against lmstudio by hand.
