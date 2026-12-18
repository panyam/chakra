# a2a

This module connects chakra to agents that speak [A2A](https://a2a-protocol.org), through the
official [a2a-go](https://github.com/a2aproject/a2a-go) v2 SDK. It works in both directions.

## Calling an A2A agent

`NewAgent` fetches the remote agent's card and returns a `ToolSource` with one tool. The parent
model calls it as it would call a local sub-agent (#78).

```go
remote, err := a2a.NewAgent(ctx, a2a.Config{URL: "https://rates.example", Timeout: 2 * time.Minute})
runner, err := agent.NewRunner(agent.RunnerConfig{Provider: p, Tools: remote})
```

The tool takes `{task, task_id}`. The remote agent gets the task text in a fresh task, and nothing
else from the parent: no history, no memory.

Each way a task can end gives the model a different result:

| Task state | Tool result |
|---|---|
| completed | the artifact text, or else the final message text |
| input-required | the question and its task id, not an error. A second call with `task_id` answers it |
| auth-required, rejected, canceled, failed | an error that gives the state and the remote agent's message |
| still running at `Timeout` | the task is canceled, and an error says so |

The call counts against the sub-agent depth cap and the call budget, as `agent.AgentSource` does.
The remote agent's own sub-agents are invisible, so the call counts as one level.

## Serving a Runner

`Serve` returns an `http.Handler`. It serves the card at `/.well-known/agent-card.json` and
answers JSON-RPC on every other path (#576).

```go
h, err := a2a.Serve(a2a.ServeConfig{
	Runner: runner,
	URL:    "https://agents.example/rates",
	Card:   &spec.AgentCard{Name: "Rates Agent", Description: "Answers questions about exchange rates."},
})
mux.Handle("/rates/", http.StripPrefix("/rates", requireToken(h)))
```

Each `message/send` runs one fresh turn, with the message text as the user message. The reply
completes the task as an artifact, and a run error fails it. Serve keeps no history across tasks.
The host checks credentials by wrapping the handler, and lists its schemes on the card.

## Not here yet

- Streaming (`message/stream`) and push notifications, in either direction.
- A long remote task as a background task, as `agent.AsyncAgentSource` runs one. Today a call waits up to `Timeout`.
- History across tasks that share a context id.
