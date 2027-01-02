// Loads the notation in argv[2] with the tree it runs in, and prints JSON:
// each line's layout as "cycle [breaks]", and the messages of load's errors.
// thrown is set instead when load throws. It uses only names that the tasks'
// base commits have.
import { pathToFileURL } from "node:url";

const mod: any = await import(pathToFileURL(process.cwd() + "/src/index.ts").href);
const load = mod.load ?? mod.default.load;
const lines: string[] = [];
const walk = (block: any) => {
  for (const item of block.children?.() ?? []) {
    if (item.TYPE == "Line" && item.layoutParams) {
      lines.push(`${item.layoutParams.cycle} [${item.layoutParams.lineBreaks}]`);
    }
    walk(item);
  }
};
try {
  const [notation, , errors] = load(process.argv[2]);
  walk(notation);
  console.log(JSON.stringify({ lines, errors: errors.map((e: any) => e.message) }));
} catch (e: any) {
  console.log(JSON.stringify({ thrown: String(e?.message ?? e) }));
}
