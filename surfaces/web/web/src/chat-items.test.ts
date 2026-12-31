import { create } from "@bufbuild/protobuf";
import { ToolResultSchema } from "@panyam/chakra-web";
import { createRoot } from "solid-js";
import { describe, expect, it } from "vitest";
import { chatState, offloaded } from "./chat-items.js";
import { createConversationStore } from "./conversation.js";
import { frame, runner } from "./testframes.js";

const call = (id: string, name = "read_file") => ({ call: { id, name } });
const actions = [{ action: "accept", label: "Approve" }];

function session(...events: ReturnType<typeof frame>[]) {
  const store = createRoot(() => createConversationStore({} as any));
  events.forEach(store.ingest);
  return store;
}

const twoSteps = [
  frame({ case: "userInput", value: { text: "look", turnId: "t" } }),
  runner({ case: "turnBegin", value: {} }),
  runner({ case: "thinkingDelta", value: { text: "hm" } }, 1),
  runner({ case: "textDelta", value: { text: "Let me look." } }, 1),
  runner({ case: "stepDone", value: {} }, 1),
  runner({ case: "toolBegin", value: call("a") }, 1),
  runner({ case: "toolEnd", value: call("a") }, 1),
  runner({ case: "toolBegin", value: call("b", "grep") }, 1),
];

describe("chatState", () => {
  it("puts thinking, messages and tool calls in the order they happened", () => {
    const store = session(...twoSteps);
    let s = chatState(store, { answers: true, actions });
    expect(s.items.map((i) => `${i.role}: ${i.text}`)).toEqual(["user: look", "thinking: hm", "assistant: Let me look.", "tool: read_file · done", "tool: grep · running"]);
    expect(s.pending).toBe("calling grep…");

    store.ingest(runner({ case: "toolEnd", value: call("b", "grep") }, 1));
    store.ingest(runner({ case: "textDelta", value: { text: "## Found" } }, 2));
    s = chatState(store, { answers: true, actions });
    expect([s.streaming, s.pending]).toEqual(["## Found", ""]);

    store.ingest(frame({ case: "turnCancelled", value: { turnId: "t" } }));
    s = chatState(store, { answers: true, actions });
    expect(s.items.slice(-3).map((i) => `${i.role}: ${i.text}`)).toEqual(["tool: grep · done", "assistant: ## Found", "system: turn cancelled"]);
    expect([s.streaming, s.pending]).toEqual(["", ""]);
  });

  it("gives every item its own id, and puts extra ones at their place", () => {
    const store = session(...twoSteps);
    const items = chatState(store, { answers: true, actions, extra: [{ anchor: 2, item: { id: "card 0", role: "card" } }, { anchor: 0, item: { id: "first", role: "card" } }] }).items;
    expect(new Set(items.map((i) => i.id)).size).toBe(items.length);
    expect(items.map((i) => i.id)).toEqual(["first", "turn 0", "thinking", "turn 1", "tool 0", "tool 1", "card 0"]);
  });

  it("gives a tool line its result, as the same object each time", () => {
    const result = { content: [{ type: "text", text: "package a" }] };
    const store = session(runner({ case: "toolBegin", value: call("a") }), runner({ case: "toolEnd", value: { ...call("a"), result } }), runner({ case: "toolBegin", value: call("b") }), runner({ case: "toolDenied", value: { ...call("b"), reason: "not today" } }));
    const results = (opts = {}) => chatState(store, { answers: true, actions, ...opts }).items.map((i) => i.result);
    expect(results()).toEqual([result, { content: [{ type: "text", text: "not today" }] }]);
    expect(results()[0]).toBe(results()[0]);
    expect(results({ hideResult: (t: { status: string }) => t.status === "done" })).toEqual([undefined, expect.anything()]);
  });

  it("shows the start of an offloaded result, and gets the rest by its ref", async () => {
    const text = '[tool result 5000B, stored as res:ab12]\npreview: row 0\nrow 1…\ncall read_tool_result(ref="res:ab12") for the full output — add offset+limit for a window, or pattern to grep.';
    const getToolResult = async ({ ref }: { ref: string }) => ({ result: create(ToolResultSchema, { content: [{ type: "text", text: `all of ${ref}` }] }) });
    const store = createRoot(() => createConversationStore({ getToolResult } as any));
    [runner({ case: "toolBegin", value: call("a") }), runner({ case: "toolEnd", value: { ...call("a"), result: { content: [{ type: "text", text }] } } })].forEach(store.ingest);
    const item = chatState(store, { answers: true, actions }).items[0]!;
    expect(item.result).toEqual({ content: [{ type: "text", text: "row 0\nrow 1…" }] });
    expect(await item.loadResult!()).toEqual({ content: [{ type: "text", text: "all of res:ab12" }] });
  });

  it("lists the parts of an offloaded picture, and leaves other text alone", () => {
    const stub = '[tool result 3000000B, stored as res:cd34]\npreview: \ncall read_tool_result(ref="res:cd34") for the full output.\npart 1: image/png, 3 MB\ncall read_tool_result(ref="res:cd34", part=1) to see it.';
    expect(offloaded({ content: [{ type: "text", text: stub }] })).toEqual({ ref: "res:cd34", preview: { content: [{ type: "text", text: "part 1: image/png, 3 MB" }] } });
    expect(offloaded({ content: [{ type: "text", text: `see: ${stub}` }] })).toBeNull();
  });

  it("shows an ask with the page's own buttons, and how it ended only if asked to", () => {
    const store = session(frame({ case: "elicitRequest", value: { askId: 3n, request: { message: "run it?" } } }));
    expect(chatState(store, { answers: true, actions }).ask).toEqual({ id: 3, message: "run it?", fields: [], actions });
    store.ingest(frame({ case: "elicitResolved", value: { askId: 3n, by: "phone", question: "run it?" } }));
    const show = (answers: boolean) => chatState(store, { answers, actions });
    expect(show(true).items).toHaveLength(1);
    expect(show(false).items).toHaveLength(0);
    expect(show(true).ask).toBeNull();
    expect(show(true).notice).toBe("answered on phone");
  });
});
