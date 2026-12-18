// The acceptance check for @panyam/chakra-web (#547), run from a scratch
// project that installed the packed tarball, so it imports the package the
// way an app outside this repo does. run.mjs sets it up.
//
// It watches an e2eserver session through a TCP proxy, runs a turn, cuts the
// proxy's connections and refuses new ones, runs a second turn while the
// stream is down, then lets the stream back in. A fresh watch from offset 0
// then has to show the same events in the same order: none missed in the gap,
// none repeated by the resume.
import net from "node:net";
import { HostEventKind, WatchStream, hostClient, scoped } from "@panyam/chakra-web";

const server = new URL(process.env.SERVER_URL);

const sockets = new Set();
let refusing = false;
const proxy = net.createServer((down) => {
  if (refusing) {
    down.destroy();
    return;
  }
  const up = net.connect(Number(server.port), server.hostname);
  sockets.add(down);
  sockets.add(up);
  const close = () => {
    down.destroy();
    up.destroy();
    sockets.delete(down);
    sockets.delete(up);
  };
  for (const s of [down, up]) {
    s.on("error", close);
    s.on("close", close);
  }
  down.pipe(up);
  up.pipe(down);
});
await new Promise((resolve) => proxy.listen(0, "127.0.0.1", resolve));
const proxyURL = `http://127.0.0.1:${proxy.address().port}/`;

async function until(ok, what, ms = 20_000) {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) throw new Error(`timed out waiting for ${what}`);
    await new Promise((r) => setTimeout(r, 20));
  }
}

const kinds = (evs) => evs.map((e) => e.Kind);
const count = (evs, kind) => evs.filter((e) => e.Kind === kind).length;

const direct = hostClient("", server.href);
const { sessionId } = await direct.createSession({ profile: "element" });
const session = scoped(direct, sessionId);

const seen = [];
const states = [];
const watch = new WatchStream(scoped(hostClient("", proxyURL), sessionId), (ev) => seen.push(ev), {
  onState: (s) => states.push(s.kind),
});
watch.start();
await until(() => states.includes("open"), "the stream to open");

// Turn one asks to run a tool, and the ask is answered from the stream.
const first = session.submit({ input: "what is the answer?" });
await until(() => count(seen, HostEventKind.ElicitRequest) === 1, "the approval ask");
const ask = seen.find((e) => e.Kind === HostEventKind.ElicitRequest);
const accept = new TextEncoder().encode(JSON.stringify({ action: "accept", content: { confirm: true } }));
await session.respondToAsk({ askId: BigInt(ask.AskID), result: accept, by: "acceptance" });
await first;
await until(() => count(seen, HostEventKind.TurnDone) === 1, "turn one on the stream");
const beforeDrop = seen.length;

// The connection drops, and turn two runs while nothing can reconnect.
refusing = true;
for (const s of sockets) s.destroy();
await until(() => states.at(-1) === "reconnecting", "the stream to notice the drop");
await session.submit({ input: "and now?" });
if (seen.length !== beforeDrop) throw new Error("events arrived while the proxy refused every connection");
refusing = false;
await until(() => count(seen, HostEventKind.TurnDone) >= 2, "turn two after the resume");

// The replay reads the raw stream rather than a WatchStream, so a bug in
// WatchStream's count can't hide by showing up on both sides.
await new Promise((r) => setTimeout(r, 300));
watch.stop();
proxy.close();
const replay = [];
const abort = new AbortController();
const timer = setTimeout(() => abort.abort(), 2_000);
try {
  for await (const frame of session.watch({ resumeAfter: 0n }, { signal: abort.signal })) {
    if (frame.kind) replay.push(frame.kind);
  }
} catch {
  // The abort ends the read once the backlog is in.
}
clearTimeout(timer);

const live = JSON.stringify(kinds(seen));
const all = JSON.stringify(replay);
if (live !== all) throw new Error(`the resumed stream differs from the replay:\n  live:   ${live}\n  replay: ${all}`);
const opens = states.filter((s) => s === "open").length;
if (opens < 2) throw new Error(`the stream opened ${opens} times, want at least 2: ${states.join(" ")}`);
if (states.at(-1) !== "closed") throw new Error(`the last state is ${states.at(-1)}, want closed`);
console.log(`ok: ${seen.length} events, ${beforeDrop} before the drop, the rest after a resume; states: ${states.join(" ")}`);
