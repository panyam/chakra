import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Client } from "@connectrpc/connect";
import type { HostService } from "../src/gen/chakra/web/v1/host_pb.js";
import type { HostEvent } from "../src/hostevent.js";
import { WatchStream, type WatchState } from "../src/watch.js";

// A fake stream the test feeds frame by frame, then ends or fails.
class FakeStream {
  private frames: { kind: string; payload: Uint8Array }[] = [];
  private wake: (() => void) | null = null;
  private done: "end" | "fail" | null = null;

  constructor(signal: AbortSignal) {
    signal.addEventListener("abort", () => this.finish("fail"));
  }

  push(kind: string): void {
    this.frames.push({ kind, payload: new Uint8Array() });
    this.wake?.();
  }

  finish(how: "end" | "fail"): void {
    this.done = how;
    this.wake?.();
  }

  async *iter() {
    for (;;) {
      if (this.frames.length) {
        yield this.frames.shift()!;
        continue;
      }
      if (this.done === "end") return;
      if (this.done === "fail") throw new Error("dropped");
      await new Promise<void>((r) => (this.wake = r));
      this.wake = null;
    }
  }
}

function fakeClient() {
  const streams: FakeStream[] = [];
  const resumes: bigint[] = [];
  const client = {
    watch(req: { resumeAfter: bigint }, opts: { signal: AbortSignal }) {
      resumes.push(req.resumeAfter);
      const s = new FakeStream(opts.signal);
      streams.push(s);
      return s.iter();
    },
  } as unknown as Client<typeof HostService>;
  return { client, streams, resumes };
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
    const got: HostEvent[] = [];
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
    expect(got.map((e) => e.Kind)).toEqual(["user-input", "turn-done"]);
    expect(opens).toBe(2);
    w.stop();
  });
});
