# server: one agent, many clients

Say a task is running in the terminal, and you want to watch it and approve its commands from a
phone. Both have to reach the same live agent. `server` puts `host.App` behind an RPC service,
`HostService`, so any number of clients can watch and drive one session.

```mermaid
flowchart LR
  W["browser"] -->|Connect RPC| H["HostService"]
  T["terminal, script"] -->|Connect RPC| H
  H --> S["SessionManager"]
  S --> A["host.App per session"]
```

`server` adds no agent behaviour. It maps each RPC to an `App` method, and `host` knows nothing
about it (CONSTRAINTS A4). It serves no pages either. `surfaces/web` adds those.

| To | Use |
|---|---|
| serve the API alone | `server.Handler(app)`, or `server.HandlerWithSessions(mgr)` for many sessions |
| serve it beside your own pages | `HostService.Handler`. It returns a path and a handler for your mux |
| require a token, and refuse other sites' pages | `server.Guard` |

The proto package is `chakra.web.v1`, from when the browser was the only client. A new name
would change every RPC's path and break deployed clients.

## The API

The proto is `chakra.web.v1.HostService` in `protos/`, with generated Go +
Connect under `gen/go/`. After an edit, run `buf generate` in `protos/`, then
`pnpm run gen` in `surfaces/web/ts`. Don't write `buf lint && buf generate`: an
old lint warning exits non-zero, so nothing is generated.

| RPC | App method | Shape |
|-----|-----------|-------|
| `Watch` (server stream) | `App.Subscribe`, `App.SubscribeFrom` | the session replayed from the start or after `resume_cursor`, then live |
| `Submit` | `App.Submit` | run one turn, or steer the running one; a `client_message_id` runs once; `by` is the client's label |
| `Cancel` | `App.CancelTurn` | stop the running turn; Watch shows `turn-cancelled` |
| `ListEvents` | `App.ListEvents` | one page of the events `Watch` sends, by kind |
| `GetToolResult` | `App.ToolResult` | the full output of a tool call whose event has only a preview |
| `InterruptToolCalls` | `App.InterruptCalls` | stop the running tool calls named by `call_ids`, or all of them; the turn goes on |
| `ListCommands` | `App.Commands` | the session's slash commands, for a palette |
| `CompleteCommand` | `Command.Complete` | the arguments a command suggests for a prefix |
| `Dispatch` | `App.DispatchWith` | run a slash command → `CmdResult`; a change also goes to every `Watch` as `session-updated` |
| `RespondToAsk` | `App.RespondToAsk` | answer a pending elicitation (first responder wins) |
| `ListRuns` | `App.SessionsPage` | one page of the runs in a session's store, as `RunInfo` messages |
| `GetStatus` | `App.ModelLabel` / `App.RunID` / `App.Settings` | status-line read: model, run and approval mode |
| `CreateSession` | `SessionManager.Create` | mint a fresh conversation (App) → its `session_id` |
| `ListSessions` | `SessionManager.Sessions` | the roster of conversations, newest `updated_at` first, with each one's title, times, owner and status |
| `UpdateSession` | `SessionManager.SetTitle` | change the session fields named in `update_mask`, `title` for now |
| `GetSessionLinks` | (the `WithLinks` addresses) | the links that open a session on another device, and whether the page asks for a token |
| `ListProducts` | (the `WithProduct` list) | the kinds of session `CreateSession` can build, `chat` first, for a "new session" picker. A product with `Sources` lists what its sessions can work on, and `CreateSession.source_ids` picks from them. It also lists the presets (`WithPresets`), and `CreateSession.preset` picks how the session's agent behaves. A product says which pages show a session, and a preset says how its agent acts |
| `CloseSession` | `SessionManager.Close` | close one conversation's App; with a store, the run is kept, and the next call resumes it |
| `DeleteSession` | `SessionManager.Delete` | close one conversation and delete its run, so nothing finds it again (#544) |
| `ResizeProcess` | `App.ResizeProcess` | fit a tty process's terminal to the Tools panel's terminal view (#218) |
| `WriteProcess` | `App.WriteProcess` | send what the user types in a terminal view to the process; not gated, not shown to the model |

### The Go client

A Go program attaches with `server/hostclient`:

```go
// attach sends one message to a session on a running server, and prints the
// answer as it streams.
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/server/hostclient"
)

func main() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := hostclient.New("http://localhost:8090", hostclient.Options{Token: os.Getenv("TOKEN")})
	s := c.Session(os.Args[1])
	go s.Events(ctx, hostclient.EventOptions{Event: func(ev host.HostEvent) {
		fmt.Print(ev.RunnerEvent.Text)
	}})
	if _, err := s.Submit(ctx, "fix the failing test", hostclient.SubmitOptions{}); err != nil {
		log.Fatal(err)
	}
}
```

`Events` gives `host.HostEvent` values, the same type an in-process observer gets. When the
connection drops, it connects again and continues after the last event. If the server can't continue
from there, it calls `Reset` and sends every event again. It returns early only when the server
refuses the request, for example over a wrong token.

`Submit` sends its message again after a drop, under the same id, and the server runs it once.
`Dispatch` returns the error instead, since a slash command could run twice.

`hostclient.InProcess(handler, opts)` serves a handler in memory and opens no port. A program with its
own server can then use the same client code as one that attaches to a remote server.

### Reading a session without following it

Say a script wants to know which commands the agent ran and which failed. It asks `ListEvents` for
the kinds `tool-begin`, `tool-end` and `tool-error`, and gets a page of the frames that `Watch`
sends. It passes `next_cursor` back as `after` while `more` is true. A `Watch` with that cursor as
`resume_cursor` then follows the session, and no event is missed or repeated.

A page ends at `limit` frames or about 1 MB. It can be empty with `more` true, when a long stretch of
the session has no match.

With offloading on, a big tool result is a preview in the events, and its first line has a ref such
as `res:ab12cd34ef56`. `GetToolResult` returns the whole result for that ref. The answer is
`NOT_FOUND` when this session has no such result.

### Images and files

Say a tool returns a 500 KB screenshot. Its event has `stored`, with the file's hash and size, and no
bytes. The bytes are at an address of their own:

```
GET /chakra.web.v1.HostService/blobs/{hash}?session_id={id}&type=image/png
```

| Rule | Detail |
|---|---|
| who can read it | whoever can call the RPCs for that session. The origin check, the access token and `WithIdentity` cover this path too |
| another session's hash | 404 |
| images, audio, video | shown by a browser. It downloads every other type, SVG included, so a tool can't put a page on your server |
| caching | a browser keeps a file for good, since the hash decides the bytes |
| ranges | supported, for audio and video |

In Go, `Session.Blob` opens a file and `Session.BlobURL` is its address. A session on a run store
without blobs has the bytes in its events, in `data`.

In Go, `Session.ListEvents` and `Session.ToolResult` make these calls, and `Session.ToolCalls` returns
one row per tool call with its status: running, done, failed, denied or cancelled.

### Stopping work: tools first, then the turn

Say the model runs three tools at once and one hangs. `InterruptToolCalls` with that call's id stops
it, and the other two go on. The id is on the call's `tool-begin` event. With no ids it stops all
three. The model sees "cancelled by user" for each stopped call, and the turn continues.

The response lists the calls it told to stop. An empty list means nothing was left to stop, for
example while the model is still replying. `Cancel` then stops the whole turn. A stop key can
escalate this way:

1. Call `InterruptToolCalls`.
2. If `call_ids` is empty, call `Cancel`.

Send `turn_id` with both. Then a late press can't stop the next turn's work. To stop a
sub-agent's tool, stop the call that started the sub-agent.

### Multi-session (epic 1193)

One agentweb server hosts many concurrent conversations, each with its own
live `host.App`. Every request carries a `session_id` routing field on its
envelope, and that field selects which App handles the request. A
`SessionManager` in `sessions.go` owns the Apps, keyed by id. It builds new ones
on demand from a factory, which makes a fresh App from the server's config.
`HostService` routes each RPC through it, and an unknown `session_id` gets
`CodeNotFound`. A stored session that can't be rebuilt, such as one on a folder
the server no longer lists, gets `CodeFailedPrecondition` with the reason. An **empty** `session_id` resolves to a default session created
at startup. Some clients predate multi-session and send no `session_id`, and the
current frontend is one of them. Those clients keep working unchanged.

`session_id` is a routing field on the request, and never part of an event
payload (A2). `server.HandlerWithSessions(mgr)`
serves the multi-session mux. `server.Handler(app)` is still the single-App
shortcut. It wraps `app` as the default session with no factory, so
`CreateSession` is unavailable.

`ListSessions` lists the server's sessions, for a picker on any surface.
`ListRuns` lists the runs saved in one session's store.

`page_size` and `page_token` read the list in pages, and no `page_size` returns
every session. Each session has a `status`: idle, running a turn, or waiting
for someone to answer, such as an approval. A session from the store that
isn't loaded is idle, and listing doesn't load it. In Go, `App.Activity` and
`SessionInfo.Activity` say the same.

Each `Session` has a `title`, `created_at`, `updated_at` and `owner`.
The title starts as the first line of the first user message, cut to 60
characters. `SessionManager.Submit` sets it, and `HostService.Submit` calls
that. A server that drives the Apps itself calls `SessionManager.Submit` too,
instead of `App.Submit`, so its sessions get the same title (#653). A host replaces it with `SessionManager.SetTitle`, for example
with a title a model wrote after the first turn. A client renames a session
with `UpdateSession` and `title` in its `update_mask`. The title is one line of
at most 200 characters. With a session store, the
title and owner are labels on the session's run (`agent.CreateRunRequest.Labels`),
and the times come from the run, so all four survive a restart.

Say each session runs its own scenario, with its own prompt, tools and
servers. `NewSessionManagerFor` takes a factory that gets a `SessionSpec`
with the session's id and labels (#676). `CreateWith` writes the labels on
the run when it creates it. After a restart, `Get` passes the factory the
labels stored on the run, so the session gets the same App back. The names
`owner`, `title`, `session`, `sources`, `folders` and `client-messages` are reserved.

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

### Messages between sessions

`SessionManager.Messaging(id)` is an extension with three tools for session `id` (#736).

| Tool | Does |
|---|---|
| `list_sessions` | lists the sessions it may message, with title, product, sources and status |
| `message_session` | sends one a message; the approval gate treats it like any tool that isn't read-only |
| `tell_me_when_done` | brings one message when that session finishes its turn or needs its user |

```go
package main

import (
	"context"
	"io"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/server"
)

func manager(cfg *host.Config, store agent.RunStore) *server.SessionManager {
	var mgr *server.SessionManager
	mgr = server.NewSessionManagerFor(func(_ context.Context, s server.SessionSpec) (*host.App, error) {
		return host.NewApp(cfg, io.Discard, strings.NewReader(""),
			host.WithRunStore(store), host.WithExtension(mgr.Messaging(s.ID)))
	}, store)
	return mgr
}

func main() { _ = manager(&host.Config{}, nil) }
```

| Server | A session may message |
|---|---|
| no sign-in | every other session |
| `WithIdentity` | its owner's other sessions |
| `WithPrivateSessions` with no sign-in | none |

One session may send another 20 messages an hour, of 8 KB each. After 8 turns in a row that messages
started, later messages wait for the user. The hourly count and `tell_me_when_done` are in memory, so
a restart clears both.

A script uses `MessageSession` over `HostService`, with the same access as `Submit`:

```
curl -H 'Content-Type: application/json' localhost:8090/chakra.web.v1.HostService/MessageSession \
  -d '{"sessionId": "...", "fromName": "nightly build", "text": "the build is green"}'
```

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
`ListSessions` returns only the caller's sessions. A request with no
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

### Several clients on one session

A client gives itself a label, such as `terminal` or `phone`, in the `by` of
`Submit`, `Dispatch` and `RespondToAsk`. `hostclient.Options.By` sets it for all
three. Every `Watch` then says who sent a message (`user-input`), who answered an
approval and how (`elicit-resolved`), and who changed the session with a slash
command (`session-updated`). The store keeps the first two, so a client that
attaches after a restart shows them too. An answer from the store has `ask_id`
-1. The store never gets what a user typed into a form.

A label is for people, and any client can send any label. Use `WithIdentity` to
know who is calling. Two browsers can share a label, so a client knows its own
events by the `client_message_id` it sent. A third client can't tell the two
apart.

`session-updated` has the settings after the change: model, connection and
approval mode. After `/resume` or `/fork`, its frame has the new `run_id`. The
other clients' status lines follow, and their transcripts still show the run
they were on until they attach again.

### Frames (A2)

`Watch` and `ListEvents` send a `Frame` per event. `kind` names the event, such as `turn-done`, and
the `event` oneof has a message for each kind. An agent's own events are in `runner_event`, which has
a oneof of its own. `Dispatch` returns a `CommandResult` built the same way. The messages are in
`events.proto` and `tools.proto`.

A field that ends in `_json` holds a JSON document that chakra only passes on, such as the arguments a
model wrote. Those can be broken JSON, so parse them with care. Where MCP allows any JSON, as in a
tool's `structured_content`, the field is a `Value` or a `Struct`.

`internal/wire` converts the Go types to messages and back. A new field on `HostEvent`, `agent.Event`
or `CmdResult` needs three edits: the proto, `internal/wire`, and the field list in its test. The test
fills every Go field and fails until all three are there.

A client that meets a kind newer than itself gets the `kind` and an unset `event`.

The first `Watch` frame is a ready sentinel with an empty `kind`. The Connect
protocol flushes response headers on the first `Send`, so the sentinel opens the
stream promptly even on an idle session. Clients skip an empty-kind frame.

Text that isn't valid UTF-8, such as a process's raw output, is repaired before it is sent. Protobuf
refuses to encode it, and the stream would end.
