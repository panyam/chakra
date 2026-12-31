import { registerBlock } from "./blocks.js";
import { mdNodes, type MdNode } from "./markdown.js";

// diffLines returns a diff's lines, each in a span with the class add, del,
// hunk or meta.
export function diffLines(text: string): MdNode[] {
  const lines = text.split("\n");
  return lines.map((line, i) => {
    const c = kind(line, lines[i - 1] ?? "", lines[i + 1] ?? "");
    return { tag: "span", attrs: { class: c ? `dl ${c}` : "dl" }, children: [line + (i < lines.length - 1 ? "\n" : "")] };
  });
}

function kind(line: string, before: string, after: string): string {
  // "--- x" can also be a deleted line that starts with "-- ", as in SQL. A
  // file header has both lines.
  const header = (a: string, b: string) => a.startsWith("--- ") && b.startsWith("+++ ");
  if (header(line, after) || header(before, line) || /^(diff|index) /.test(line)) return "meta";
  if (line.startsWith("@@")) return "hunk";
  if (line.startsWith("+")) return "add";
  if (line.startsWith("-")) return "del";
  return "";
}

// diffElement returns a diff as a colored code block.
export function diffElement(text: string): Node {
  return mdNodes([{ tag: "pre", attrs: { class: "diff" }, children: [{ tag: "code", children: diffLines(text) }] }])[0]!;
}

const draw = ({ text }: { text: string }) => diffElement(text);

registerBlock("diff", { draw });
registerBlock("patch", { draw });
