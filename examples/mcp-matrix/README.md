# mcp-matrix

Prints which MCP features each model can use, end to end. mcpkit shows how to build each feature,
and this shows models using it. It is mission #487's exercise.

```
make mcp-matrix                                    # the stub column, as CI runs it
make mcp-matrix LIVE="gemini-flash qwen-local"     # a column per connection
make mcp-matrix LIVE=gemini-flash REPEATS=3        # three runs per cell
make mcp-matrix WIRE="stateless legacy"            # a column per model on each MCP wire
```

Run these from the repo root. `LIVE` names connections in an agentchat config,
`~/.agentchat/exercise-agents.json` by default, the same file `examples/agents` reads. Set
`MATRIX_PROFILE` to use another.

```
case                        stub   gemini-flash-lite   qwen3-4b
tool-call/text              pass   pass                pass
tool-result/image           pass   pass                FAIL: the connection takes no images
tool-result/resource-link   pass   pass                pass
resource/read               pass   pass                FAIL: never called read_resource
prompt/get                  pass   pass                FAIL: no code in the tool result. The model called get_prompt {"name": "team_access_code", ...
elicitation/mrtr            pass   pass                pass
task/elicit                 pass   pass                pass
task/background             pass   pass                pass
skills/load                 pass   pass                pass
skills/list-changed         pass   pass                pass
```

| Row | What reaches the model |
|---|---|
| `tool-call/text` | a tool's text result |
| `tool-result/image` | an image a tool returns |
| `tool-result/resource-link` | a resource link's URI |
| `resource/read` | a resource's text, read through the host's `read_resource` tool |
| `prompt/get` | a prompt's text, fetched through `get_prompt` with the argument the task names |
| `elicitation/mrtr` | a value the user types when the tool asks for it mid-call (SEP-2322) |
| `task/elicit` | a value the user types when a task stops in `input_required` to ask for it |
| `task/background` | a task-backed call's result, after the call moved to the background |
| `skills/load` | a server skill's body, read through `load_skill` |
| `skills/list-changed` | a skill's new body, after the server sent `resources/list_changed` |

Sampling has no row. SEP-2577 deprecates it in the 2026-07-28 spec.

## The live columns

The mission tracks three real connections: `gemini-flash-lite`, `haiku` and `qwen3-4b`. The first
two need `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. `qwen3-4b` runs on this machine through
llama.cpp, on the port its connection names:

```
llama-server -m ~/models/qwen3/Qwen3-4B-Q4_K_M.gguf --port 8092 --jinja -c 16384
make mcp-matrix LIVE="gemini-flash-lite haiku qwen3-4b"
```

Qwen3-4B reads no images, so its connection sets `"images": false`. Without it llama-server
answers an image with an HTTP 500, and the cell shows that error instead of saying the model
can't read images.

## Wires

mcpkit's client speaks two MCP wires. The legacy wire runs `initialize` and keeps a session. The
stateless wire of the 2026-07-28 spec (SEP-2575) skips it. A column runs on the stateless wire
unless `WIRE` names others. With two wires each model gets two columns, such as `stub/stateless`
and `stub/legacy`. The stub fails the command on any wire. The host takes the wire from
`ServerConfig.Wire`, the same setting an agentchat config can carry.

## How a case works

Each case is a small mcpkit server, a task for the model, and a script for the stub column. Every
run gets a random code, such as `7f3a91c2`. The server hands the code out only through the feature
under test. A case passes when the model called the case's tool and its answer holds the code. If
the host drops what the server sent, the code can't reach the answer, so the row fails.

Each run serves the case on a local HTTP port and starts a `host.App` against it, as agentchat
does. So a row tests what agentchat wires for that feature.

A script can say the code whether or not the feature ran. So a row can also check what happened
on the way. `Fixture.Missing` asks the server, for example whether it got the passphrase.
`Case.Delivered` reads the requests the model got, for example whether the code reached one. When
either check finds something missing, the cell says what, on every column.

The stub column runs each case on its own script. A stub failure means the harness or the host
broke, and the command exits 1. A live failure is a finding about that model. The cell says why it
failed, and the command still exits 0.

Some rows test a feature that isn't a tool call, such as `resource/read` and `prompt/get`. The model
reaches those through the host's own tools, `read_resource` and `get_prompt`, so a row still names
the tool the model has to call. Each case can also check what reached the model (`Delivered`),
since the stub's script answers with the code whatever it got.

A fixture can also set `Files`. The run writes them into a fresh directory and gives the host that
directory as its one workspace root, as `file-input/path` does.

A model call that errors, on a bad API key say, shows that error in the cell, not a missing tool
call.

A cell reads `pass`, `FAIL: <reason>`, or `2/3: <reason>` when only some runs passed. The reason
comes from the most recent failed run.

## Adding a case

Add a function to `cases.go` or `host_cases.go` that returns a `Case`, and list it in `Cases()`.
Give it a server that releases the code through the feature, a task, the tool the model has to
call, and a script that passes. `go test -race ./...` here runs every case on its script.

A case can also set these:

- `User` answers the server's elicitations, as a person would.
- `Config` edits the host's config, such as `TaskGraceSec`.
- `Fixture.Ready` runs once the host connects. `Fixture.Between` runs between `Task` and `Then`, a
  second turn.
- `Fixture.Missing` and `Delivered` check that the feature ran. Add a line to
  `TestEachHostRowFailsWithoutItsFeature` that switches the feature off, so the row is shown to fail
  without it.
