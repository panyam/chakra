import { describe, expect, it } from "vitest";
import type { Frame } from "@panyam/chakra-web";
import { frame, runner as re } from "../testframes.js";
import { emptyActivity, foldActivity, type Activity } from "./activity.js";

const fold = (...evs: Frame[]): Activity => evs.reduce(foldActivity, emptyActivity);

describe("foldActivity", () => {
  it("accumulates thinking and clears it on the next turn", () => {
    const a = fold(re({ case: "thinkingDelta", value: { text: "hmm " } }), re({ case: "thinkingDelta", value: { text: "ok" } }));
    expect(a.thinking).toBe("hmm ok");
    expect(foldActivity(a, re({ case: "turnBegin", value: {} }), 3)).toEqual({ ...emptyActivity, anchor: 3 });
  });

  it("tracks each tool call from begin to its end status", () => {
    const a = fold(
      re({ case: "toolBegin", value: { call: { id: "1", name: "search" } } }),
      re({ case: "toolBegin", value: { call: { id: "2", name: "write" } } }),
      re({ case: "toolDenied", value: { call: { id: "2", name: "write" } } }),
      re({ case: "toolEnd", value: { call: { id: "1", name: "search" } } }),
    );
    expect(a.tools).toEqual([
      { id: "1", name: "search", status: "done", anchor: 0 },
      { id: "2", name: "write", status: "denied", anchor: 1 },
    ]);
  });

  it("shows a failure that the tool reports as an error", () => {
    const a = fold(
      re({ case: "toolBegin", value: { call: { id: "1", name: "run_test" } } }),
      re({ case: "toolEnd", value: { call: { id: "1", name: "run_test" }, result: { isError: true, content: [{ type: "text", text: "not permitted" }] } } }),
    );
    expect(a.tools[0]!.status).toBe("error");
  });

  it("keeps the calls of earlier turns, and ends one that never finished", () => {
    const begin = (id: string) => re({ case: "toolBegin", value: { call: { id, name: "x" } } });
    const end = (id: string) => re({ case: "toolEnd", value: { call: { id, name: "x" } } });
    const next = re({ case: "turnBegin", value: {} });
    // Some models give the first call of every turn the same id.
    const a = fold(begin("1"), end("1"), begin("2"), next, begin("1"));
    expect(a.tools.map((t) => `${t.id} ${t.status}`)).toEqual(["1 done", "2 cancelled", "1 running"]);
    expect(foldActivity(a, end("1")).tools.map((t) => t.status)).toEqual(["done", "cancelled", "done"]);
  });

  it("puts a call after the lines that came before it", () => {
    const begin = (id: string) => re({ case: "toolBegin", value: { call: { id, name: "x" } } });
    const a = foldActivity(foldActivity(foldActivity(emptyActivity, re({ case: "turnBegin", value: {} }), 1), begin("1"), 1), begin("2"), 2);
    expect([a.anchor, ...a.tools.map((t) => t.anchor)]).toEqual([1, 1, 2]);
  });

  it("returns the same object for events it does not use", () => {
    const a = fold(re({ case: "toolBegin", value: { call: { id: "1", name: "x" } } }));
    expect(foldActivity(a, frame({ case: "message", value: { text: "hi" } }))).toBe(a);
    expect(foldActivity(a, re({ case: "textDelta", value: { text: "x" } }))).toBe(a);
    expect(foldActivity(a, re({ case: "toolEnd", value: { call: { id: "nope", name: "x" } } }))).toBe(a);
  });
});
