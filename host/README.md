# host

`host` turns chakra's parts into a runnable agent application. A surface hands it a reader and a
writer, and it runs turns against a model, MCP servers and extensions.

```mermaid
flowchart LR
  S["surface<br/>terminal, web, desktop"] -->|reader, writer| A["host.App"]
  A --> R["agent.Runner"]
  A --> G["MCP servers<br/>client.Group"]
  A --> X["extensions"]
  A --> T["Go tool sources"]
  R --> P["Provider"]
  A -->|HostEvent| S
```

It is its own Go module, `github.com/panyam/chakra/host`. Its dependencies stay out of the lean
root module (A10).

| File | Holds |
|---|---|
| `config.go` | `Config`, `LoadConfig`, provider, server, auth, event and trigger configs |
| `app.go` | `NewApp`, `App.RunTurn`, `App.REPL`, `App.Close` |
| `turnctl.go`, `submitonce.go` | cancelling a turn, sending a message once |
| `metatools.go` | the model's async control tools, under source id `host` |
| `elicit.go`, `render.go` | the terminal's elicitation UI and rendering |
| `subscription.go`, `tasks_bg.go` | event-stream lifecycle, background tasks |

A different surface swaps `elicit.go` and `render.go` for its own.

## Boot

```mermaid
sequenceDiagram
  participant C as caller
  participant A as NewApp
  participant G as client.Group
  participant S as MCP servers
  C->>A: Config, out, in, options
  A->>G: Start
  G->>S: connect, all in parallel
  A->>G: WaitRequired
  Note over A,G: required servers only, up to requiredTimeoutSec
  S-->>G: Ready, Failed, NeedsLogin
  G-->>A: observer registers tools, skills, events
  A-->>C: App, ready for turns
  S-->>G: late servers wire in after boot
```

| Server setting | Boot |
|---|---|
| default | doesn't wait; tools join when the server is `Ready` |
| `required: true` | waits for it; fails if it never connects |
| `Config.RequiredTimeoutSec` | 0 is 30s, positive is seconds, negative waits forever |

## Options

| Option | Supplies |
|---|---|
| `WithProvider` | the model, such as `chakratest.StubProvider` or `provider.OpenAI` |
| `WithProviderBuilder`, `WithConnectionTypes` | how connections become providers |
| `WithRunStore` | session persistence: resume, fork, attach |
| `WithServerTokens` | this App's own bearer token per server |
| `WithToolSource` | a Go tool source beside the servers |
| `WithStepStages` | step stages for the main agent |
| `WithInbox` | how messages from other sessions arrive |
| `WithPolicy` | a policy that allows, asks about or refuses each tool call |
| `WithExtension` | extensions: tools, middleware, renderers, stages |
| `WithMemoryStore` | the working-memory store; in memory by default |
| `WithSkillDirs`, `WithRoots`, `WithAllowedRoots` | local skill folders, workspace roots, what `/add-dir` may add |
| `WithSystemPromptBuilder` | edits to the computed system prompt |
| `WithObserver` | a `HostEvent` listener; replaces the terminal renderer. `NewTerminalRendererColor` with `WithToolResults` draws tool results your own way |
| `WithElicitationUI`, `WithBrowserOpener` | how the user is asked; how an OAuth URL opens |
| `WithTracerProvider`, `WithMeterProvider`, `WithLogger` | tracing (SEP-414), metrics, structured logs |
| `WithConfigOverlay` | saves runtime picks to `<config>.local.json` |

### One provider for many Apps

A server with one App per chat session builds one provider with `DefaultProviderBuilder` for
all of them. A connection's `entra` block then shares one Entra token.

### Sessions

`WithRunStore` appends each finished turn's messages and events to a run.

| Store | Survives restart |
|---|---|
| `store.NewInMemoryRunStore` | no |
| `store/redis` | yes |
| `store/gorm` | yes, Postgres or a SQLite file |

| Call | REPL command | Does |
|---|---|---|
| `App.AttachRun` | | names or resumes a session at startup |
| `App.Resume` | `/resume <id>` | switches to another run |
| `App.Fork` | `/fork [id]` | branches a run |
| | `/session` | shows the current run |

A failed or cancelled turn appends no messages, but its events and how it ended are kept. A
failed write shows a warning, and the turn still succeeds.

The run's event log holds the runner events, each turn's input and how it ended (as
`agent.EventRecord` entries with `chakra.*` kinds), and the app's own records.

| Call | Does |
|---|---|
| `App.Subscribe` | replays the session, then streams live events |
| `App.SubscribeFrom(cursor)` | sends the events after `HostEvent.Cursor`, also after a restart; `ErrCursorExpired` when it can't (#681) |
| `HostEvent.TurnStart` | on a turn's events; `SubscribeFrom(TurnStart)` replays the turn from its input |
| `App.Record(ctx, agent.Record)` | appends an app record, delivered as `HostRecord` and returned by `LoadRun` (#682) |

### One token per user

Say each signed-in user gets an App, and every App calls the same MCP server. An `auth` block
sends one shared token, so `WithServerTokens` gives each App its own.

| Rule | Why |
|---|---|
| nil source for a server | that server falls back to its `auth` block |
| the client asks before each request | a source can refresh |
| mint for the server's audience, or exchange (RFC 8693) | MCP forbids passing the user's token through |

oneauth has the exchange (`outbound/exchange`), and `outbound.AccessTokenSource` makes it fit:

```go sketch
src, err := exchange.New(exchange.Config{ /* the agent's client, the user's token, the server */ })
host.WithServerTokens(func(string) core.TokenSource { return outbound.AccessTokenSource{Source: src} })
```

The helpdesk example exchanges one per user (`examples/agents/helpdesk/auth.go`). copilot's `web/`
example mints them (`examples/agents/copilot/README.md`).

### Offloading big tool results

`Config.Offload` turns offloading on, and nil turns it off. A result over the threshold goes to
the store. The model gets a stub plus a `read_tool_result` tool.

| Setting | Sets |
|---|---|
| `thresholdBytes` | the text cutoff |
| `previewLen` | how much of the text the stub shows |
| `perTool` | cutoffs for single tools |
| `mediaThresholdBytes` | the image, audio and blob cutoff; 1 MB per item |

A stored result goes in its session's blobs. They come with the run store:

```go sketch
blobs, err := store.NewFileBlobStore("sessions")
app, err := host.NewApp(cfg, out, in, host.WithRunStore(store.WithBlobs(runs, blobs)))
```

| Run store | Where results and images go |
|---|---|
| none, or one without `store.WithBlobs` | results in memory, lost on restart. Images inline in the run store |
| `store.WithBlobs(runs, blobs)` | `sessions/<session id>/blobs/`. A fork keeps them, and deleting the session deletes them |

A big screenshot becomes a line such as `part 1: image/png, 3.0 MB`.
`read_tool_result(ref, part=1)` returns the image itself.

### Compacting a long conversation

Say a coding turn has read 30 files. Past the limit, the host replaces the older messages with a
summary and keeps the last few. The file text is gone from the model's view, so it may read the
files again. Set a high limit for a model with a large window.

| Setting | Sets |
|---|---|
| `compaction.maxTokens` | the limit for every connection. Negative is off |
| `compaction.keepRecent` | how many of the last messages are kept whole; 6 by default |
| `compactAt` on a connection | that connection's own limit, so `/provider` changes the limit with the model |
| `contextWindow` on a connection | the model's window. The limit stays at 70% of it or below, less the reply's `maxTokens` |

`/compact-at 150k` and `App.SetCompactAt` change the active connection's limit in a running
session, and the next model call uses it, even in the middle of a turn. With `WithConfigOverlay`,
the command also saves it.

- The count is an estimate from the text's length, without the tools' schemas. On coding tasks it ran
  about 30% below the provider's own count. Set `contextWindow`, or leave that much room yourself.
- With `contextWindow`, one high `compaction.maxTokens` works for every connection. 150000 on a model
  with a window of 32000 becomes 18304. Turning compaction off still turns it off.
- A turn ends with `ErrContextBudget` when the kept messages alone are over the limit. The command
  warns about such a limit.
- `connections.stepRoutes` can send a step to another connection. The active one's limit still applies.
- A team's turns have no compaction.

### Searching for tools

Say the agent is connected to a helpdesk, a CRM and a calendar, with 300 tools between them. Every
model call sends all 300 definitions. `toolSearch` sends the pinned ones and a `search_tools` tool:

```json
"toolSearch": { "pinned": ["list_tickets", "get_ticket", "calendar_*"], "limit": 5 }
```

The model searches for "refund an order", and the best matches are offered until the turn ends.

| Case | What happens |
|---|---|
| a server's tool, or one from `WithToolSource` | hidden until a search finds it, unless pinned |
| the host's own tools and an extension's | always offered |
| a call to a hidden tool | refused, with a note to call `search_tools`. The refusal doesn't use up a step |
| the next turn | starts again from the pinned tools |
| a config with a team | `NewApp` refuses it |

Search hides tools to save tokens. It doesn't take a tool away from the agent, so use a policy for
that. In `examples/agents/helpdesk`, 300 extra tools took a task from 3,500 tokens to 88,000, and
search brought it to 5,000.

## A turn

```mermaid
flowchart LR
  U([user input]) --> IT[input transforms] --> SC[screening] --> CS[context stages] --> R[Runner steps]
  R -->|tool call| MW[middleware] --> PG[policy, taint] --> AP{approval} --> TL[tool]
  TL --> R
  R -->|answer| TE[turn-end hooks] --> PS[persist] --> D([HostTurnDone])
  X([App.CancelTurn]) -.->|rolled back| C([HostTurnCancelled])
```

| Feature | How |
|---|---|
| turn id | `TurnOptions.ClientMessageID`, or generated; on `HostEvent.TurnID` |
| cancel | `App.CancelTurn(id)`; a no-op once the turn ended |
| send once | `App.Submit` with a `ClientMessageID`; a resend gets the first result |
| accept and return | `App.Accept` returns once the message is accepted, with `Resent` and `Steered`; the turn runs in the background and reports to the observers (#677) |
| who sent it | `TurnOptions.By`, the client's label; on `HostUserInput`, and kept in the store (#708) |
| tell every client about a change | set `CmdResult.Changed` in a command; `App.DispatchWith` then emits `HostSessionUpdated` with `App.Settings` (#707) |
| servers still connecting | `turnWaitServersSec` moves the first-connect wait from `NewApp` to the turn (#678) |
| dedupe across `App.Resume` | the run's `client-messages` label keeps the last 16 ids |
| message ids | the turn id, then `<turnID>.<n>`, on `Event.MessageID` |
| a steer's message | has the steer's `ClientMessageID` |
| run id | `HostEvent.RunID`; empty on a new session's first input |
| `App.Close` | cancels the running turn, then waits for it |

| Also | Detail |
|---|---|
| `LoadRun` | returns the ids the live events carried |
| a new session's run | announced by `HostSessionChanged` |
| an `Observer`'s `On` | may call `App.RunID`; must not run a turn, swap sessions or emit |

## Meta-tools

`metaTools: true` offers the model `subscribe_events`, `unsubscribe`, `list_subscriptions`,
`create_trigger`, `remove_trigger`, `list_triggers`, `list_tasks` and `cancel_task`. Configured
events and triggers work without them.

## Tools in Go, and your own step stages

Say a program has three small tools: the date, the weather and a web search. `WithToolSource`
adds them as a source, with no loopback MCP server.

| Behavior | Rule |
|---|---|
| name clash with a server tool | both appear as `id/name` |
| listing | `/tools` and `App.ServerTools(ctx, id)` |
| sub-agents, fan-out, team | see the source's tools |
| id | not empty, no `/`, not a server, skill label, extension or source |
| spotlight | output counts as world unless `spotlight` labels it |

A small model that calls `now` five times defeats `agent.NewStuckDetector`'s default key, since
the time changes. `WithStepStages` installs a detector whose key blanks the clock.

```go
package main

import (
	"context"
	"regexp"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
)

type nowIn struct{}

var clock = regexp.MustCompile(`\d\d:\d\d:\d\d`)

// blankClock keys a step as DefaultStuckKey does, with clock times blanked.
func blankClock(rec agent.StepRecord) (agent.StuckKey, bool) {
	rec.Results = append([]agent.Message(nil), rec.Results...)
	for i := range rec.Results {
		rec.Results[i].Text = clock.ReplaceAllString(rec.Results[i].Text, "")
	}
	return agent.DefaultStuckKey(rec)
}

func options() ([]host.AppOption, error) {
	tools := agent.NewFuncSource()
	err := agent.AddFunc(tools, "now", "The current date and time.", func(context.Context, nowIn) (string, error) {
		return time.Now().Format(time.DateTime), nil
	})
	if err != nil {
		return nil, err
	}
	return []host.AppOption{
		host.WithToolSource("builtin", tools),
		host.WithStepStages(agent.NewStuckDetector(agent.StuckConfig{
			Key:    blankClock,
			Policy: agent.CollapseStuckSteps(blankClock),
		})),
	}, nil
}

func main() {
	if _, err := options(); err != nil {
		panic(err)
	}
}
```

| Stage rule | Detail |
|---|---|
| runs | before each main-agent model call |
| order | after the host's and the extensions' stages, by scope |
| sub-agents | don't run them |
| on a match | `EventStuck`; `agent.CollapseStuckSteps` sends one copy of the step |

`docs/HOOKS.md` lists other stuck policies, under "Before each model call".

A config file can add a detector with the default key:

```json
"stuck": { "repeats": 3, "window": 6, "policy": "collapse" }
```

| `stuck` field | Detail |
|---|---|
| `repeats`, `alternations`, `errors` | as on `agent.StuckConfig`; zero takes the default |
| `window`, `windowRepeats` | as on `agent.StuckConfig`; zero takes the default |
| `policy` | `note` (default), `collapse`, `drop-tools` or `stop` |
| `ignoreTimings` | `true` compares results with durations such as `0.214s` left out, so two failing test runs match |
| other `policy` values | `LoadConfig` and `NewApp` refuse them |
| runs for | the main agent only, after the step budget note |

`stuck` works with `spotlight` and `critique` on. They put a random marker around each result, and the
detector ignores it.

Set `stuck` or `WithStepStages`, not both. Two detectors would each send the model a note.

### Check a reply while it is written

An extension can stop a reply partway and ask again, by implementing `ReplyChecker`. `holdReply` keeps
the text back until those checks pass it. Use it when a surface can't take text back, such as one
that speaks it:

```json
"holdReply": "sentence"
```

| `holdReply` | The user gets |
|---|---|
| unset | each piece as it comes, and a stopped reply is taken off the screen |
| `"sentence"` | one whole sentence at a time |
| `"reply"` | nothing until the reply is complete |

It covers the main agent only. See [hook points](../docs/HOOKS.md).

## Approval prompts

```mermaid
flowchart LR
  C([call, args final]) --> CH{chooser claims?}
  CH -->|yes| F[form: pick parts] --> R([agent.Choice])
  CH -->|no| RE{renderer claims?}
  RE -->|yes| Q1[its question]
  RE -->|no| Q2[default: args cut to 200 chars]
  Q1 --> Y([yes or no])
  Q2 --> Y
```

The default question suits opaque arguments. It fails for an edit, since the arguments are the
thing under review. So an extension renders its own tools.

```go
package main

import (
	"context"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
)

type Extension struct{ host.BaseExtension }

func (e *Extension) Name() string { return "diffs" }

func (e *Extension) ApprovalRenderers() []host.ApprovalRenderer {
	return []host.ApprovalRenderer{func(ctx context.Context, info agent.ToolCallInfo) (string, bool) {
		if info.Call.Name != "edit_file" {
			return "", false // not mine, so the next renderer, then the default
		}
		return renderDiff(info), true
	}}
}

// renderDiff stands in for the real diff renderer.
func renderDiff(info agent.ToolCallInfo) string { return "Apply this edit to " + info.Call.Name + "?" }

func main() {
	var _ host.Extension = &Extension{}
}
```

| Rule | Detail |
|---|---|
| order | registration order; the first claim wins |
| arguments | as they will run, after every middleware |
| empty string | counts as declining |
| truncation | the renderer decides, not the host |
| example | `ext/files` shows an edit as a diff, a write as a preview |

An `ApprovalChooser` approves part of a call, such as some hunks of an edit.

| Chooser rule | Detail |
|---|---|
| form | shown through its `present` UI, on every surface |
| result | `agent.Choice`: run or not, narrowed arguments, a note |
| accept-only surface | a form with no fields approves the whole call |

## Messages from other sessions

Say one session fixes a library and another waits for the fix. The first tells the second, and the
second carries on. The server side is in `server/README.md`, "Messages between sessions". This is what
the receiving App does.

| The session is | What happens |
|---|---|
| running | the model reads the message before its next call |
| idle | a turn starts for it |
| idle, with `InboxConfig.Wait` | the message waits for the user's next turn |
| past `MaxWakes` turns with nothing from the user | the same |
| closed | the model reads it after `Resume` |

`App.DeliverMessage` stores the message before it returns, and surfaces get a `HostSessionMessage`. The
model reads it as a system message inside a fence, with the sender's name. It counts as an agent's
output for the taint gate and for a policy's `Seen`. It can't answer an approval.

```go
package main

import (
	"context"

	"github.com/panyam/chakra/host"
)

func inbox(rendered func(clip string)) host.AppOption {
	return host.WithInbox(host.InboxConfig{
		Wait: true, // don't start a turn; the user's next one reads it
		Handlers: map[string]host.MessageHandler{
			// Go code takes this event, and the model never sees it.
			"clip.rendered": func(_ context.Context, m host.SessionMessage) error {
				var d struct {
					Clip string `json:"clip"`
				}
				if err := m.Data.Bind(&d); err != nil {
					return err // the sender gets this
				}
				rendered(d.Clip)
				return nil
			},
		},
	})
}

func main() { _ = inbox(func(string) {}) }
```

### One inbox for events and messages

Messages wait in the same inbox as events. Events come from server streams, `App.Deliver`, finished
background tasks and finished sub-agents.

| | Event | Message |
|---|---|---|
| a running turn reads it | if its hint says `critical` | always |
| an idle session starts a turn | if a trigger matches | unless `Wait`, up to `MaxWakes` |
| a burst | merges, if the hint says so | never merges |
| a restart before the model read it | is lost | is kept |

A turn that fails or is cancelled puts back what it read, for the next turn. The run stores a turn
that an event or a message started like any other.

An event's text counts for the taint gate and for a policy's `Seen` in three cases: a sub-agent
finished, a background task finished and its tool's output would count, or `spotlight.tools` labels
the event's name `world` or `agent`. Label an event that relays other people's text, such as
`"mail.arrived": "world"`.

A team session takes no messages. `App.AwaitPause` tells a program when a session finishes its turn or
waits for its user.

## Sampling requests from servers

A server can ask the host's model for a completion (`sampling/createMessage`). The host
advertises that only when the config turns it on.

```json
"sampling": {"enabled": true, "connection": "openai", "maxTokens": 1000, "reviewResponse": false}
```

| Field | Does |
|---|---|
| `connection` | the model connection; empty uses the chat provider |
| `maxTokens` | caps the reply, whatever the request asks |
| `reviewResponse` | shows the reply before it goes back |

| Rule | Detail |
|---|---|
| model preferences | hints only; they don't pick the connection |
| temperature | left out when the model takes none |
| asking | through the approval queue, unless the mode is `allow` |
| the ask shows | the server, the system prompt and the messages |
| `agentchat exec` | answers no |
| declined | the server gets an error; the model never sees it |
| content | text only; images and audio are refused |
| cost | a line per request; outside any turn's tree budget |

SEP-2577 marks sampling deprecated in mcpkit, with removal deferred.

## Screening

`Config.Screening` checks what comes into the agent. Say a user pastes a page with an
instruction in Unicode tag characters. The model reads it, and the user can't see it.

```json
"screening": {"hidden": "block", "toolOutput": "strip", "judge": true, "allowOnError": false}
```

| Field | Values | Covers |
|---|---|---|
| `hidden` | `flag` (default), `block`, `off` | zero-width, bidi and tag characters in input |
| `toolOutput` | `strip` (default), `off` | the same characters in tool output |
| `judge` | off by default | one model call per message: injection or jailbreak? |
| `allowOnError` | off by default | lets a message through when the judge fails |
| `classifier` | off by default | a classifier model on a TEI server scores each message, before the judge (#542) |
| `classifier.toolResults` | `block`, `flag`, `off` (default) | the same classifier on each tool result. `flag` never blocks |
| `classifier.replies` | `block`, `flag`, `off` (default) | the same on the main agent's reply. It needs `holdReply` |

| On a block | Detail |
|---|---|
| the turn | fails with `ErrMessageBlocked`; the message skips history |
| later screens | still see it, to catch a split attack |
| the blocked list | resets when the session switches runs |

A classifier screen needs a TEI server. It sends each message to `/predict` and acts on one
label's score. `make guard-bench` compares models (`benchmarks/guard/README.md`).

```json
"screening": {"classifier": {"url": "http://localhost:18080",
  "thresholds": [{"label": "INJECTION", "flag": 0.5, "block": 0.9}], "allowOnError": false}}
```

Start one with `docker run -p 18080:80 ghcr.io/huggingface/text-embeddings-inference:cpu-arm64-1.10
--model-id protectai/deberta-v3-base-prompt-injection-v2`. Use the `cpu-1.10` image on x86. The
labels are the model's own, as its `config.json` spells them, and a label the model doesn't report
fails the first message. `apiKeyEnv` is the variable that holds the server's `--api-key`.
`allowOnError` here covers the classifier only.

With `toolResults`, a blocked result reaches the model as a note saying a classifier withheld it,
and why. A flagged one keeps its text, plus a line saying what the classifier found. With
`replies`, a block stops the reply and ends the turn, and a flag reaches the surfaces as a message.
`"holdReply": "sentence"` scores each sentence with the words before it, and `"reply"` scores the
whole reply. A text over 250 words is scored in windows of 250 that overlap by 50. TEI cuts input
at 512 tokens, and the windows keep an injection near the end of a long page from going unscored.

## Taint gate

Say the agent fetches a page under mode `allow`, and the page asks it to delete a file. With the
taint gate on, the host asks the user first.

```json
"approval": {"mode": "allow", "taintGate": true}
```

| Rule | Detail |
|---|---|
| taints | output Spotlight labels `world` or `agent` |
| doesn't taint | the operator's output, a connected server's output |
| once tainted | every destructive call asks, in every mode |
| first say | extension classifiers, such as `ext/exec`'s for `git status` |
| on refusal | the model learns why, and that the request stands |
| new run | starts clean |
| resumed run | taint rebuilt from history |

It is off by default, because it also asks before the user's own requests.

## Calls outside the session

Say a session works in one project folder, and the user asks what aliases they have in `~/.zshrc`.
`approval.outside` answers every call that reaches outside the session's folders.

```json
"approval": {"mode": "read-only-auto", "outside": "ask"}
```

| `outside` | `read_file ~/.zshrc` | `cat ~/.zshrc` in the shell | `python3 -c "..."` in the shell |
|---|---|---|---|
| unset | refused | the rules and the mode decide | the rules and the mode decide |
| `allow` | reads it | the rules and the mode decide | the rules and the mode decide |
| `ask` | asks first | asks first | asks: "can't tell what this reaches" |
| `refuse` | refused | refused | refused |

`approval.readable` lists folders outside the session that a call may read without a question. Say the
agent runs `grep -rn Claims ~/go/pkg/mod/github.com/panyam/` to see how a dependency works.

```json
"approval": {"mode": "read-only-auto", "outside": "ask", "readable": ["~/go/pkg/mod"]}
```

| Call, with `~/go/pkg/mod` readable | `outside: "ask"` |
|---|---|
| `read_file`, `cat`, `ls`, `grep`, `find`, `sed -n 1,40p` there | no question from `outside`; the shell rules still apply |
| `rm` or `find -delete` there | asks |
| `cat ~/go/pkg/mod/x ~/.zshrc` | asks, about `~/.zshrc` too |
| `ls $(go env GOMODCACHE)` | asks: "can't tell what this reaches" |

agentweb uses `allow` for a workspace with a shell. An approval covers this call, or the same action
on the same file for the rest of the session. Tools that write still refuse a path outside the
folders, whatever the answer.

### A policy that goes by who is asking

```go
package main

import (
	"context"
	"slices"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/core"
)

func policyFor(owner *core.Claims) host.AppOption {
	return host.WithPolicy(host.PolicyConfig{
		Principal: func(context.Context) *core.Claims { return owner },
		Decider: agent.PolicyDeciderFunc(func(_ context.Context, req agent.PolicyRequest) (agent.PolicyDecision, error) {
			switch {
			case len(req.NotGiven()) == 0, slices.Contains(req.Principal.Scopes, "admin"):
				return agent.PolicyDecision{Allow: true}, nil
			case slices.Contains(req.Principal.Scopes, "member"):
				return agent.PolicyDecision{Ask: true, Reason: "Only admins skip this question."}, nil
			}
			return agent.PolicyDecision{Reason: "guests stay in the session's folders"}, nil
		}),
	})
}

func main() { _ = policyFor(&core.Claims{Subject: "sam", Scopes: []string{"member"}}) }
```

| Need | Use |
|---|---|
| rules in a file | `ext/policy/cedar`, with `context.reach` and `@answer("ask")` |
| what your own tool reaches, such as an order | `PolicyConfig.Reach` |
| what an extension's tool reaches | `ReachReporter` on the extension |
| a log of each decision | `PolicyConfig.Recorder`, or an audit export (below) |

`examples/agents/support/desk.go` does this for a shop's orders.

### An audit export

The host stores each policy decision beside its call, when it has a run store. `ExportAudit` writes
one JSON line per tool call:

```go sketch
err := host.ExportAudit(ctx, runs, app.RunID(), file)
```

| Field | Says |
|---|---|
| `principal` | who the session acts for, from `PolicyConfig.Principal` |
| `actingAs` | who made the call, from `PolicyConfig.ActingAs`. It is the agent when it acts for the principal with an exchanged token, or else whoever's credential it used |
| `decision`, `policy`, `reason` | what the policy said |
| `answer`, `answeredBy` | what the user said, and the label of the client they answered from. The label isn't a checked identity |
| `outcome`, `detail` | what happened: `ok`, `tool_error`, `failed`, `denied`, `cancelled`, `unavailable` or `unfinished` |

`args` has the call's arguments, so an export can hold an email's text. `AuditRecords` returns the
same records as Go values. A run without a policy has no `principal` or `decision`. A sub-agent's
own calls aren't in it.

### What the check promises

| Case | What stops it |
|---|---|
| a path in the arguments, in any spelling | the check |
| a script nobody can read, such as `python3 -c` | the check, which says it can't tell |
| `go test ./...` or a script in the workspace opens `~/.zshrc` | only the sandbox's `DenyRead` |
| a sub-agent's call | nothing here; it has only the tools you gave it |

Put a file that must stay closed in `DenyRead`.

## Input transforms

An extension rewrites the user's text before the turn starts, such as `@main.go` into the file.

```go
package main

import (
	"context"

	"github.com/panyam/chakra/host"
)

type Extension struct{ host.BaseExtension }

func (e *Extension) Name() string { return "filerefs" }

func (e *Extension) InputTransforms() []host.InputTransform {
	return []host.InputTransform{func(ctx context.Context, input string) (string, error) {
		return expandFileRefs(ctx, input) // an error aborts the turn
	}}
}

// expandFileRefs stands in for the code that reads each @file.
func expandFileRefs(ctx context.Context, input string) (string, error) { return input, nil }

func main() {
	var _ host.Extension = &Extension{}
}
```

| Rule | Detail |
|---|---|
| order | registration order, each over the last one's output |
| result | the user message; history, store and model see it |
| error | fails the turn: no history, no run, no model call |
| surfaces | show what the user typed |

## Resources and prompts

Four read-only tools reach a server's resources and prompts: `list_resources`, `read_resource`,
`list_prompts` and `get_prompt`.

| Rule | Detail |
|---|---|
| offered | per step, only for servers that have resources or prompts |
| two such servers | `docs/read_resource`, `wiki/read_resource` |
| a server's own tool of that name | wins |
| `allow` list | must name them |
| `read_resource` | text as text, images as images, other binary as a note |
| `skill://` files | hidden; `load_skill` reaches skills, with approval |

## Skills

Skills are data, not code, so a skills server can poison context but can't act.
`ServerConfig.SkillsMode` sets how far the host trusts it.

| Mode | A skill enters context |
|---|---|
| `catalog` (default) | on `load_skill`, through approval, into tool history |
| `eager` | at connect, into the system prompt, with no gate |

`eager` breaks SEP-2640's rule against fetching a skill ahead of need. Use it only for servers you
trust.

| Setting | Effect |
|---|---|
| `ApprovalConfig.Rules` with `"load_skill": "ask"` | asks per activation, naming the skill |
| `ApprovalConfig.Remember` | remembers an approval for the skill's exact file digests |
| server changes a file | re-read on `resources/list_changed`; next load asks |
| `"dynamic"` files | asks every time |

### Skills from local folders

`Config.SkillDirs` or `WithSkillDirs` add folders, one skill per `<folder>/<name>/SKILL.md`. A
folder's label acts as a server id in `load_skill`, and can't equal a configured one.

| Rule | Detail |
|---|---|
| bad frontmatter | skipped with a `skill-skipped` event |
| missing folder | skipped quietly |
| symlinks | followed. In a folder that isn't `Own`, one that leads out of `Within` skips the skill |
| same files in two folders | listed once, from the first folder |
| files | listed with `sha256:` digests; an edited SKILL.md asks again |
| `Own` folder | the user's own; others rank below the host's instructions |
| `allowed-tools` | grants tools for the rest of the turn |
| `Bash(git tag *)` | grants `shell` calls starting `git tag` |
| `Read`, `Write`, `Edit`, `Glob`, `Grep` | grant chakra's file tools |
| a chakra tool name | grants that tool |
| other entries | shown in the ask, ignored |
| no `allowed-tools` | the load counts as read-only, so `read-only-auto` runs it unasked |
| grant needs | a person's approval, unless the folder is `Own` |
| grant limits | deny rules, forbidden commands and sandbox escapes win |
| mode `allow` | a grant changes nothing |

Surfaces fill folders from the workspace with `surfaces.WorkspaceSkillDirs`.

## Roots and file inputs

`Config.Roots` or `WithRoots` declare directories to servers as roots. With none, the host
doesn't advertise the capability.

| Behavior | Detail |
|---|---|
| stateless wire | the server asks inside a tool call (SEP-2322) |
| session wire | also asks after `notifications/roots/list_changed` |
| `App.SetRoots` | swaps the list, notifies session-wire servers |
| `App.AddRoot`, `/add-dir <path>` | adds one root for the session |
| `NewFoldersExtension` | gives the model `add_folder`: the user approves, and a missing folder is created |
| `WithAllowedRoots` | `AddRoot` refuses a directory outside these; agentweb sets it. `add_folder` may also create one directly beside them |
| after a restart | the run's `folders` label has the added ones, and a resumed session gets them back. One that is gone is skipped with a warning |
| no roots at start | can't add later; capabilities fix at initialize |
| surfaces | agentchat, agentweb and the harness pass their file roots |

```mermaid
sequenceDiagram
  participant U as user
  participant A as App.AddRoot
  participant E as RootAdder extensions
  participant S as servers
  U->>A: /add-dir ../sibling
  A->>E: AddRoot, in order
  alt one refuses
    A->>E: RemoveRoot on the earlier ones
  else all accept
    A->>S: SetRoots
  end
```

With roots, the host fills SEP-2356 file arguments (`x-mcp-file`) from workspace paths.

| Rule | Detail |
|---|---|
| relative path | from the first root |
| outside every root | refused, after symlinks resolve |
| type or size wrong | an error to the model; the server isn't called |
| no roots | file arguments stay plain strings |

## Servers

### Wire

```json
{"id": "notes", "url": "http://localhost:8080/mcp", "wire": "stateless"}
```

| `wire` | Speaks |
|---|---|
| `legacy` | `initialize`, then a session |
| `stateless` | SEP-2575, a `_meta` envelope per call |
| `adaptive` | `server/discover`, falling back to legacy |
| unset | `MCPKIT_CLIENT_MODE`, then `client.DefaultClientMode` (legacy) |

### Headers, tool lists and prefixes

```json
{"id": "acme", "url": "https://mcp.acme.example/mcp",
 "headers": {"X-Api-Key": "${ACME_KEY}"}, "deny": ["delete_project"]}
```

| Rule | Detail |
|---|---|
| `${NAME}` | the only substitution form |
| unset or empty variable | server skipped with a warning; a required one fails boot |
| header values | never logged or emitted |
| `auth` vs header | `auth`'s `Authorization` wins |
| command servers | take `env`, not `headers`; `${NAME}` works in `env` with the same rules (#679) |
| `allow` or `deny` | one or the other; the server's own names |
| `["*"]` | allows every tool; only in `allow`, and alone |
| empty list | fails validation |
| unmatched entry | one warning after the first tool list |

`host.ServersFromMCPJSON(data)` loads an existing `mcp.json` file (#679). Each `mcpServers` entry becomes a
`ServerConfig` named by its key. `allowedTools` and `excludedTools` become
`allow` and `deny`, and `description` goes on `ServerConfig.Description`
for the caller's own prompt. A `type` of `sse` is refused.

A ported program keeps its own tool names with `toolPrefix`.

```json
{"id": "booking", "url": "http://localhost:8081/mcp", "toolPrefix": "booking_", "deny": ["cancel_booking"]}
```

| Rule | Detail |
|---|---|
| model sees | `booking_search_flights`; the server gets `search_flights` |
| prefixed name used by | approval rules, spotlight, persona `allow`, tool events |
| two servers, two prefixes | no `id/name` qualification |
| prefix | letters, digits, `_`, `-`, `.`; up to 64 |

`HostEvent.ToolSource` names the server, Go source or extension behind a call. It is empty for a
tool the model made up.

A child agent's tool events carry it too, on `HostSubAgentEvent`:

| Child | `ToolSource` resolved against |
|---|---|
| persona, fan-out member, team member, pooled agent | the servers' tools and `WithToolSource` sources |
| an extension's child (`SubAgentUser`) | the main agent's tools |
| an agent a server advertises | that server |
| `signal_parent`, `transfer_to_<name>` | no source; empty |

### Servers over stdio

```json
{"id": "repo", "command": "npx", "args": ["-y", "some-mcp-server"],
 "envPass": ["GITHUB_TOKEN"], "env": {"LOG_LEVEL": "warn"},
 "startupTimeoutSec": 20, "callTimeoutSec": 60}
```

| Rule | Detail |
|---|---|
| features | the same as a URL server |
| environment | empty, plus `PATH`, `HOME`, set `envPass` names, `env` |
| process | mcpkit's stdio transport owns it (A12's exception) |
| stop | on `App.Close`: SIGTERM, then SIGKILL |
| crash | in-flight call fails as not available; not re-sent |
| next call | starts a fresh process |
| `startupTimeoutSec` | bounds start and `initialize`; then retries in background |
| `callTimeoutSec` | per call; URL servers too |
| stderr | to the host logger, a line at a time |
| `/servers` | shows a crash only after a reconnect fails |

### Server instructions

| Server `instructions` | Detail |
|---|---|
| placed | after `Config.Instructions`, before skill blocks, in config order |
| header | untrusted-origin, naming the config id |
| `ServerConfig.Skills` off | still included |

## Testing

Tests run offline against in-process mcpkit servers, `chakratest.StubProvider` and a canned
reader. Run `cd host && go test -race ./...`, or `make test` from the root.

| See | For |
|---|---|
| `examples/agent-async` | a golden-transcript scenario |
| `surfaces/chat` | the terminal CLI built on this package |
