```mermaid
flowchart LR
  subgraph CL["mcpkit client layer"]
    G["client.Group<br/>connect, state, backoff"]
  end
  subgraph HO["host"]
    R["registration<br/>tools, skills, events"]
    A["availability wrapper<br/>per server"]
  end
  subgraph RU["Runner"]
    I["InstructionsFunc<br/>per turn"]
    U["tool-unavailable<br/>event"]
  end
  subgraph SU["surfaces"]
    S["/servers, status line"]
  end
  G -->|state change| R
  R --> I
  R -->|HostServerStateChanged| S
  A -->|ErrNotAvailableNow| U
```

| Owner | Holds | Go type |
|---|---|---|
| client layer | each server's connection state | `client.Group`, `client.ConnState` |
| host | what a Ready server registered | `ServerConfig`, `ServerStatus` |
| Runner | this turn's system prompt | `RunnerConfig.InstructionsFunc` |
| surfaces | the server list a user sees | `HostServerStateChanged` events |

## Item 1: Boot without waiting for every server

```mermaid
stateDiagram-v2
  [*] --> Connecting: Start
  Connecting --> Ready: connected
  Connecting --> Failed: network error
  Connecting --> NeedsLogin: 401 or 403
  Failed --> Connecting: backoff
  NeedsLogin --> Connecting: Reconnect
  Ready --> Failed: connection lost
```

A down server doesn't stop boot. Its tools join at `Ready`.

| State | Retried? |
|---|---|
| `Failed` | yes, with backoff |
| `NeedsLogin` | no, waits for the user |
| `Ready` | the client reconnects a live drop itself |

## Item 2: Mark a server required only if the agent is useless without it

| `ServerConfig.Required` | Boot |
|---|---|
| false, the default | returns now; the server connects in the background |
| true | waits for `Ready`, fails after 30s and lists the late servers |

## Item 3: Keep a lost server's tools, and fail its calls softly

The tool list never shrinks mid-turn. An unreachable call returns a message.

```mermaid
sequenceDiagram
  participant M as Model
  participant R as Runner
  participant W as availability wrapper
  participant S as server
  M->>R: call create_issue
  R->>W: Call
  W->>S: request
  S--xW: unreachable after reconnect
  W-->>R: ErrNotAvailableNow, server named
  R-->>M: "temporarily unavailable" message
  Note over R: EventToolUnavailable, turn continues
```

| Error | Treated as |
|---|---|
| network error after reconnect | `ErrNotAvailableNow`: model-visible, turn goes on |
| tool ran and failed (`IsError`) | a normal tool result |
| JSON-RPC or 4xx error | passed through unchanged |
| `EventToolUnavailable` | text in `Reason`, not `Error`, for eval scorers |

```go
package state

import (
	"context"
	"fmt"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// Offline answers every call as unavailable, the way the host's wrapper does
// for a server that can't be reached.
type Offline struct {
	Server string
	Inner  agent.ToolSource
}

func (o Offline) Tools(ctx context.Context) ([]core.ToolDef, error) {
	return o.Inner.Tools(ctx)
}

func (o Offline) Call(ctx context.Context, name string, args map[string]any) (*core.ToolResult, error) {
	return nil, fmt.Errorf("%w: tool %s: server %s is not reachable right now",
		agent.ErrNotAvailableNow, name, o.Server)
}
```

## Item 4: Compute the system prompt per turn, not at boot

A late server's eager skills belong in the system prompt.

| Recomputed | Effect |
|---|---|
| from the `Ready` servers | a late server's skills join next turn |
| per turn, not per step | the prompt stays fixed within a turn |
| only when the Ready set changes | the provider's prompt cache rarely breaks |

## Item 5: Reconnect on the user's request, and re-login only OAuth servers

| User action | Host call | Does |
|---|---|---|
| `/servers reconnect <name>` | `App.ReconnectServer` | cuts the backoff short, or wakes a parked `NeedsLogin` |
| `/servers login <name>` | `App.LoginServer` | drops the cached token, then reconnects |

Only OAuth servers log in. `ServerStatus.CanLogin` says when.

## See also

- [Server state design doc](../../../SERVER_STATE.md): decisions, phasing and deferred work
- [Design](design.md): the Runner and its seams
