import { describe, expect, it } from "vitest";
import { createRoot } from "solid-js";
import { createSubAgentStore } from "./subagents.js";
import type { Frame } from "@panyam/chakra-web";
import { runner, subAgent as sa } from "./testframes.js";

function run(events: Frame[]) {
  return createRoot((dispose) => {
    const store = createSubAgentStore();
    for (const ev of events) store.ingest(ev);
    const tree = store.tree();
    dispose();
    return tree;
  });
}

describe("SubAgentStore tree assembly", () => {
  it("nests a child under the parent its slash-scope names, in pre-order", () => {
    const tree = run([
      sa("researcher", 1, { case: "turnBegin", value: {} }),
      sa("writer", 1, { case: "turnBegin", value: {} }),
      sa("researcher/summarizer", 2, { case: "turnBegin", value: {} }),
    ]);
    // researcher, then its child summarizer, then the sibling writer.
    expect(tree.map((n) => n.scope)).toEqual(["researcher", "researcher/summarizer", "writer"]);
    expect(tree.map((n) => n.depth)).toEqual([1, 2, 1]);
    expect(tree.map((n) => n.name)).toEqual(["researcher", "summarizer", "writer"]);
  });

  it("creates a placeholder parent when a child event arrives first", () => {
    const tree = run([sa("researcher/summarizer", 2, { case: "turnBegin", value: {} })]);
    expect(tree.map((n) => n.scope)).toEqual(["researcher", "researcher/summarizer"]);
    // The synthesized parent sits at depth 1, idle until its own event lands.
    expect(tree[0]).toMatchObject({ depth: 1, status: "idle" });
  });

  it("derives status and counts tool calls from the inner event stream", () => {
    const tree = run([
      sa("researcher", 1, { case: "turnBegin", value: {} }),
      sa("researcher", 1, { case: "toolBegin", value: { call: { id: "c1", name: "search" } } }),
      sa("researcher", 1, { case: "toolBegin", value: { call: { id: "c2", name: "fetch" } } }),
      sa("researcher", 1, { case: "turnEnd", value: { result: { text: "the summary" } } }),
    ]);
    expect(tree).toHaveLength(1);
    expect(tree[0]).toMatchObject({ status: "done", toolCalls: 2, resultText: "the summary" });
  });

  it("ignores non-sub-agent frames", () => {
    const tree = run([runner({ case: "textDelta", value: { text: "hi" } })]);
    expect(tree).toEqual([]);
  });
});
