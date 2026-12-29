import { describe, expect, it } from "vitest";
import { MobileNavController, panelsFor, type MobileNavState } from "./mobilenav.js";
import { frame, runner, subAgent as sub } from "./testframes.js";

const subAgent = sub("researcher", 1, { case: "turnBegin", value: {} });
const toolBegin = runner({ case: "toolBegin", value: {} });
const textDelta = runner({ case: "textDelta", value: { text: "x" } });
const turnDone = frame({ case: "turnDone", value: {} });
const ask = frame({ case: "elicitRequest", value: {} });

function make() {
  let last: MobileNavState | null = null;
  const nav = new MobileNavController((s) => (last = s));
  return { nav, last: () => last! };
}

describe("panelsFor", () => {
  it("routes events to the panels they change", () => {
    expect(panelsFor(subAgent)).toEqual(["agents"]);
    expect(panelsFor(toolBegin)).toEqual(["tools"]);
    expect(panelsFor(textDelta)).toEqual([]);
    expect(panelsFor(turnDone)).toEqual(["chat"]);
    expect(panelsFor(ask)).toEqual(["chat"]);
  });
});

describe("MobileNavController", () => {
  it("starts on the chat with nothing unread", () => {
    const { nav } = make();
    expect(nav.visible()).toBe("chat");
    expect(nav.snapshot.unread.size).toBe(0);
  });

  it("marks hidden panels unread and clears them when shown", () => {
    const { nav, last } = make();
    nav.note(subAgent);
    nav.note(toolBegin);
    expect([...last().unread].sort()).toEqual(["agents", "tools"]);
    nav.show("agents");
    expect([...last().unread]).toEqual(["tools"]);
  });

  it("does not mark the visible panel", () => {
    const { nav } = make();
    nav.note(turnDone);
    expect(nav.snapshot.unread.has("chat")).toBe(false);
  });

  it("marks the chat when an ask or a finished turn arrives elsewhere", () => {
    const { nav, last } = make();
    nav.show("tools");
    nav.note(ask);
    expect(last().unread.has("chat")).toBe(true);
    nav.show("chat");
    expect(last().unread.has("chat")).toBe(false);
  });

  it("opens drawer panels over the tab and goes back to it", () => {
    const { nav, last } = make();
    nav.show("activity");
    nav.openDrawer();
    expect(last().drawer).toBe(true);
    nav.openMore("memory");
    expect(last().drawer).toBe(false);
    expect(nav.visible()).toBe("memory");
    nav.back();
    expect(nav.visible()).toBe("activity");
  });

  it("closes a drawer panel when a tab is chosen", () => {
    const { nav } = make();
    nav.openMore("budget");
    nav.show("tools");
    expect(nav.snapshot.more).toBeNull();
    expect(nav.visible()).toBe("tools");
  });
});
