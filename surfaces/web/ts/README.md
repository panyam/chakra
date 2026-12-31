# @panyam/chakra-web

TypeScript client for chakra's `HostService`, the Connect API that `surfaces/web` serves
(agentweb, or any Go server that mounts `NewHostServiceWithSessions`). It holds the generated
`chakra.web.v1` client, a `WatchStream` that resumes after a drop, and the generated
messages, such as the `Frame` that Watch sends.

```bash
pnpm add @panyam/chakra-web
```

```ts
import { hostClient, scoped, WatchStream } from "@panyam/chakra-web";

const client = hostClient(token, "https://agent.example.com/");
const { sessionId } = await client.createSession({});
const session = scoped(client, sessionId);

const watch = new WatchStream(session, (ev) => {
  if (ev.event.case === "turnDone") console.log(ev.event.value.result?.text);
}, {
  onState: (s) => console.log("watch:", s.kind),
});
watch.start();
await session.submit({ input: "hello" });
```

- `hostClient(token, baseUrl)` sends `token` in `X-Agentweb-Token` and as a bearer token, so it
  works with agentweb's `--access-token` and with a server's `WithIdentity` function.
- `scoped(client, sessionId)` fills in `session_id` on every call that acts on one session.
- `WatchStream` replays the session's events, then streams live ones. When the stream drops, it
  reconnects with capped backoff and sends the `cursor` of the last event it applied as
  `resume_cursor`, so a reconnect neither repeats nor skips an event, also after the host
  restarts. If the server can't resume from the cursor, the stream calls `onReset` and replays
  from the start.
- `ev.event` is a union, so `ev.event.case` tells TypeScript which fields `ev.event.value` has. An event
  newer than the package has only `ev.kind`.
- `onState` reports `connecting`, `open`, `reconnecting` (with the attempt number and the wait),
  and `closed`.

## The chat view: `@panyam/chakra-web/view`

Say your page has its own agent backend and needs a chat box. `<chakra-chat-view>` draws the
conversation, a question that waits for an answer, and the input box. It knows no server and no
framework. You set `state`, and listen for what the user does:

```ts
import "@panyam/chakra-web/view";

const view = document.createElement("chakra-chat-view");
document.querySelector("#chat")!.append(view); // it fills this element's height
const items = [{ role: "assistant", text: "**Hi.** Ask me about this page." }];
view.state = { items };
view.addEventListener("chat-send", (e) => {
  const { text } = (e as CustomEvent<{ text: string }>).detail;
  items.push({ role: "user", text });
  view.state = { items: [...items], pending: "thinking…" };
});
```

- Put a message that is still arriving in `state.streaming`. It shows as plain text. Move it to
  `items` when it is complete, and the view formats its markdown.
- The other events are `chat-ask`, `chat-field`, `chat-stop`, `chat-dismiss` and `chat-link`.
  `ChatState` and `ChatViewEvents` describe each field.
- An item with a `node` shows an element of your own, such as a card for a tool's result.
- The slots `header` and `above-input` take your own controls.
- Set `pathLinks = true` when your page can open files. A link such as `[main.go](cmd/main.go)`
  then sends `chat-link` with `path: true`.
- Set `--chakra-bg`, `--chakra-fg`, `--chakra-muted`, `--chakra-user`, `--chakra-panel`,
  `--chakra-border`, `--chakra-accent` and `--chakra-error` to use your own colors.

A model can repeat text from a file or a web page that someone else wrote. So HTML tags show as
text, only `http`, `https` and `mailto` links open, and an image shows as a link and never loads.

### Blocks in a message

A code block with a language after its fence is drawn by that language:

- `mermaid` becomes a diagram: flowchart, sequence, class, state, ER, gantt or pie. Click it for a
  full-screen view with zoom and drag. Another type of diagram shows its source.
- `diff` and `patch` color the added and removed lines.
- About 17 programming languages are colored.

Mermaid and highlight.js load with the first block that needs them. A page without such a block
downloads neither. If your bundler can split code at `import()`, it writes them as separate files.

To draw a language your own way, register it before the messages show:

```ts
import { registerBlock } from "@panyam/chakra-web/view";

registerBlock("csv", { draw: ({ text }) => csvTable(text) });
```

If `draw` throws, the source shows, with the reason under it. The text comes from a model, so build
elements from it and don't put it in `innerHTML`.

A message over about 40 lines shows its start and an Expand button. The page has no elements for the
rest until someone opens it. Set `maxLines` to change the limit, or to `Infinity` to turn it off.

A question (`state.ask`) can mark a diff in its message with a ```` ```diff ```` fence, as
`host.FenceDiff` does in Go.

The package version follows the `surfaces/web` Go module's tag, so a client and the server it
talks to agree on `host.proto` when their versions match.

## Developing

The package and agentweb (`../web`) share one pnpm workspace, rooted at `surfaces/web`.
`pnpm run gen` regenerates `src/gen` from `../protos`. `pnpm test`, `pnpm run build` and
`pnpm run check:pack` run in CI through `make test-web`. `make test-web-client` packs the
tarball, installs it with npm into a scratch project outside the repo, and checks that a
dropped Watch resumes with no event missed or repeated. It runs in the `test-web-e2e` CI group.
