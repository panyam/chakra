# web — Connect bridge over the agent host

`agent/host.App` is the surface-agnostic host, and the terminal `cmd/agentchat`
drives it. `web` exposes the same `App` over a Connect RPC bridge with a live
event stream, so a browser can be another surface on the same running agent.
`web` is a thin projection. It holds only an `*App` and maps each RPC to an App
method. No web or proto type leaks back into `host` (agent/CONSTRAINTS A4/A6).

This is E3 of the web-UI epic (issue 1196, epic 1193). E4 (issue 1197) adds a
DockView + Solid frontend, and that frontend consumes this bridge. "Frontend"
below describes it.

## Surface

The proto is `chakra.web.v1.HostService` in `protos/`, with generated Go +
Connect under `gen/go/`.

| RPC | App method | Shape |
|-----|-----------|-------|
| `Watch` (server stream) | `App.Subscribe`, `App.SubscribeFrom` | the session replayed from the start or after `resume_cursor`, then live |
| `Submit` | `App.Submit` | run one turn, or steer the running one; a `client_message_id` runs once |
| `Cancel` | `App.CancelTurn` | stop the running turn; Watch shows `turn-cancelled` |
| `Dispatch` | `App.Dispatch` | run a slash command → `CmdResult` |
| `RespondToAsk` | `App.RespondToAsk` | answer a pending elicitation (first responder wins) |
| `ListSessions` | `App.SessionsPage` | one page of an App's persisted RunStore runs |
| `GetStatus` | `App.ModelLabel` / `App.RunID` | status-line read |
| `CreateSession` | `SessionManager.Create` | mint a fresh conversation (App) → its `session_id` |
| `ListWebSessions` | `SessionManager.Sessions` | the roster of conversations, newest `updated_at` first, with each one's title, times and owner |
| `ListProfiles` | (the `WithProfile` list) | the kinds of session `CreateSession` can build, `chat` first, for a "new session" picker |
| `CloseSession` | `SessionManager.Close` | close one conversation's App; with a store, the run is kept, and the next call resumes it |
| `DeleteSession` | `SessionManager.Delete` | close one conversation and delete its run, so nothing finds it again (#544) |
| `ResizeProcess` | `App.ResizeProcess` | fit a tty process's terminal to the Tools panel's terminal view (#218) |
| `WriteProcess` | `App.WriteProcess` | send what the user types in a terminal view to the process; not gated, not shown to the model |

### Multi-session (epic 1193)

One agentweb server hosts many concurrent conversations, each with its own
live `host.App`. Every request carries a `session_id` routing field on its
envelope, and that field selects which App handles the request. A
`SessionManager` in `sessions.go` owns the Apps, keyed by id. It builds new ones
on demand from a factory, which makes a fresh App from the server's config.
`HostService` routes each RPC through it, and an unknown `session_id` gets
`CodeNotFound`. An **empty** `session_id` resolves to a default session created
at startup. Some clients predate multi-session and send no `session_id`, and the
current frontend is one of them. Those clients keep working unchanged.

`session_id` is a routing field on the request, and never part of an event
payload. So the `Frame` is still event-flat (A2). `web.HandlerWithSessions(mgr)`
serves the multi-session mux. `web.Handler(app)` is still the single-App
shortcut. It wraps `app` as the default session with no factory, so
`CreateSession` is unavailable.

`ListSessions` and `ListWebSessions` are distinct. `ListSessions` pages an
App's persisted RunStore runs, which is history inside one conversation.
`ListWebSessions` lists the roster of concurrent conversations themselves.

A browser session-switcher UI (open / list / switch conversations) is a
follow-up; this slice is the backend + wire + tests.

Each `WebSession` carries a `title`, `created_at`, `updated_at` and `owner`.
The title starts as the first line of the first user message, cut to 60
characters. `SessionManager.Submit` sets it, and `HostService.Submit` calls
that. A server that drives the Apps itself calls `SessionManager.Submit` too,
instead of `App.Submit`, so its sessions get the same title (#653). A host replaces it with `SessionManager.SetTitle`, for example
with a title a model wrote after the first turn. With a session store, the
title and owner are labels on the session's run (`agent.CreateRunRequest.Labels`),
and the times come from the run, so all four survive a restart.

Say each session runs its own scenario, with its own prompt, tools and
servers. `NewSessionManagerFor` takes a factory that gets a `SessionSpec`
with the session's id and labels (#676). `CreateWith` writes the labels on
the run when it creates it. After a restart, `Get` passes the factory the
labels stored on the run, so the session gets the same App back. The names
`owner`, `title`, `session` and `client-messages` are reserved.

`SessionManager.Accept` hands a session a message and returns once the
session accepts it, for a POST that answers at once while the turn streams
elsewhere (#677). It reports `Resent` for a `ClientMessageID` the session
already has, also after a restart, and `Steered` for a message that joined
a running turn.

`DeleteSession` removes a conversation for good. It closes the App, deletes
the run from the store, and removes a coding session's files. Under
`WithIdentity` only the owner can delete. The default session can't be
deleted (InvalidArgument). When the store isn't an `agent.RunDeleter`, the
RPC answers Unimplemented and leaves the session open.

### Stopping and resending a turn

Say a browser sends a message and its connection drops before the reply.
The turn keeps running, because `Submit` runs it apart from the request. The
page doesn't know whether the message arrived, so it sends it again with the
same `client_message_id`. The server runs no second turn. The resend returns
what the first `Submit` returned. The same id with other input is
AlreadyExists. The session's run keeps its last 16 ids, so a resend after a
restart also runs no turn (#552).

`Cancel` stops the running turn. Its `turn_id` is the `TurnID` on the turn's
`user-input` frame. That id is the `client_message_id` when the page sent one.
A stop for a turn that already ended does nothing, so it can't end the next
turn. Watch shows `turn-cancelled`, and the turn's `Submit` fails with
Canceled (#553). `GetStatus` lists `client-message-id` and `cancel` in
`features`, so a page shows a stop button and resends only on a server that
has them.

### Signed-in users (`WithIdentity`)

Picture an app where people sign in and each has their own conversations.
`WithIdentity(func(*http.Request) (string, error))` names the caller of each
request. `CreateSession` records that subject as the session's owner, and
every other call on the session from another subject is `PermissionDenied`.
`ListWebSessions` returns only the caller's sessions. A request with no
subject is `Unauthenticated`. The default session has no owner, so nobody
reaches it. `<chakra-chat>`'s `token` attribute arrives as
`Authorization: Bearer <token>`, as well as in `X-Agentweb-Token`.
`IdentityFromValidator` adapts an mcpkit `core.AuthValidator`, such as one from
`ext/auth` or oneauth, and names the user with `core.PrincipalFor`.
`rooms.JoinOptions.Subject` has the same function shape, so one function can
name the user to the session and to the page's room.

A session factory reads the owner with `SubjectFrom(ctx)`. It runs for
`CreateSession`, and again when a store-backed manager reloads a session
after a restart, after the owner check. Say each user's agent acts in an MCP
server for that user. The factory reads the owner, then gives the App a token
for the owner with `host.WithServerTokens` (#498). copilot's `web/` example
does this end to end.

With a session store, slash commands such as `/sessions` and `/resume` work on
the store, not on the roster. So the manager scopes each session's App to its
owner's runs (`host.App.ScopeRuns`, over `store.Scoped`). A user's `/sessions`
lists only their own runs, and `/resume` can't load anyone else's. The manager
applies the scope to each App it builds, so a factory needs no change.
`WithPrivateSessions` scopes each session's App to the session itself in the
same way.

### Frame envelope (A2)

`Watch` streams `Frame{kind, payload bytes}`, where
`payload = json.Marshal(HostEvent)`. The payload is the event's own A2 wire JSON,
a 1:1 projection. It is never a per-kind proto schema, because A2 forbids a
translation layer. The client decodes `payload` as JSON keyed by
`kind`. `Dispatch` uses the same `{kind, json}` shape for `CmdResult`.

The first `Watch` frame is a ready sentinel with an empty `kind`. The Connect
protocol flushes response headers on the first `Send`, so the sentinel opens the
stream promptly even on an idle session. Clients skip an empty-kind frame.

A few `HostEvent` kinds still carry live pointers, and `json.Marshal` can reject
them. They are `TaskStatus`, `Task`, and the `Failover` inside a command result,
and the already-filed issue 994 tracks them. Until they get serializable
snapshots, their frame carries a minimal `{kind}` payload so one un-serializable
event never stalls the stream.

## Serve

`web.Handler(app)` builds the mux. The mux serves HostService Connect handlers
under the proto service path, the frontend bundle under `/static/`, and the
server-rendered shell at `/`. The shell is `shell.go`, which uses stdlib
`html/template` with island holes + `data-layout`. `cmd/agentweb` is the thin
serve binary over the mux, the same way `cmd/agentchat` is thin over the host.

```
go run ./cmd/agentweb --addr :8090 --config path/to/host-config.json
```

agentweb has no terminal, so an approval ask waits until some surface answers
it through `RespondToAsk`, or until the turn is cancelled. A turn with no tab
open just waits at the ask (issue 121). Before that, the empty stdin declined
every ask on the spot.

The browser answers an ask from its `requestedSchema`, since the host reads
specific fields out of the answer. Approve on a plain approval sends
`confirm: true`, and a form with boolean fields (an edit's per-hunk approval)
shows one checkbox per field and sends each one's value. Until #124 Approve sent
no fields at all, which the host reads as a refusal. Fields that aren't boolean
aren't rendered yet. The answers are pinned by `testdata/asks/`, which both the
vitest and the Go tests read.

`Watch` streams over the Connect protocol, which supports server streams over
HTTP/1.1. So local dev needs no h2c.

The API only answers pages served from localhost, and requests with no `Origin`
only when their `Host` is localhost, so another site open in the browser cannot
drive the agent. To use agentweb from a phone on the LAN, allow the address the
phone opens:

```
go run ./cmd/agentweb --addr :8090 --allow-origin 192.168.1.5 --config ...
```

### An assistant on another page: `<chakra-chat>`

Say you have a web app of your own and want an assistant in a side panel. Load
the element from agentweb and drop it in, with no build step and no framework:

```html
<script type="module" src="http://localhost:8090/static/chakra-chat.js"></script>
<chakra-chat server-url="http://localhost:8090" profile="chat"></chakra-chat>
```

The element creates a session and streams it over `Watch`. It shows the
transcript, thinking, tool calls and pending asks, and it answers asks with
`RespondToAsk`. When it creates a session, it sets its own `session-id`
attribute and fires a `chakra-session` event with `{ sessionId }`. Put that id
back on the element after a reload, and the element resumes the session with
its history. Add `token` when agentweb runs with `--access-token`. It works the
same inside a React or Solid app, as a plain JSX element (#314).

The page runs on another origin, so the browser asks agentweb for CORS
permission first. agentweb grants it to the origins `--allow-origin` lists,
and to localhost on any port. The element bundles its own copy of Solid's
reactive core, to share the transcript logic with agentweb's page. It never
touches the page's own Solid or React. The bundle is about 140 KB minified.

#### Tool results as cards

Say the agent calls a `search_cars` tool, and the page wants the cars as a
list in the conversation, not as a line that reads `search_cars · done`.
Register a renderer for the tool:

```js
chat.renderTool("search_cars", (result, call) => {
  const ul = document.createElement("ul");
  for (const car of result.structuredContent.cars) ul.append(Object.assign(document.createElement("li"), { textContent: car }));
  return ul;
});
```

The element calls the renderer once for each successful result of that tool.
`result` has the tool's `content` and `structuredContent`, and `call` has its
id, name and arguments. The node goes in a `.line.card` with `data-tool`
set to the tool's name. It sits after the question and before the answer,
and it stays there in later turns. Return null to skip a card. A renderer
that throws shows a note in place of its card. Results that arrive before
`renderTool` get no card, and `renderTool` returns a function that removes
the renderer. A reload replays the session's events, so the cards come
back when the page registers its renderers in the same task that adds the
element. A tool's own MCP App `ui://` view will fill the same slot when
the page has no renderer for it (#87). `web/e2e/pages/card.html` is a working
page (#496).

#### Page tools through a relay room

Say the page wants the agent to act on what it shows, such as marking a line
or opening a record. The page's app runs a relay room, as mcpkit's
`experimental/ext/rooms` describes: a relay, a rooms bridge at `/mcp`, and a
join endpoint. mcpkit's `examples/rooms/lanternfall` is a whole app built that
way. Point the element at the join endpoint:

```html
<chakra-chat server-url="http://localhost:8090" room-join="/rooms/join"></chakra-chat>
<script type="module">
  const room = await document.querySelector("chakra-chat").whenRoom();
  room.registerTool({ name: "highlight", inputSchema: { type: "object" },
    async execute({ text }) { mark(text); return "highlighted"; } });
</script>
```

The element joins the room with `@panyam/mcpkit-rooms`, which it loads only
when `room-join` is set. `el.room` is that client's `ToolRoom`, and
`registerTool` takes WebMCP's shape. The element also shows a switch, "Let
the agent use this page". The page offers no tools to any agent until its user
turns it on. The element registers two tools of its own, `ask_yes_no` and
`ask_choice`. Each shows a question as a card in the transcript and returns the
user's pick to the agent. Set `chat-tools="off"` to leave them out.

The agent's session reaches the same room through config. It lists the app's
bridge as a server and attaches with `onConnect`:

```json
"servers": [{ "id": "app", "url": "https://app.example.com/mcp",
  "onConnect": [{ "name": "attach", "arguments": { "resource": "doc:42" } }] }]
```

The join endpoint's `RoomOf` and the `attach` resource have to name the same
room. The bridge agrees a page with the agents that act for the page's own
user, so the join endpoint's `Subject` and the agent's token have to name the
same user. `tests/chat_element_rooms_e2e` runs the whole arrangement on two
local origins. `examples/agents/copilot/web` is a kanban board built this way, with page
events that reach the agent through roomsevents (#397).

### A frontend of your own: `@panyam/chakra-web`

Say your app has its own frontend and talks to `HostService` from it, with no
`<chakra-chat>`. Install the client instead of generating one from
`host.proto` (#547):

```bash
pnpm add @panyam/chakra-web
```

It holds the generated `chakra.web.v1` client, `hostClient` and `scoped`,
`WatchStream`, and the `HostEvent` types. `WatchStream` reconnects after a drop
and sends `resume_cursor`, so the page neither repeats nor skips an event, and
its `onState` callback reports `connecting`, `open`, `reconnecting` and
`closed`. agentweb and `<chakra-chat>` build on the same package. Its source is
in `ts/`, and its README has an example. Each chakra release publishes it at
the release's version, so a client and a server with the same version agree on
`host.proto`.

### The coding agent at /code/

`--coding <dir>` also serves chakra's coding agent (`surfaces/coding`, #178), built from `dir`'s
`config.json` and `workspace.json`:

```
go run ./cmd/agentweb --config chat.json \
  --coding ../../examples/coding-harness --coding-fixture ../../examples/coding-harness/testdata/fixture
```

`/code/` is the same page, marked with the `coding` profile. When the browser has no coding session,
the page calls `CreateSession` with `profile: "coding"`, and the server builds one. Chat and coding
sessions share one `SessionManager`, so the Sessions panel lists both. Choosing a session of the
other kind opens its page. The origin check and the access token cover `/code/` too.

A coding session's id starts with `coding-`. `ListWebSessions` returns each session's profile and
page beside its id, and the page adds the sessions it hasn't seen to its Sessions panel, so a second
browser finds a coding session on the right page (#244). Sessions this browser closed stay out of
the list.

Each coding session works in `--coding-workspace` or in a fresh git copy of `--coding-fixture`.
Its file snapshots, and its fixture copy, go to a folder named by its session id under
`--coding-state` (default: `agentweb-coding` in the system temp dir), outside the workspace. With
`--session-store`, coding sessions persist like chat ones, and a config that sets `offload` keeps
offloaded tool results in the same backend. After a restart the next request
rebuilds the session on the same folder, so its fixture copy keeps the agent's edits. A session
whose folder is gone can't be resumed, and the page starts a fresh one. Without a store, closing a
session, or stopping the server, removes its folder.

`--coding-active`, `--coding-model` and `--coding-instructions` pick its starting connection, model
and instruction preset. The header's model picker lists the other connections in the coding
config, and switching takes effect on the next model call. `--coding` can't be
used with `--byok`, because the coding config holds the server's own keys. It's meant for local use.

`--coding-demo` runs every coding session on a scripted model instead of a connection, so `/code/`
needs no key. The script knows one task, the coding-harness fixture's broken `Sum`. It reads
`stats/stats.go`, runs the tests, patches the loop and runs them again, through the real tools and
approval prompts. `make dev` runs the coding demo this way (`docs/DEV_LOOP.md`).
Commands run with the full environment, and Linux has no exec sandbox yet (#32), so `/code/` is no
place for a hosted deployment.

Ctrl-C cancels every open `Watch` and `Submit` request, waits up to 3s for
handlers to return, then closes every session. Closing a session stops its
running turn.
There is no write timeout, because `Watch` lasts as long as a tab is open and
`Submit` as long as a turn.

## Deploy (App Engine)

`make deploy-web` from the repo root deploys to the `vibestitch` App Engine
project (`GCP_PROJECT=...` to change it), at
https://vibestitch.uc.r.appspot.com. It runs the web tests and rebuilds the
bundle. Then `deploy.sh` vendors the module, because the module's go.mod
replaces chakra and mcpkit with paths that don't exist once it's uploaded alone.
`deploy.sh` then adds the access token to a temporary copy of `app.yaml`,
deploys, and removes both. `make weblogs` tails the logs.

The first deploy writes a random access token to `surfaces/web/.agentweb-token`
(gitignored). Paste it into the Sessions panel once per browser.

`app.yaml` sets the following, each for the reason given.

- **One instance, basic scaling.** Sessions live in that instance's memory, so a
  second instance wouldn't have them, and basic scaling allows long requests.
- **`AGENTWEB_BYOK`** (`--byok`). The server holds no keys. The browser keeps
  its providers and keys in localStorage (the Sessions panel) and sends one key
  with the `CreateSession` that starts a session. The key then lives in that
  session's provider, in memory, until the session closes or the instance
  restarts. There's no default session, `ListWebSessions` is refused, and an
  empty `session_id` is NotFound. So a session is reachable only by its random
  id, and only the browser that created it has that id. The demo is one of the
  provider types, so the page is usable with no key at all.
- **`AGENTWEB_ACCESS_TOKEN`** (`--access-token`). Every API call needs it in
  `X-Agentweb-Token`. The origin check only stops other sites' pages; a script
  can send any Origin, so a public server needs this as well.
- **`AGENTWEB_WATCH_WINDOW=3s`.** App Engine standard buffers each response
  until it ends, so an open `Watch` never reaches the browser. With a window the
  server ends each `Watch` after 3s and the client reconnects, passing
  `resume_cursor` (the cursor of the last event it applied) so the replay isn't
  applied twice. Replies arrive in batches up to a few seconds late. The
  Conversation panel shows a waiting cell from submit until the turn's done
  event arrives. Live streaming is #165.
- **`AGENTWEB_ALLOW_ORIGIN`.** This variable replaces `--allow-origin`, and
  `$PORT` replaces `--addr`.

Switching sessions reloads the page, so every panel and the Watch stream start
over against the new session. The transcript comes back whole, because the host
announces each turn's input as a `user-input` event.

## Frontend (E4, issue 1197)

The frontend lives in `web/` and follows the diffpp/Agni pattern. A
server-rendered shell has island "holes", and SolidJS islands mount into them.
DockView provides the dockable desktop layout. Connect-Web clients are generated
from the same proto. The frontend reads E3's `Watch` server-stream **directly**
through connect-web, with no massrelay. massrelay is a later follow-up.

This slice ships one **Conversation** panel. It streams the live turn off
`Watch`, has a prompt box that `Submit`s, and shows an approval prompt on
`HostElicitRequest` that it answers via `RespondToAsk`. The panel works in both a
DockView desktop layout and a mobile-overlay layout. The observability panels
are E5 (issue 1198). They extend the panel registry in `web/src/dock.ts` and
reconcile into existing saved layouts.

The `HostService` client, the `Watch` subscription and the `HostEvent` wire
types come from `@panyam/chakra-web` in `ts/`, through the pnpm workspace
rooted here.

Layout map (`web/src/`):

| File | Role |
|------|------|
| `conversation.ts` | shared store: folds `HostEvent`s, drives `Submit` / `RespondToAsk` |
| `asks.ts` | builds an ask's answer from its `requestedSchema`: the checkboxes, then the result |
| `ConversationPanel.tsx` | the Conversation Solid island (transcript, ask prompt, compose box) |
| `dock.ts` | framework-neutral panel registry + saved-layout persistence + reconcile |
| `DockviewWorkspace.ts` | dockview-core glue: adopt island hosts into panels |
| `MobileOverlays.tsx` | phone layout: the chat as the hero, a bottom bar (Chat, Agents, Activity, Tools) and a More drawer (Memory, Budget) whose panels open over the tab with a back bar. Every panel remains mounted, only hidden |
| `mobilenav.ts` | the phone layout's navigation state and unread dots, with no DOM, so it's unit-tested |
| `StatusLine.tsx`, `status.ts` | the topbar status island (model and session), and the model picker that runs `/provider` when the session has connections to choose from |
| `page.ts` | tsappkit `IslandPage`: the island registry and the shared stores and `Watch` |
| `main.ts` | boot: starts the page once the DOM is ready |
| `settings.ts` | what the browser keeps in localStorage: access token, providers and their keys, its sessions |
| `sessions.ts` | the session lifecycle: create with a provider, switch, close, and why there's nothing to show |
| `SessionsPanel.tsx` | the Sessions panel over it (in the dock, and first in the phone layout's More drawer) |

`shell.go` writes a page spec into `#page-spec`. The spec names the islands for
the chosen layout and their `[data-slot]`s, which are `status` plus `dock` or
`mobile`. The registry in `page.ts` builds each island. The dock is a lazy
entry, so dockview-core loads only on the desktop layout. The dock's own panels
are still hand-mounted `SolidIsland`s. Dockview builds them in detached hosts,
not in slots, so the spec can't name them. Dockview 8 ships no CSS file, so
`build.mjs` extracts the stylesheet from its UMD build into
`static/dockview.css`.

### Run it (offline demo)

```
./run.sh          # builds the bundle, serves --demo on :8090
```

`--demo` wires in an offline, inexhaustible streaming provider, so it needs no
model or MCP server. Open `http://localhost:8090/` and send a message, and a live
turn streams into the Conversation panel. `?layout=mobile` (or the topbar Layout
select) switches to the phone layout. With no `?layout=`, a phone's user agent
gets it by default.

### Build / test the frontend

```
pnpm install     # here in surfaces/web: installs web and ts together
cd web
pnpm run build   # esbuild bundle → ../static (committed; Go embeds it)
pnpm run typecheck
pnpm run test    # vitest: Frame-decode, event fold, dock reconcile, status line
pnpm run e2e     # Playwright: drives the served page (needs Go; make test-web-e2e)
```

The Playwright checks in `web/e2e` run against the committed bundle in
`static/`, so rebuild it before running them after a frontend change.
A rebuild names its chunks by content hash, so it deletes old chunks and
writes new ones. Commit every file it writes with `git add static`, not
`git add -u`, which leaves the new chunks out and breaks the page in the
browser (#511). `TestEveryBundleChunkImportIsEmbedded` fails when one is
missing.
`internal/e2eserver` serves the page over two stub connections, and
Playwright starts it with `go run`.
Outside CI, Playwright reuses any server already on its ports (8099 and up,
see `web/playwright.config.ts`). If another process holds one, every check
fails against the wrong page. Check with `lsof -i :8099` first.

The built bundle is committed under `static/`, so `go build` and
`just test-agent` need no Node step. Rebuild it after a frontend change.
Suppose a rebase or merge conflicts in `static/`. Don't pick a side. Take either
copy, run `pnpm install --frozen-lockfile` and `pnpm run build` on the merged
sources, and stage the result. A fresh worktree has no `node_modules`, so the
install comes first. The chunk names are content hashes, so a rebuild also
renames chunks.

## Regenerating proto code

```
cd protos && buf generate          # Go + Connect (gen/go)
cd ts && pnpm run gen              # TypeScript client (ts/src/gen, in @panyam/chakra-web)
```
