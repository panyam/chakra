import { describe, expect, it } from "vitest";
import { blockType } from "../src/view/blocks.js";
import { diffLines } from "../src/view/diff.js";
import "../src/view/highlight.js";
import { highlight } from "../src/view/highlight-lib.js";
import type { MdNode } from "../src/view/markdown.js";

const text = (ns: MdNode[]): string => ns.map((n) => (typeof n === "string" ? n : text(n.children))).join("");
const spans = (ns: MdNode[]): string[] => ns.flatMap((n) => (typeof n === "string" ? [] : [`${n.attrs?.class}: ${text(n.children)}`, ...spans(n.children)]));

describe("highlight", () => {
  it("marks the parts of the code and keeps its text", () => {
    const code = 'func main() { x := "<b>" // hi\n}';
    const out = highlight("go", code);
    expect(text(out)).toBe(code);
    expect(spans(out)).toEqual(expect.arrayContaining(["hl-keyword: func", 'hl-string: "<b>"', "hl-comment: // hi"]));
  });

  it("can color every language it is registered for", () => {
    for (const lang of "bash sh zsh c h cpp cc c++ hpp css dockerfile docker go golang java javascript js jsx mjs cjs json jsonc makefile make mk protobuf proto python py rust rs sql typescript ts tsx mts cts xml html svg yaml yml".split(" ")) {
      expect(blockType(lang), lang).toBeDefined();
      expect(text(highlight(lang, "a = 1")), lang).toBe("a = 1");
    }
    expect(blockType("brainfuck")).toBeUndefined();
  });
});

describe("diffLines", () => {
  it("marks each line by its kind", () => {
    const diff = "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1,2 +1,2 @@\n same\n--- a comment in SQL\n+new";
    const out = diffLines(diff);
    expect(text(out)).toBe(diff);
    expect(spans(out).map((s) => s.split(":")[0])).toEqual(["dl meta", "dl meta", "dl meta", "dl hunk", "dl", "dl del", "dl add"]);
  });
});
