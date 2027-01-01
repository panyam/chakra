import { describe, expect, it } from "vitest";
import { createRoot } from "solid-js";
import { createTimelineStore, summarize, MAX_ENTRIES } from "./timeline.js";
import type { Frame } from "@panyam/chakra-web";
import { frame, runner } from "./testframes.js";

function run(events: Frame[], filter?: string) {
  return createRoot((dispose) => {
    const store = createTimelineStore();
    for (const ev of events) store.ingest(ev);
    if (filter !== undefined) store.setFilter(filter);
    const out = { entries: store.entries(), kinds: store.kinds() };
    dispose();
    return out;
  });
}

describe("timeline summarize", () => {
  it("unwraps a runner event to its inner agent.Event kind", () => {
    expect(summarize(runner({ case: "toolBegin", value: { call: { id: "1", name: "search" } } }))).toEqual({
      kind: "tool-begin",
      summary: "→ search",
    });
    expect(summarize(frame({ case: "turnDone", value: { result: { steps: 3 } } }))).toEqual({ kind: "turn-done", summary: "turn done (3 steps)" });
    expect(summarize(frame({ case: "handoff", value: { from: "triage", to: "billing" } }))).toEqual({ kind: "handoff", summary: "triage → billing" });
  });
  it("names the connection a routed step ran on and what it spent", () => {
    expect(
      summarize(runner({ case: "stepDone", value: { model: "mini", usage: { inputTokens: 1200, outputTokens: 40 } } }, 2)),
    ).toEqual({ kind: "step", summary: "step 2 on mini (1200 in / 40 out)" });
  });
  it("says why a reply was withdrawn", () => {
    expect(summarize(runner({ case: "textWithdrawn", value: { reason: "it got stuck" } })).summary).toBe("withdrawn: it got stuck");
    expect(summarize(runner({ case: "textWithdrawn", value: { reason: "it got stuck", kept: "Hi. " } })).summary).toBe("cut short: it got stuck");
  });

  it("summarizes an unrouted step by its usage alone", () => {
    expect(
      summarize(runner({ case: "stepDone", value: { usage: { inputTokens: 900, outputTokens: 30 } } }, 1)),
    ).toEqual({ kind: "step", summary: "step 1 (900 in / 30 out)" });
  });
});

describe("TimelineStore reduce", () => {
  it("records every event in order and collects the distinct kinds seen", () => {
    const out = run([
      frame({ case: "sessionChanged", value: {} }, { runId: "r1" }),
      runner({ case: "textDelta", value: { text: "hi" } }),
      runner({ case: "toolBegin", value: { call: { id: "1", name: "search" } } }),
      frame({ case: "turnDone", value: { result: { steps: 1 } } }),
    ]);
    expect(out.entries.map((e) => e.kind)).toEqual(["session-changed", "text-delta", "tool-begin", "turn-done"]);
    // kinds is sorted and deduped for the filter dropdown.
    expect(out.kinds).toEqual(["session-changed", "text-delta", "tool-begin", "turn-done"]);
  });

  it("applies a kind filter to the projected entries", () => {
    const out = run(
      [
        runner({ case: "toolBegin", value: { call: { id: "1", name: "a" } } }),
        runner({ case: "textDelta", value: { text: "x" } }),
        runner({ case: "toolBegin", value: { call: { id: "2", name: "b" } } }),
      ],
      "tool-begin",
    );
    expect(out.entries.map((e) => e.summary)).toEqual(["→ a", "→ b"]);
  });

  it("bounds the ledger to the most recent MAX_ENTRIES", () => {
    const many: Frame[] = Array.from({ length: MAX_ENTRIES + 50 }, (_, i) => frame({ case: "message", value: { text: `m${i}` } }));
    const out = run(many);
    expect(out.entries).toHaveLength(MAX_ENTRIES);
    // The oldest 50 were dropped; the newest is last.
    expect(out.entries[out.entries.length - 1].summary).toBe(`m${MAX_ENTRIES + 49}`);
  });
});
