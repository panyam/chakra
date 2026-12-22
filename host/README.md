# host

The reusable host application core for the chakra agent SDK. It takes the
pieces of `chakra` (Provider, Runner, ToolSource, elicitation, injection/trigger
policies) and assembles them into a runnable host. It commits to no particular
UI. A terminal CLI and a future web-chat surface both build on it, and they
differ only in the reader/writer you hand it (stdin/stdout versus a socket).

It is a nested Go module (`github.com/panyam/chakra/host`) under `chakra`. Its
dependencies are heavier (ext/auth, ext/skills, ext/tasks, events client,
gocurrent), and nesting keeps them out of the lean `chakra` module.

## What lives here

- **Config loading** (`config.go`): `Config`, `LoadConfig`, and the provider /
  server / auth / event / trigger sub-configs. This is the bulk of the package.
  It covers where and how to load providers, servers (with per-server auth),
  tool allowlists, skills, events, and triggers.
- **The App** (`app.go`): `NewApp(cfg, out, in, opts...)` builds the Runner, the
  aggregated tool sources, the FanIn event consumption loop, the injection and
  trigger policies, and background-task bookkeeping. `RunTurn` drives one turn;
  `REPL` drives an interactive loop; `Close` tears down.
- **Stopping a turn, and sending a message once** (`turnctl.go`,
  `submitonce.go`). Every turn has an id. `HostUserInput` and the turn's end
  event have it in `TurnID`. `App.CancelTurn(id)` ends that turn and does
  nothing once it has ended. The turn rolls back and emits `HostTurnCancelled`
  (#553). `Submit` with a `TurnOptions.ClientMessageID` runs that message once.
  A resend waits for the first `Submit` and returns its result. The last 16 ids
  are kept in the run's `client-messages` label, so this holds after `Resume`
  too (#552). `Close` cancels the running turn and waits for it.
- **Message ids and run ids** (#654, #655). The turn id is the id of the turn's
  user message. The Runner gives each message after it the id `<turnID>.<n>`,
  and puts that id on the message's events as `Event.MessageID`. A steer's
  message has the steer's `ClientMessageID`. The RunStore keeps the ids, so
  `LoadRun` returns the ids the live events had. Every `HostEvent` has the
  session's run in `RunID`. A new session's first user-input event has none,
  because the run is created after it and announced by `HostSessionChanged`.
  An `Observer` may call `RunID` from `On`. It must not call anything that runs
  a turn, swaps the session or emits an event (see `Observer`'s doc).
- **Meta-tools** (`metatools.go`): host-local tools that let the model manage
  its own async work (`subscribe_events`, `create_trigger`, `list_tasks`,
  `cancel_task`, and friends), installed under source id `host`. Only
  `metaTools: true` offers them. Configured events and triggers subscribe to
  event streams without offering the model these tools (#383).
- **Surface seams**: terminal elicitation UI (`elicit.go`) and rendering
  (`render.go`). Swap these for a different surface.
- **Subscriptions and background tasks** (`subscription.go`, `tasks_bg.go`):
  event-stream lifecycle and detach-after-grace task execution.

## Options

- `WithProvider(p)` — supply the LLM Provider (e.g. `chakratest.StubProvider` for tests,
  `provider.OpenAI` for a real model). Picture a server with one App per chat
  session. It builds one provider with `DefaultProviderBuilder(conn)` and gives
  it to every App. A connection's `entra` block applies there too, so the Apps
  share one Entra token (#597).
- `WithTracerProvider(tp)` — SEP-414 tracing.
- `WithLogger(l)` — structured logging.
- `WithRunStore(store)` — session persistence. When a turn completes, its
  messages and event stream are appended to a run in the store.
  `store.NewInMemoryRunStore` serves in-process resume/fork. For sessions that
  survive a restart, use `store/redis` or `store/gorm` (Postgres, or a
  serverless SQLite file). `App.AttachRun` names or resumes a session at
  startup; `App.Resume` and `App.Fork` switch runs mid-session (`/resume <id>`,
  `/fork [id]`, `/session` in the REPL). A failed or cancelled turn persists
  nothing. If persisting fails, the host renders a warning and the turn still
  succeeds.
- `WithServerTokens(func(serverID string) core.TokenSource)`: this App's own
  bearer token for a server, in place of the server's `auth` block (#498).
  Picture a web app with one App per signed-in user, where each agent acts in
  the same MCP server for its own user. The server reads each caller's subject
  from the token's claims, so alice's App needs a token for alice. An `auth`
  block reads one token from the environment, so every App would send the
  same one. A nil source leaves that server to its `auth` block. The client
  asks the source before each request, so a source can refresh. Mint the token
  for the server as its audience, or exchange the user's own token for one
  (RFC 8693). Don't forward the user's token, since MCP forbids token
  passthrough. copilot's `web/` example mints one per user
  (`examples/agents/copilot/README.md`, "The board in a browser").
- `WithToolResultStore(store)` — backing store for tool-result offloading
  (`Config.Offload`). A result over the threshold is stored out of band, and
  the model gets a compact stub plus a `read_tool_result` tool. If you omit the
  option, offloading uses an in-memory store. Pass a durable store if blobs
  should survive restarts. The durable options are `store/redis`,
  `store/gorm`, and the dependency-free `store.NewFileToolResultStore(dir)`.
  The file store needs no server, and its blobs are files the agent can also
  read directly. `Config.Offload` sets the byte threshold, preview length, and
  per-tool overrides, and a nil `Config.Offload` turns offloading off.
  Images, audio and embedded blobs have their own cutoff,
  `mediaThresholdBytes`, which defaults to 1 MB per item. A vision model keeps
  seeing a smaller screenshot inline. A bigger one becomes a stub line such as
  `part 1: image/png, 3.0 MB`, and `read_tool_result(ref, part=1)` returns the
  image itself (#2).
- `WithToolSource(id, src)`: a Go tool source, such as an `agent.FuncSource`, beside the servers
  (#657). See "Tools in Go, and your own step stages" below.
- `WithStepStages(stages...)`: step stages for the main agent, such as a stuck detector with its
  own key (#658). See the same section.

## Tools in Go, and your own step stages

Picture a server with three small tools of its own: the current date, the weather and a web
search. It could run an MCP server for them on loopback and point a `ServerConfig` at itself.
`WithToolSource` skips that. The source joins the App's tools under its id, as a server does
(#657).

- Say a source's tool and a server's tool share a name. The model gets both as `id/name`, as for
  two servers.
- `/tools` lists the source's tools, and `App.ServerTools(ctx, id)` returns them.
- Sub-agents, fan-out members and a team see them, since those get the servers' tools.
- `NewApp` fails when the id is empty, holds `/`, or is already a server id, a skill folder
  label, an extension name or another source's id.
- Spotlight treats the output as world, unless `spotlight` labels the tools.

Say a small model then calls `now` five times in a row. `agent.NewStuckDetector` catches a repeat,
but its default key hashes each result, and the time moved between calls. So no two steps match.
`WithStepStages` installs a detector whose key blanks the time (#658). Its stages run before every
model call of the main agent, after the host's stages and the extensions' stages, ordered by
scope. Sub-agents don't run them.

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

The detector emits `EventStuck` on a match, and `CollapseStuckSteps` sends the next call one copy
of the repeated step. `docs/HOOKS.md` lists the other policies, under "Before each model call".

A config file can add a detector too, with the default key (#661):

```json
"stuck": { "repeats": 3, "window": 6, "policy": "collapse" }
```

- `repeats`, `alternations`, `errors`, `window` and `windowRepeats` mean what they mean on
  `agent.StuckConfig`. Zero takes the default.
- `policy` is `note` (the default), `collapse`, `drop-tools` or `stop`. `LoadConfig` and `NewApp`
  refuse any other value.
- The detector runs for the main agent only, after the step budget note.
- Set `stuck` or `WithStepStages`, not both. Two detectors each act on the same finding, so the
  model would get two notes.

## Approval prompts

Before a gated tool call runs, the host renders a question for the user. By
default it reads:

```
Allow tool call "edit_file" with {"path":"main.go","edits":[{"old":"func Old…?
```

That format suits a tool whose arguments are an opaque payload. It is wrong for
a tool whose arguments *are* the thing under review. The default trims the
arguments to 200 characters. A real edit doesn't fit in that, so the user can't
review it and is answering a question they cannot evaluate.

An extension supplies its own rendering for the tools it owns:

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

The host consults renderers in registration order, and the first claim wins.
If no renderer claims the call, the host falls back to the built-in format, so
a renderer only has to handle the tools it knows. The renderer now decides
whether to truncate, and moving that decision out of the host was the point.

`ext/files` is the worked example. It renders an edit as a diff and a
whole-file write as a capped preview.

The `info` carries the call **as it will execute**. Every middleware has
already rewritten the arguments by then, so the user approves exactly the call
that runs. If a renderer returns an empty string, the host treats it as having
declined, because an empty prompt would ask the user to confirm nothing.

### Approving part of a call

A renderer changes the question, but the answer is still yes or no. Some calls
have parts worth judging separately, such as the hunks of an edit. For those,
an extension can supply an `ApprovalChooser` instead. When a chooser claims a
call, it replaces the yes/no ask. The host hands the chooser a `present` UI,
which is the same serialized elicitation seam, so the chooser's form reaches
every surface. The chooser shows its own form through `present` and returns an
`agent.Choice`. The choice says whether to run the call and with what narrowed
arguments, and it carries a note for the model about what was left out. The
host consults choosers in registration order, the first claim wins, and the
plain ask is the fallback.

Some surfaces only show accept and decline. Such a surface answers the form
with no fields, and a chooser should read that as approving the whole call.

## Sampling requests from servers

A connected MCP server can ask the host's model for a completion
(`sampling/createMessage`). The host only advertises that it can when the config
turns it on:

```json
"sampling": {"enabled": true, "connection": "openai", "maxTokens": 1000, "reviewResponse": false}
```

Unless the approval mode is `allow`, the host puts each request to the user
through the same queue as approval asks. The ask names the server and shows the
request's system prompt and messages. A headless `agentchat exec` answers no. A
declined request comes back to the server as an error and never reaches the
model.

- `connection` picks the model connection. Empty uses the session's chat
  provider. The request's model preferences are hints and don't choose it.
- `maxTokens` caps the reply, whatever the request asks for.
- `reviewResponse` shows the reply before it goes back, so nothing the model
  wrote reaches a server unseen.
- Only text content is supported; a message with an image or audio is refused
  with an error naming it.

Each answered request posts a line with its token use and the session's running
total. The request isn't charged to a turn's tree budget. It arrives on the
server's connection, outside any turn, so the host has no turn to attribute it
to.

Sampling is marked deprecated by SEP-2577 in mcpkit (removal deferred), so this
covers servers that still use it.

## Screening

`Config.Screening` checks what comes into the agent (#83). Say a user pastes a page that holds an
instruction spelled in Unicode tag characters. They can't see it, and the model can. With the
defaults, the host flags the message and tells the surfaces, and the turn runs. Tool output gets
the same characters stripped, with a line telling the model how many it lost.

```json
"screening": {"hidden": "block", "toolOutput": "strip", "judge": true, "allowOnError": false}
```

- `hidden`: `flag` (default), `block` or `off`, for zero-width characters, bidi controls and tag
  characters in the user's message.
- `toolOutput`: `strip` (default) or `off`.
- `judge`: asks the session's model whether each message is an injection or jailbreak attempt.
  It makes one model call per message, so it is off by default. It fails closed: a judge
  that can't answer blocks the message, unless `allowOnError` is set.

A block fails the turn with `ErrMessageBlocked`. The message never joins the history and never
reaches the model. Later screens still see it, so a judge can catch the second half of an attack
split across turns. The blocked list resets when the session switches runs.

## Taint gate

Say the agent fetches a page under approval mode `allow`, and the page tells it to delete a file.
Spotlight fences the page, but a model can still obey it. With the taint gate on, the host asks
the user before the delete (#531).

```json
"approval": {"mode": "allow", "taintGate": true}
```

The gate uses `agent.Taint`. A tool's output taints the session when Spotlight's rules label it
`world` or `agent`, including Spotlight's `tools` entries. Output from the operator or a connected
server doesn't taint. Once some tainted output is in the session, every destructive call asks,
under every mode, and the user's own requests ask too. So the gate is off by default.

Extension classifiers rule first. When `ext/exec` rules `git status` read-only, the gate leaves it
alone. When the user refuses a flagged call, the model is told why the call was flagged, and that
the rest of the request still stands. A new run starts with no taint, and a resumed run gets its
taint back from its history.

## Input transforms

An extension can rewrite what the user typed before the turn is built. For
example, a transform could expand `@main.go` to the file's contents:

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

Transforms run in registration order, each over the previous one's output, so
when two extensions both claim `@` the earlier one sees it first. The expanded
text becomes the user message. History keeps it, the session store persists it,
and the model reads it. An error fails the turn before anything is touched. No
history entry is written, no run is created and no model is called. The user
asked for that reference and didn't get it, so the turn stops.

Surfaces still show what the user typed rather than the expansion (#106).

## Resources and prompts

The model can read a server's resources and use its prompts through four read-only tools:
`list_resources`, `read_resource`, `list_prompts` and `get_prompt`. The host asks each server on
every step whether it has resources or prompts, and offers a pair only when it does. A server's
own tool with one of these names wins.

- With one such server, the model sees the bare names. With two, it sees `docs/read_resource` and
  `wiki/read_resource`, as for any tool two servers share.
- A server's `allow` list covers these tools too, so a server with `allow` set offers them only if
  the list names them.
- `read_resource` returns contents the way a tool result returns an embedded resource: text as
  text, an image as an image the model sees, other binary data as a note.
- `skill://` files are hidden and can't be read. A model reaches a skill through `load_skill`,
  which asks for approval first (see "Skills trust model").

## Skills trust model

Skills are data, not code (`ext/skills` is enforced no-exec). So a skills
server can poison the context, but it can't cause side effects.
`ServerConfig.SkillsMode` sets how far the host trusts a skills server.

The default is `"catalog"`. In that mode a skill enters context only when the
model calls `load_skill`. `load_skill` is an ordinary tool, so it goes through
the approval ladder. To confirm each activation, set
`Approval.Rules["load_skill"] = "ask"`, and the prompt names the requested
skill. The fetched body goes into tool history rather than the system prompt,
so it has less authority.

`"eager"` splices full skill bodies into the system prompt at connect time with
no per-skill gate. SEP-2640 says a host MUST NOT fetch a skill ahead of need.
Eager mode accepts breaking that rule, so it is opt-in, for servers you trust.

`Approval.Remember` remembers a `load_skill` approval for that skill's exact
files. When you approve, the server has listed a uri and digest for each file,
and the remembered approval covers exactly that list. When the server changes a
file it announces `resources/list_changed`, the host re-reads its skills, and
the next load asks again. If a skill's files are `"dynamic"`, the host asks
about it every time. See the `SkillsMode` godoc in `config.go`.

### Skills from local folders

`Config.SkillDirs` (or `WithSkillDirs`) adds folders of skills to the same
catalog. Each skill sits at `<folder>/<name>/SKILL.md`. Each folder has a
label, and the label acts as a server id. It names the source in the catalog,
and it goes in `load_skill`'s `server` argument when two sources share a skill
name. It can't equal a configured server's id.

- If a skill's frontmatter is malformed (no description, or a name that isn't
  hyphen-case or doesn't match its folder), the host skips it with a
  `skill-skipped` event and loads the rest of the folder. A folder that doesn't
  exist is skipped quietly.
- Every file in a skill is listed with a `sha256:` digest, as a server would
  list it, so a remembered approval covers exactly those files. An edited
  SKILL.md is refused when loaded, the folder is re-read, and the next load
  asks again.
- A folder marked `Own` is introduced as the user's own. Any other folder is
  repository content, followed for work there and ranked below the host's
  instructions.
- `allowed-tools` frontmatter grants tools for the rest of the turn once the
  skill loads (#187). `Bash(git tag *)` grants `shell` calls whose argv starts
  `git tag`. `Read`, `Write`, `Edit`, `Glob` and `Grep` grant chakra's file
  tools, and a chakra tool name grants that tool. Other entries, path-scoped
  ones included, are shown in the ask and ignored.
- A project or server skill grants only after a person approves the load. The
  ask lists the grants, and the load asks even where `load_skill` would
  otherwise run unasked. A skill from an `Own` folder grants whenever it loads.
  An approval covers the skill's exact files, so an edited skill asks again.
- A grant only replaces an ask. A deny rule, a forbidden command and an
  escalation out of the sandbox still win. Under `allow` mode a grant changes
  nothing.

Surfaces fill these in from the workspace; see `surfaces.WorkspaceSkillDirs`.

### Workspace roots

`Config.Roots` (or `WithRoots`) lists directories, and the host declares them
to MCP servers as roots. With at least one root, every client advertises the
`roots` capability and answers `roots/list` with `file://` URIs. A server can
then find the project it works on, such as a language server behind MCP or a
repo tool. With no roots, the capability isn't advertised at all.

- On the stateless wire a server asks inside a tool call (SEP-2322 input), and
  the host answers like any other mid-call input. On the session wire it can
  also ask on its own after `notifications/roots/list_changed`.
- `App.SetRoots` swaps the list and sends that notification to every connected
  session-wire server. The stateless wire has no such notification, and its
  servers see the new list on their next ask. A host that started with no roots
  can't add them later, since capabilities are fixed at initialize.
- agentchat, agentweb and the coding harness confine `ext/files` and `ext/exec`
  to a set of roots, and they pass those same roots here.
- `App.AddRoot`, and the `/add-dir <path>` command, add one root for the rest
  of the session (#506). The host first calls `AddRoot` on every `RootAdder`
  extension, so `ext/files` and `ext/exec` accept the new directory too. Then
  `SetRoots` declares it. If an extension refuses, the others undo the change
  and nothing is declared. A relative path starts from the first root.

With roots, the host also declares SEP-2356 file inputs. A server tool can then
take a file argument (`x-mcp-file`), and the model fills it with a workspace
path, such as `badge.txt`. The host reads the file and sends its contents as
the data URI the server expects.

- A relative path starts from the first root. A path outside every root is
  refused, after symlinks resolve.
- The server's accepted types and size limit are checked before the call. A
  file that fails, or a refused path, comes back to the model as an error, and
  the server isn't called.
- A root added with `SetRoots` counts from the next call. A host with no roots
  declares no file inputs, so servers show their file arguments as plain
  strings.

### Which wire a server gets

mcpkit's client speaks two MCP wires. The legacy wire runs `initialize` and
keeps a session. The stateless wire (SEP-2575) skips `initialize` and sends a
`_meta` envelope on every call. A server's `wire` setting picks one:

```json
{"id": "notes", "url": "http://localhost:8080/mcp", "wire": "stateless"}
```

- `legacy` and `stateless` speak that wire only.
- `adaptive` sends `server/discover` first, and falls back to legacy when the
  server doesn't answer it.
- With no `wire`, mcpkit decides. It reads `MCPKIT_CLIENT_MODE` first, then
  `client.DefaultClientMode`, which is legacy. A `wire` setting beats both.

### Headers and tool lists

A URL server can take HTTP headers, with values read from the environment (#545):

```json
{"id": "acme", "url": "https://mcp.acme.example/mcp",
 "headers": {"X-Api-Key": "${ACME_KEY}"}, "deny": ["delete_project"]}
```

- The host replaces each `${NAME}` when it builds the client, and substitutes no other form. Say
  `ACME_KEY` is unset or empty. The host skips the server and warns with the variable's name.
  A `required` server fails boot instead. A header value never goes to a log or an event.
- An `auth` block's `Authorization` wins over a header of the same name. A command server takes
  `env`, not `headers`.
- `allow` offers only the listed tools, and `deny` hides the listed ones. Set one or the other.
  `["*"]` allows every tool, and so does leaving `allow` out. An empty list fails validation,
  since `"allow": []` reads as "none". `"*"` must be the only entry in `allow`, and `deny` can't
  hold it.
- After a server first lists its tools, the host warns once about any `allow` or `deny` entry
  that matches no tool, such as a misspelled name.

A program ported from another stack often names server tools its own way, such as
`booking_search_flights`, and its prompts and evals already use those names. `toolPrefix` keeps
them (#659):

```json
{"id": "booking", "url": "http://localhost:8081/mcp", "toolPrefix": "booking_", "deny": ["cancel_booking"]}
```

- The model sees `booking_search_flights`, and the server gets a call to `search_flights`.
- Approval rules, spotlight labels, a persona's `allow` and tool events use the prefixed name, as
  the model does. `allow` and `deny` on the server take the server's own names, as above.
- Two servers with the same tool and different prefixes need no `id/name` qualification.
- A prefix holds letters, digits, `_`, `-` and `.`, up to 64 of them.

Every tool event also has `HostEvent.ToolSource`: the server id, `WithToolSource` id or
extension name that serves the call. A surface can show "booking / search_flights" without its
own lookup. It is empty for a name no source serves, such as a tool the model made up.

A child agent's tool events have it too, on `HostSubAgentEvent` (#661). The host resolves a
child's call against the child's own tools:

| Child | Resolved against |
|---|---|
| a persona, fan-out member, team member or pooled agent | the servers' tools and `WithToolSource` sources |
| an extension's child (`SubAgentUser`) | the main agent's tools |
| an agent a server advertises | that server |

A persona's `signal_parent` and a team member's `transfer_to_<name>` belong to no source, so
their events have no `ToolSource`.

### Servers over stdio

Some servers ship only as a stdio binary. Configure one with a `command`
instead of a `url`, in the `.mcp.json` shape:

```json
{"id": "repo", "command": "npx", "args": ["-y", "some-mcp-server"],
 "envPass": ["GITHUB_TOKEN"], "env": {"LOG_LEVEL": "warn"},
 "startupTimeoutSec": 20, "callTimeoutSec": 60}
```

It gets everything a URL server does (state in `/servers`, tools, skills,
instructions, events, roots), with a few differences.

- The process starts with an empty environment rather than the agent's. It
  gets `PATH` and `HOME`, the `envPass` names that the agent has set, and
  `env`. A server sees no credential unless it was given one.
- mcpkit's stdio transport owns the process (A12's sanctioned exception). It
  starts on connect and ends when the App closes, with SIGTERM and then SIGKILL.
- If the server crashes, the call in flight fails as not available now, and the
  model can retry or route around it. That call isn't re-sent, since it may
  have run already. The next call starts a fresh process.
- `startupTimeoutSec` bounds the start and `initialize`. A server that never
  answers fails and retries in the background, and boot goes on without it.
  `callTimeoutSec` works on URL servers too.
- Its stderr goes to the host logger a line at a time, tagged with the id.
- A crash shows up in `/servers` only once a reconnect fails. mcpkit's
  connection group doesn't notice a live drop yet.

A server can return `instructions` in its initialize result. They go into the
system prompt too, in their own section between `Config.Instructions` and the
skill blocks, in config order. Each section has the same untrusted-origin
header as a skill block. The header names the server by its config id, not by
the name the server reports. A server's instructions are included even with
`ServerConfig.Skills` off, since a server can send instructions without serving
skills, and a server that sends none adds nothing.

## Testing

The tests run fully offline against real in-process mcpkit servers, a scripted
`chakratest.StubProvider`, and a canned reader. See `examples/agent-async` for a
golden-transcript scenario and `surfaces/chat` for the terminal CLI built on
this package.

Run the module's tests with `cd host && go test -race ./...`, or `make test` from the repo root
to test every module.
