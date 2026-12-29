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
      { id: "1", name: "search", status: "done" },
      { id: "2", name: "write", status: "denied" },
    ]);
  });

  it("returns the same object for events it does not use", () => {
    const a = fold(re({ case: "toolBegin", value: { call: { id: "1", name: "x" } } }));
    expect(foldActivity(a, frame({ case: "message", value: { text: "hi" } }))).toBe(a);
    expect(foldActivity(a, re({ case: "textDelta", value: { text: "x" } }))).toBe(a);
    expect(foldActivity(a, re({ case: "toolEnd", value: { call: { id: "nope", name: "x" } } }))).toBe(a);
  });
});
