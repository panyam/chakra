# web: the browser surface

`surfaces/web` serves agentweb, the browser UI for a running agent. The page and its bundle are
here. The API behind them is `HostService`, in the [server module](../../server/README.md), which
any other client can use too.

"Frontend" below describes the DockView + Solid UI (issue 1197).

## Serve

`web.Handler(app)` builds the mux. The mux serves HostService Connect handlers
under the proto service path, the frontend bundle under `/static/`, and the
[pages](#pages). The pages share one server-rendered shell. The shell is `shell.go`, which uses stdlib
`html/template` with island holes + `data-layout`. `cmd/agentweb` is the thin
serve binary over the mux, the same way `cmd/agentchat` is thin over the host.

```
go run ./cmd/agentweb --addr :8090 --config path/to/host-config.json
```

`--profile <name or folder>` gives the config, the workspace file and the session store in one flag,
and `agentchat up` attaches to that server. See
[profiles](../chat/README.md#keep-one-server-with-a-profile).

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

### Who can reach it

agentweb listens on every interface and has no sign-in. At startup it prints the
addresses that open it. Open one on a phone on the same network, and the phone
shows the same sessions.

The Stop button beside Send shows while a turn runs. It ends the turn for every
client, also one that a terminal started.

Anyone who can reach the server can send prompts and approve tool calls. With
`--workspace` and exec on, they can run commands on your machine. To restrict it:

| To allow | Start it with |
|---|---|
| only this machine | `--addr localhost:8090` |
| only people with a shared token | `--access-token <token>` |

Sign-in with one account per person is #726.

Another site open in your browser can't drive the agent, because the API checks
which page a call comes from. It accepts pages on localhost, and a page opened by
IP address that calls that same address. A hostname needs a flag:

```
go run ./cmd/agentweb --allow-origin mymac.local --config ...
```

### Open a session on a phone

Press **Share** on a session's page, or type `/share` there or in `agentchat --connect`. You get a
link and a QR code for each address of the server. Scan one, and the phone opens the live session.

| Address | Included |
|---|---|
| this machine's on your network or VPN | always, with the main network first |
| the one you are connected through | when another device could use it |
| a tunnel's or a proxy's | with `--public-url https://devbox.example.com`, which repeats |
| your router's public address | never. It works only if the router forwards the port |

Anyone who opens a link controls the session. With `--access-token` the page asks for the token, and
the link doesn't contain it. A page opened at a `--public-url` may call the API, so that name needs no
`--allow-origin`. `AGENTWEB_PUBLIC_URL` sets the same list, separated by commas.

A server started with `--addr localhost:8090` and no public URL has no links, and Share says how to
change that.

### Sessions that message each other

Chat and coding sessions can list the server's other sessions and message them. Tell one "when the
parser fix is in, tell the release-note session", and that session starts its next step by itself. The
page shows who sent the message. See "Messages between sessions" in `server/README.md`. A `--byok`
server turns this off, because its sessions are private.

### Memory, compaction and telemetry

These flags mean what they mean in [agentchat](../chat/README.md#configure-it):

| Flag | Default | In agentweb |
|---|---|---|
| `--preset` | | how a chat session's agent behaves ([presets](../chat/README.md#choose-how-it-behaves-with-a-preset)), unless the new session picks another. A coding session starts from `coding` |
| `--memory` and `--memory-*` | off | each session has its own notes, so there is no `--memory-session-scoped` |
| `--memory-embed-model` with `--byok` | | refused, because it would spend the server's key on visitors |
| `--compact-tokens`, `--compact-keep-recent` | the config's | |
| `--exporter`, `--otlp-endpoint` | off | one exporter for the whole server |

Notes are in memory and end with the server, unless `--session-store` is postgres and there is an
embedding model. Deleting a session does not delete its notes from postgres.

### An assistant on another page: `<chakra-chat>`

Say you have a web app of your own and want an assistant in a side panel. Load
the element from agentweb and drop it in, with no build step and no framework:

```html
<script type="module" src="http://localhost:8090/static/chakra-chat.js"></script>
<chakra-chat server-url="http://localhost:8090" product="chat"></chakra-chat>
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
touches the page's own Solid or React. The bundle is about 160 KB minified,
or 56 KB compressed. The first diagram or colored code loads more files from
`static/blocks/`.

The panel is a `<chakra-chat-view>`, which formats markdown once a message is complete. Set its
`--chakra-*` colors on `<chakra-chat>` or above it (`ts/README.md`).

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

A tool without a renderer shows the start of its result under its line, drawn by content type
(`ts/README.md`, "Tool results"). Set `tool-results="off"` to show only that the tool ran. The
browser still gets the results, so the setting doesn't keep them secret.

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
in `ts/`, and its README has an example. For a chat box over a backend of your own, import
`@panyam/chakra-web/view` (#746). Each chakra release publishes it at
the release's version, so a client and a server with the same version agree on
`host.proto`.

### The coding agent at /code/

`--coding <dir>` also serves chakra's coding agent (`surfaces/coding`, #178), built from `dir`'s
`config.json` and `workspace.json`:

```
go run ./cmd/agentweb --config chat.json --coding ../../examples/coding-harness \
  --coding-workspace ~/src/mylib --coding-workspace ~/src/myapp
```

The coding agent is a [product](#pages) with its own list at `/code/sessions`. **New session** there
calls `CreateSession` with `product: "coding"`, and the server builds one. The origin check and the
access token cover its API calls too.

#### The folders a session works in

`--coding-workspace` names a folder that sessions can work in, and it repeats. The list page has
them as checkboxes, each with its git branch, and a new session works in the ticked ones.

| Rule | Detail |
|---|---|
| one folder | it is ticked already |
| several | none is, and a session needs at least one |
| the first ticked folder | is primary: relative paths and commands start there |
| names | the folder's own name, with parents where two match (`mylib/main`, `myapp/main`) |
| git | the diff, `/diff` and review cover every repository, also one the agent makes. Without any there are no git tools |
| `/add-dir` | accepts a folder on the list, or one inside it |
| the agent needs another folder | it calls `add_folder` and you approve. It can be inside a listed folder, or a new one directly beside it |
| two sessions in one folder | allowed. The list says "In use now by" while another session runs or waits there |
| after a restart | the session has the same folders, with the added ones. If the server no longer lists one, the session won't open and says which |

The server makes no worktrees or branches of its own. Ask for them in the prompt, such as "fix both
tickets, each in its own worktree", and the agent makes them with git.

A session edits files only in its folders. The sandbox in this example's `workspace.json` holds its
commands to them too, apart from the temp and cache paths in `ext/exec`'s README. A command can still
read outside them. The API has the same choice: `ListProducts` returns each folder as a source, and
`CreateSession` takes the ids of the chosen ones, never a path.

`--coding-fixture <dir>` takes the place of `--coding-workspace`. Each session then works in a fresh
git copy of `dir`, which suits a demo or an exercise.

#### State, models and the demo

A session's file snapshots, and its fixture copy, go to a folder named by its session id under
`--coding-state` (default: `agentweb-coding` in the system temp dir), outside the workspace. With
`--session-store`, coding sessions persist like chat ones, and each session's
images and big tool results go in `<session id>/blobs/`, in a folder beside the SQLite file
(`--blob-dir`). After a restart the next request
rebuilds the session on the same folder, so its fixture copy keeps the agent's edits. A session
whose folder is gone can't be resumed, and its page says so. Without a store, closing a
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
(gitignored). Paste it into the sessions page once per browser.

`app.yaml` sets the following, each for the reason given.

- **One instance, basic scaling.** Sessions live in that instance's memory, so a
  second instance wouldn't have them, and basic scaling allows long requests.
- **`AGENTWEB_BYOK`** (`--byok`). The server holds no keys. The browser keeps
  its providers and keys in localStorage (the sessions page) and sends one key
  with the `CreateSession` that starts a session. The key then lives in that
  session's provider, in memory, until the session closes or the instance
  restarts. There's no default session, `ListSessions` is refused, and an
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

### Pages

A product is a kind of session with pages of its own. Chat is one, and each `Product` with a `Path`
adds another.

| URL | Shows |
|---|---|
| `/` | the products, with how many sessions each has and how many wait for an answer. With one product it redirects to that product's list |
| `/chat/sessions` | chat's sessions |
| `/chat/sessions/{id}` | one chat session. The server starts with one called `default` |
| `/code/sessions`, `/code/sessions/{id}` | the same for the coding agent, with `--coding` |

`Session.path` in the API is a session's page. An id starts with its product's name, as in
`coding-1a2b`, so a session opened under another product redirects to its own page. Chat shows the
sessions of a product with no `Path`.

The list comes from the server, so every browser and `agentchat --connect` show the same sessions. A
visible page reads it again every 5 seconds.

| To | Do |
|---|---|
| see which session waits for an approval | look for the orange dot on the list. Blue means a turn is running. A session's page counts the others that wait beside **← Sessions** |
| change the order | click a column's header, and again to reverse it. The last used session is first by default. A phone has a **Sort by** menu |
| find a session | type in the search box. It looks at titles, folders, providers and ids, and every word has to match |
| see only some | the **Status**, **Folder** and **Used** menus. **Clear** shows everything again |
| start a session | **New session** |
| rename one | **Rename**. Every client gets the new title |
| delete one, with its history | **Delete**, then **Delete for good**. The default session has no Delete |

The order, the search and the filters are in the URL, so a reload and the Back button keep them. For
example, bookmark `/code/sessions?status=waiting` for the coding sessions that wait for you. The page
sorts and filters in the browser, over every session that `ListSessions` returns. The search doesn't
look inside conversations.

A `--byok` server refuses to list its sessions. The page then lists the ones this browser made, and
has the Providers form for their keys. A server with its own model refuses a provider, so the form
isn't there. `<chakra-chat>` has no list, and the page around it picks the session.

A session's transcript comes back whole on a reload, because the host announces each turn's input as
a `user-input` event.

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

The `HostService` client, the `Watch` subscription and the event
messages come from `@panyam/chakra-web` in `ts/`, through the pnpm workspace
rooted here.

Layout map (`web/src/`):

| File | Role |
|------|------|
| `conversation.ts` | shared store: folds the session's events, drives `Submit` / `RespondToAsk` |
| `client-name.ts` | this browser's label, and the message ids it recognises its own events by |
| `asks.ts` | builds an ask's answer from its `requestedSchema`: the checkboxes, then the result |
| `ChatPanel.ts` | the session's chat, a `<chakra-chat-view>` from `../ts/src/view` |
| `chat-items.ts` | what the chat shows for a session, shared with `<chakra-chat>` |
| `dock.ts` | framework-neutral panel registry + saved-layout persistence + reconcile |
| `DockviewWorkspace.ts` | dockview-core glue: adopt island hosts into panels |
| `MobileOverlays.tsx` | phone layout: the chat as the hero, a bottom bar (Chat, Agents, Activity, Tools) and a More drawer (Memory, Usage) whose panels open over the tab with a back bar. Every panel remains mounted, only hidden |
| `mobilenav.ts` | the phone layout's navigation state and unread dots, with no DOM, so it's unit-tested |
| `StatusLine.tsx`, `status.ts` | the topbar status island (model and session), and the model picker that runs `/provider` when the session has connections to choose from |
| `page.ts` | tsappkit `IslandPage`: the island registry and the shared stores and `Watch` |
| `main.ts` | boot: starts the page once the DOM is ready |
| `settings.ts` | what the browser keeps in localStorage: access token, and for a `--byok` server its providers, keys and sessions |
| `sessions.ts` | the session list and lifecycle: refresh, start, rename, delete, links, and why there's nothing to show |
| `sessionView.ts` | the list's order, search and filters, and their form in the URL, with no DOM |
| `SessionTable.tsx` | the table of sessions and its controls |
| `SessionsPage.tsx` | the list page around the table, the token form and the banner |
| `ShareDialog.tsx` | the Share button, and its dialog with links and QR codes |
| `SessionNav.tsx` | the session page's back link and banner |
| `HomePage.tsx`, `products.ts` | the home page |

`shell.go` writes a page spec into `#page-spec`. The spec names the islands for
the page and layout, and their `[data-slot]`s. A session page has `back`,
`status`, `banner`, and `dock` or `mobile`. The home and list pages have one
island each. The registry in `page.ts` builds each island. The dock is a lazy
entry, so dockview-core loads only on the desktop layout. The dock's own panels
are still hand-mounted `SolidIsland`s. Dockview builds them in detached hosts,
not in slots, so the spec can't name them. Dockview 8 ships no CSS file, so
`build.mjs` extracts the stylesheet from its UMD build into
`static/dockview.css`.

`build.mjs` also writes Mermaid and highlight.js to `static/blocks/`, once for
both bundles. A page loads them with the first message that needs them. It writes
agentchat's copy of Mermaid to `../chat/browser/mermaid.js` too. To add a
type of diagram, add its package and one line in `ts/src/view/mermaid-lib.ts`.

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

The server compresses each static file once and sends it with brotli or gzip. A
browser keeps the files with a hash in their name, such as `chunk-I5SY67OQ.js`,
and asks each time whether `app.js` changed (`static.FileServer` in goapplib).

The built bundle is committed under `static/`, so `go build` and
`just test-agent` need no Node step. Rebuild it after a frontend change.
Suppose a rebase or merge conflicts in `static/`. Don't pick a side. Take either
copy, run `pnpm install --frozen-lockfile` and `pnpm run build` on the merged
sources, and stage the result. A fresh worktree has no `node_modules`, so the
install comes first. The chunk names are content hashes, so a rebuild also
renames chunks.

## Regenerating proto code

```
cd ../../server/protos && buf generate   # Go + Connect (server/gen/go)
cd ts && pnpm run gen                    # TypeScript client (ts/src/gen, in @panyam/chakra-web)
```
