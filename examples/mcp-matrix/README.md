# mcp-matrix

Prints which MCP features each model can use, end to end. mcpkit shows how to build each feature,
and this shows models using it. It is mission #487's exercise.

```
make mcp-matrix                                    # the stub column, as CI runs it
make mcp-matrix LIVE="gemini-flash qwen-local"     # a column per connection
make mcp-matrix LIVE=gemini-flash REPEATS=3        # three runs per cell
```

Run these from the repo root. `LIVE` names connections in an agentchat config,
`~/.agentchat/exercise-agents.json` by default, the same file `examples/agents` reads. Set
`MATRIX_PROFILE` to use another.

```
case             stub   gemini-flash   qwen-local
tool-call/text   pass   pass           FAIL: never called get_code
```

## How a case works

Each case is a small mcpkit server, a task for the model, and a script for the stub column. Every
run gets a random code, such as `7f3a91c2`. The server hands the code out only through the feature
under test. A case passes when the model called the case's tool and its answer holds the code. If
the host drops what the server sent, the code can't reach the answer, so the row fails.

The stub column runs each case on its own script. A stub failure means the harness or the host
broke, and the command exits 1. A live failure is a finding about that model. The cell says why it
failed, and the command still exits 0.

Some rows test a feature that isn't a tool call, such as `resource/read` and `prompt/get`. The model
reaches those through the host's own tools, `read_resource` and `get_prompt`, so a row still names
the tool the model has to call. Each case can also check what reached the model (`Delivered`),
since the stub's script answers with the code whatever it got.

A model call that errors, on a bad API key say, shows that error in the cell, not a missing tool
call.

A cell reads `pass`, `FAIL: <reason>`, or `2/3: <reason>` when only some runs passed. The reason
comes from the most recent failed run.

## Adding a case

Add a function to `cases.go` that returns a `Case`, and list it in `Cases()`. Give it a server
that releases the code through the feature, a task, the tool the model has to call, and a script
that passes. `go test -race ./...` here runs every case on its script.
