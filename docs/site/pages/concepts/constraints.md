```mermaid
flowchart TB
  subgraph SURF["host, surfaces, ext/*"]
    H[host] --- S[surfaces] --- X[ext/*]
  end
  subgraph ROOT["chakra root module"]
    R[Runner + every seam] --- P[provider, store, memory, think, durable]
  end
  subgraph SAT["satellite modules"]
    SR[store/redis] --- SG[store/gorm] --- PA[provider/anthropic]
  end
  MCP[mcpkit]
  SURF --> ROOT
  SAT --> ROOT
  ROOT --> MCP
  MCP -.->|never| ROOT
  SRV([MCP servers]) -.->|launched by the operator| SURF
```

Arrows point from importer to imported.

| ID | Rule | Guarded by |
|---|---|---|
| A1 | dependencies point down, toward mcpkit | mcpkit's `go.mod` |
| A2 | Runner events marshal to JSON | `TestRunnerEventKindsJSONRoundTrip` |
| A3 | one vendor `_meta` prefix | grep, read by hand |
| A4 | the loop never prints | grep outside `surfaces/`, `examples/` |
| A5 | `core.RawJSON` for JSON fields | grep on exported structs |
| A6 | mechanism in the client, policy here | review: the return type |
| A7 | sub-agents get no parent state | `TestSubAgentCannotReachParentMemory` |
| A8 | durable work goes through `durable` | `TestGraphRefusesBadStartingNodes` |
| A9 | the provider seam carries loop-visible features only | review |
| A10 | the root module has two requires | `go mod edit -json` |
| A11 | only a true inverse runs unattended | `TestCompensateAloneIsNotReversible` |
| A12 | the agent never launches MCP servers | grep on `host/` |

## Item 1 (A1): Point every dependency down, toward mcpkit

chakra imports mcpkit, and mcpkit never imports chakra.

| Module | May import an LLM SDK? |
|---|---|
| root (`provider/`) | no SDK, raw HTTP |
| satellite (`provider/anthropic`) | yes, its own `go.mod` |
| `host/`, `surfaces/`, `store/`, `ext/*` | no |

```bash
# from mcpkit: prints nothing
grep -rn "panyam/chakra" --include='go.mod' .
```

## Item 2 (A2): Keep Runner events wire-serializable

A web surface sends events over the wire as they are.

| Allowed in an `Event` | Not allowed |
|---|---|
| strings, numbers, structs with JSON tags | channels, funcs |
| `kind` discriminator | provider-specific opaque blobs |
| | scope or depth (those go on the envelope) |

```bash
go test -run TestRunnerEventKindsJSONRoundTrip .
```

## Item 3 (A3): Use one vendor `_meta` prefix

Every vendor `_meta` key starts with `io.github.panyam.mcpkit/`, such as `io.github.panyam.mcpkit/context-hint`.

```bash
# read the hits: only the pinned prefix may appear
grep -rn '_meta\|Meta\[' --include='*.go' . | grep -i 'io\.github\|dev\.\|com\.'
```

## Item 4 (A4): Never let the loop print, prompt or log globally

A nil logger discards.

| Never in agent code | Use instead |
|---|---|
| `fmt.Print`, `os.Stdout`, `os.Stdin` | events, callbacks |
| `log.Print`, `slog.Default` | the injected `*slog.Logger` |

```bash
# prints nothing; surfaces and examples exist to print
grep -rn "fmt.Print\|os.Stdout\|os.Stdin\|slog.Default\|log.Print" --include='*.go' . \
  | grep -v _test.go | grep -vE '(^|/)(surfaces|examples)/'
```

## Item 5 (A5): Type JSON-valued public fields as `core.RawJSON`

`core.RawJSON` parses once and binds to a type.

| Where | Type |
|---|---|
| exported struct field | `core.RawJSON` |
| unexported wire DTO | `json.RawMessage` is fine |
| host config read from a user's file | `json.RawMessage`, wrapped at the seam |

```bash
# no hit may be a field on an exported struct
grep -n "json.RawMessage" *.go | grep -v _test | grep -v "NewRawJSON\|toolCallArgsFromJSON"
```

## Item 6 (A6): Put mechanism in the client and policy in the agent

The return type decides the layer.

| Returns | Layer |
|---|---|
| `core.DetailedTask`, `events.Event`, `core.InputResponses` | mcpkit `client/` |
| `core.ToolResult`, injected context, a proactive turn | chakra |

## Item 7 (A7): Give a sub-agent no ambient parent state

A child may run on another host, and a store pointer can't cross a wire.

```mermaid
flowchart LR
  P[parent] -->|task args, injected context| C[child]
  PS[(parent store)] -.-x|never| C
  C --- CS[(child's own store)]
```

```bash
go test -run TestSubAgentCannotReachParentMemory ./host/
```

## Item 8 (A8): Run durable work through `durable`, as Go steps or an acyclic graph

Each step's result goes into a journal before the step returns. A resume replays finished steps.

| `durable` keeps out | Because |
|---|---|
| cycles, conditional edges | the agent loop already loops and branches |
| a workflow language | steps are Go; nothing loads code at runtime |
| chained compensations | a saga needs a human (A11) |
| features for parity | a mission must need it |

```bash
go test -run 'TestGraphRefusesBadStartingNodes/cycle' ./durable/
```

## Item 9 (A9): Expose only loop-visible features through the provider seam

Ask whether the agent loop acts on the feature.

| Feature | Loop acts on it? | Where it goes |
|---|---|---|
| logprobs, seed, grammar, effort | yes | optional `ProviderRequest` field |
| prompt caching, signed thinking | no | SDK wrapper in a satellite module |
| `cache_prompt` and other server extras | no | `OpenAIConfig.ExtraBody` |
| cached or reasoning token counts | read only | `Usage` |

A provider refuses an explicit `Seed`, `Guided` or `Effort` it can't honor with `ErrUnsupportedParam`.

## Item 10 (A10): Split modules by dependency weight, and keep seams with the Runner

A driver or SDK gets its own `go.mod`.

| Code | Home |
|---|---|
| `Provider`, `ToolSource`, `MemoryStore`, `RunStore`, `Embedder`, `Compactor` | root package |
| no-SDK providers, in-memory stores, `Consensus` | root module, package by function |
| redis, gorm, pgvector, vendor SDK | satellite module |
| interface-only package | nowhere |

```bash
# lists exactly mcpkit and servicekit
go mod edit -json | jq -r '.Require[] | select(.Indirect|not) | .Path'
```

## Item 11 (A11): Let only a true inverse run unattended

| | Restore | Compensate |
|---|---|---|
| What it is | puts captured local state back | a new call that offsets an old one |
| Order-independent | yes | no |
| Runs without a human | yes | never |

```go sketch
func (r Reversal) Reversible() bool { return r.Restore != nil }
```

A reversal also reports what it could not reverse.

```bash
go test -run 'TestCompensateAloneIsNotReversible|TestProposalNeverRunsWithoutApproval' ./ext/checkpoint/
```

## Item 12 (A12): Never let the agent launch an MCP server

The operator starts servers, so a chat restart leaves them running.

| Who starts a process | Allowed? |
|---|---|
| host, for a URL server | no |
| `client.CommandTransport`, for a `command` server | yes, opt-in per connection |
| an extension, from operator config (`ext/lsp`, `ext/exec`) | yes |
| anything, from a tool argument | never |

```bash
# prints nothing
grep -rn 'os/exec\|exec\.Command\|\.Process\b\|syscall\.\(Kill\|Exec\)\|StartProcess' host/ --include='*.go' | grep -v _test.go
```

## See also

- [Constraints reference](../../../CONSTRAINTS.md): full text, history and tickets
- [Hook points](hooks.md)
