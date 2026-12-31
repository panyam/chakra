import { describe, expect, it } from "vitest";
import { statusFrom } from "./conversation.js";
import { pickerOptions, statusText } from "./status.js";

describe("statusText", () => {
  it("keeps the shell's placeholder until the host answers", () => {
    expect(statusText({ model: "", session: "" })).toBe("connecting…");
  });
  it("stops saying connecting once the host answers, even with no model name", () => {
    expect(statusText(statusFrom({ modelLabel: "", runId: "" }))).toBe("model —");
  });
  it("names the model and session", () => {
    expect(statusText({ model: "claude", session: "default" })).toBe("model claude · session default");
  });
  it("shows the approval mode when there is a gate", () => {
    expect(statusText(statusFrom({ modelLabel: "claude", runId: "r", approvalMode: "ask" }))).toBe("model claude · session r · approvals ask");
  });
  it("follows a session change with no model yet", () => {
    expect(statusText({ model: "", session: "run-2" })).toBe("model — · session run-2");
  });
});

describe("pickerOptions", () => {
  it("lists the connections when there is a choice", () => {
    expect(pickerOptions({ model: "m", session: "", providers: ["cloud", "local"], active: "local" })).toEqual(["cloud", "local"]);
  });
  it("hides the picker for one connection or none", () => {
    expect(pickerOptions({ model: "m", session: "", providers: ["only"], active: "only" })).toEqual([]);
    expect(pickerOptions({ model: "m", session: "" })).toEqual([]);
  });
});
