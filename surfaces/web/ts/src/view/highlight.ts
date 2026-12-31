import { registerBlock, type Block } from "./blocks.js";
import { mdNodes } from "./markdown.js";

// names has every language that highlight-lib.ts loads, with the names people
// give it after a fence. A block in another language doesn't load the library.
const names =
  "bash sh zsh c h cpp cc c++ hpp css dockerfile docker go golang java javascript js jsx mjs cjs json jsonc makefile make mk protobuf proto python py rust rs sql typescript ts tsx mts cts xml html svg yaml yml";

// A block this long takes noticeable time to color.
const tooLong = 100_000;

async function draw({ lang, text }: Block): Promise<Node | null> {
  if (text.length > tooLong) return null;
  const { highlight } = await import("./highlight-lib.js");
  return mdNodes([{ tag: "pre", children: [{ tag: "code", children: highlight(lang.toLowerCase(), text) }] }])[0]!;
}

for (const name of names.split(" ")) registerBlock(name, { draw });
