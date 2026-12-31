import { describe, expect, it } from "vitest";
import results from "./results.json";
import { contentParts, indentJson, language, rawText, type ContentPart } from "../src/view/content.js";
import "../src/view/highlight.js";

describe("contentParts", () => {
  it("reads each kind of MCP content", () => {
    const parts = contentParts({
      content: [
        { type: "text", text: "plain" },
        { type: "text", text: "" },
        { type: "image", mimeType: "Image/PNG; q=1", data: "AAAA" },
        { type: "resource", resource: { uri: "file:///a.md", mimeType: "text/markdown", text: "# a" } },
        { type: "resource", resource: { uri: "file:///a.zip", mimeType: "application/zip", blob: "UEs=" } },
        { type: "resource_link", uri: "https://x.test/r", name: "r", title: "Report" },
        { type: "hologram", data: "AA==" },
      ],
    });
    expect(parts.map((p) => [p.type, p.text ?? p.data ?? p.name])).toEqual([
      ["", "plain"],
      ["image/png", "AAAA"],
      ["text/markdown", "# a"],
      ["application/zip", "UEs="],
      ["resource_link", "Report"],
      ["hologram", "AA=="],
    ]);
  });

  it("takes text for JSON only when all of it is an object or a list", () => {
    const type = (text: string) => contentParts({ content: [{ type: "text", text }] })[0]!.type;
    expect(['[{"a": 1}]', ' {"a": 1}\n', "42", '"x"', "[tool result 5B]", '{"a": 1} trailing'].map(type)).toEqual(["application/json", "application/json", "", "", "", ""]);
  });

  it("shows structured content only when there is no text", () => {
    const structuredContent = { answer: 42 };
    expect(contentParts({ content: [{ type: "text", text: "42" }], structuredContent })).toEqual([{ type: "", text: "42" }]);
    expect(contentParts({ content: [], structuredContent })).toEqual([{ type: "application/json", text: '{"answer":42}' }]);
  });
});

// agentchat reads the same examples, in surfaces/chat/content_test.go.
interface Example { name: string; result: object; parts: (ContentPart & { language: string })[] }
const examples = results as unknown as Example[];

describe("results.json", () => {
  it.each(examples)("$name", ({ result, parts }) => {
    const got = contentParts(result).map((p) => ({ ...p, language: p.type === "text/markdown" ? "markdown" : language(p.type) }));
    expect(JSON.parse(JSON.stringify(got))).toEqual(parts);
  });
});

describe("indentJson", () => {
  it("lays out JSON as JSON.stringify does", () => {
    for (const v of [{ a: [1, { b: null }], c: "x, {y}: \"z\" \\", d: {}, e: [] }, [], [[]], [[1], {}], "x"]) {
      expect(indentJson(JSON.stringify(v))).toBe(JSON.stringify(v, null, 2));
      expect(indentJson(JSON.stringify(v, null, 4))).toBe(JSON.stringify(v, null, 2));
    }
  });

  it("keeps the digits of a number too long for JavaScript", () => {
    expect(indentJson('{"id":12345678901234567890}')).toBe('{\n  "id": 12345678901234567890\n}');
  });
});

describe("rawText", () => {
  it("is the exact text of a part that is drawn some other way", () => {
    expect(rawText({ type: "application/json", text: "[1]" })).toBe("[1]");
    expect(rawText({ type: "text/x-go", text: "package a" })).toBe("package a");
    expect(rawText({ type: "image/svg+xml", data: btoa("<svg/>") })).toBe("<svg/>");
    for (const type of ["", "text/plain", "text/html"]) expect(rawText({ type, text: "x" })).toBeUndefined();
    expect(rawText({ type: "image/png", data: "AAAA" })).toBeUndefined();
  });
});
