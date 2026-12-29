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

The package version follows the `surfaces/web` Go module's tag, so a client and the server it
talks to agree on `host.proto` when their versions match.

## Developing

The package and agentweb (`../web`) share one pnpm workspace, rooted at `surfaces/web`.
`pnpm run gen` regenerates `src/gen` from `../protos`. `pnpm test`, `pnpm run build` and
`pnpm run check:pack` run in CI through `make test-web`. `make test-web-client` packs the
tarball, installs it with npm into a scratch project outside the repo, and checks that a
dropped Watch resumes with no event missed or repeated. It runs in the `test-web-e2e` CI group.
