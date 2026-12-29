import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { Code, ConnectError, type Client } from "@connectrpc/connect";
import type { HostService } from "../src/gen/chakra/web/v1/host_pb.js";
import type { Frame } from "../src/gen/chakra/web/v1/events_pb.js";
import { WatchStream, type WatchState } from "../src/watch.js";

// A fake stream the test feeds frame by frame, then ends or fails.
class FakeStream {
  private frames: { kind: string; cursor: string }[] = [];
  private wake: (() => void) | null = null;
  private done: "end" | "fail" | null = null;

  constructor(signal: AbortSignal) {
    signal.addEventListener("abort", () => this.finish("fail"));
  }

  push(kind: string, cursor = ""): void {
    this.frames.push({ kind, cursor });
    this.wake?.();
  }

  finish(how: "end" | "fail", err?: Error): void {
    this.done = how;
    this.err = err;
    this.wake?.();
  }

  private err: Error | undefined;

  async *iter() {
    for (;;) {
      if (this.frames.length) {
        yield this.frames.shift()!;
        continue;
      }
      if (this.done === "end") return;
      if (this.done === "fail") throw this.err ?? new Error("dropped");
      await new Promise<void>((r) => (this.wake = r));
      this.wake = null;
    }
  }
}

function fakeClient() {
  const streams: FakeStream[] = [];
  const resumes: bigint[] = [];
  const cursors: string[] = [];
  const client = {
    watch(req: { resumeAfter: bigint; resumeCursor: string }, opts: { signal: AbortSignal }) {
      resumes.push(req.resumeAfter);
      cursors.push(req.resumeCursor);
      const s = new FakeStream(opts.signal);
      streams.push(s);
      return s.iter();
    },
  } as unknown as Client<typeof HostService>;
  return { client, streams, resumes, cursors };
}

describe("WatchStream states", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("reports connecting, open, reconnecting with its attempt and delay, and closed", async () => {
    const { client, streams } = fakeClient();
    const states: WatchState[] = [];
    const w = new WatchStream(client, () => {}, { onState: (s) => states.push(s) });
    w.start();
    await vi.advanceTimersByTimeAsync(0);
    expect(states).toEqual([{ kind: "connecting" }]);

    streams[0].push("");
    await vi.advanceTimersByTimeAsync(0);
    expect(states.at(-1)).toEqual({ kind: "open" });

    streams[0].finish("fail");
    await vi.advanceTimersByTimeAsync(0);
    expect(states.at(-1)).toEqual({ kind: "reconnecting", attempt: 1, delayMs: 500 });

    // The second attempt fails before any frame, so the next wait doubles.
    await vi.advanceTimersByTimeAsync(500);
    expect(states.at(-1)).toEqual({ kind: "connecting" });
    streams[1].finish("end");
    await vi.advanceTimersByTimeAsync(0);
    expect(states.at(-1)).toEqual({ kind: "reconnecting", attempt: 2, delayMs: 1000 });

    // A stream that opens again starts the count over.
    await vi.advanceTimersByTimeAsync(1000);
    streams[2].push("");
    await vi.advanceTimersByTimeAsync(0);
    streams[2].finish("end");
    await vi.advanceTimersByTimeAsync(0);
    expect(states.at(-1)).toEqual({ kind: "reconnecting", attempt: 1, delayMs: 500 });

    w.stop();
    w.stop();
    await vi.advanceTimersByTimeAsync(10_000);
    expect(states.at(-1)).toEqual({ kind: "closed" });
    expect(states.filter((s) => s.kind === "closed")).toHaveLength(1);
    expect(streams).toHaveLength(3);
  });

  it("resumes after the events it applied, and keeps the onOpen-only constructor", async () => {
    const { client, streams, resumes } = fakeClient();
    const got: Frame[] = [];
    let opens = 0;
    const w = new WatchStream(client, (ev) => got.push(ev), () => opens++);
    w.start();
    await vi.advanceTimersByTimeAsync(0);
    streams[0].push("");
    streams[0].push("user-input");
    streams[0].push("turn-done");
    await vi.advanceTimersByTimeAsync(0);
    streams[0].finish("fail");
    await vi.advanceTimersByTimeAsync(500);
    streams[1].push("");
    await vi.advanceTimersByTimeAsync(0);

    expect(resumes).toEqual([0n, 2n]);
    expect(w.eventsApplied).toBe(2);
    expect(got.map((e) => e.kind)).toEqual(["user-input", "turn-done"]);
    expect(opens).toBe(2);
    w.stop();
  });

  it("passes on an event newer than the client, and resumes after it", async () => {
    const { client, streams } = fakeClient();
    const got: string[] = [];
    const w = new WatchStream(client, (ev) => got.push(ev.kind));
    w.start();
    await vi.advanceTimersByTimeAsync(0);
    streams[0].push("");
    streams[0].push("from-the-future", "7:run-1");
    await vi.advanceTimersByTimeAsync(0);
    expect(got).toEqual(["from-the-future"]);
    expect(w.eventsApplied).toBe(1);
    expect(w.lastCursor).toBe("7:run-1");
    w.stop();
  });

  it("resumes from the last event's cursor, and starts over when the server can't resume from it", async () => {
    const { client, streams, cursors, resumes } = fakeClient();
    const got: string[] = [];
    let resets = 0;
    const w = new WatchStream(client, (ev) => got.push(ev.kind), { onReset: () => resets++ });
    w.start();
    await vi.advanceTimersByTimeAsync(0);
    streams[0].push("");
    streams[0].push("user-input", "1:run-1");
    streams[0].push("turn-done", "6:run-1");
    await vi.advanceTimersByTimeAsync(0);
    streams[0].finish("end");
    await vi.advanceTimersByTimeAsync(500);
    expect(cursors).toEqual(["", "6:run-1"]);
    expect(w.lastCursor).toBe("6:run-1");

    streams[1].finish("fail", new ConnectError("cursor expired", Code.OutOfRange));
    await vi.advanceTimersByTimeAsync(1000);
    expect(resets).toBe(1);
    expect(cursors.at(-1)).toBe("");
    expect(resumes.at(-1)).toBe(0n);
    expect(got).toEqual(["user-input", "turn-done"]);
    w.stop();
  });
});
