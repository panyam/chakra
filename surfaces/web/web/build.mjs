import { build } from "esbuild";
import { solidPlugin } from "esbuild-plugin-solid";
import { createRequire } from "module";
import { existsSync, mkdirSync, readFileSync, readdirSync, rmSync, writeFileSync } from "fs";
import { runInNewContext } from "vm";

const require = createRequire(import.meta.url);

// The bundle is emitted into the Go module's static/ tree (agent/web/static),
// which shell.go embeds. Committing the built bundle keeps `just test-agent`
// and `go build` working with no Node step; a rebuild refreshes it in place.
const OUT = "../static";

if (!existsSync(OUT)) mkdirSync(OUT, { recursive: true });

// Clear previously emitted bundles first. splitting names lazy chunks with a
// content hash, so a rebuild would otherwise leave orphaned chunks beside the
// new ones. Only .js/.js.map are removed; dockview.css is rewritten below.
for (const f of readdirSync(OUT)) {
  if (f.endsWith(".js") || f.endsWith(".js.map")) rmSync(`${OUT}/${f}`);
}

// Pin a single Solid reactive core. Two copies of solid-js make cross-island
// reactivity (a shared store's setState) silently no-op, so alias every entry
// to one physical file. Carry this guard forward as islands multiply (#1198).
const solidAlias = {
  "solid-js": require.resolve("solid-js/dist/solid.js"),
  "solid-js/web": require.resolve("solid-js/web/dist/web.js"),
  "solid-js/store": require.resolve("solid-js/store/dist/store.js"),
};

// Mermaid and highlight.js are large, and both bundles below need them. They
// are built once into static/blocks/, and each bundle imports them from there
// when a message first needs one.
const BLOCKS = `${OUT}/blocks`;
rmSync(BLOCKS, { recursive: true, force: true });
await build({
  entryPoints: { mermaid: "../ts/src/view/mermaid-lib.ts", highlight: "../ts/src/view/highlight-lib.ts" },
  outdir: BLOCKS,
  bundle: true,
  splitting: true,
  format: "esm",
  target: "es2022",
  minify: true,
  conditions: ["chakra-source", "import", "browser", "default"],
  logLevel: "warning",
});
// agentchat draws diagrams with the same Mermaid, in a hidden browser. It has no
// server to load parts from, so its build is one file.
await build({
  entryPoints: { mermaid: "../ts/src/view/mermaid-page.ts" },
  outdir: "../../chat/browser",
  bundle: true,
  format: "iife",
  target: "es2022",
  minify: true,
  conditions: ["chakra-source", "import", "browser", "default"],
  logLevel: "warning",
});
const sharedBlocks = {
  name: "shared-blocks",
  setup(b) {
    b.onResolve({ filter: /\/(mermaid|highlight)-lib\.js$/ }, ({ path }) => ({ path: `./blocks/${path.match(/(\w+)-lib/)[1]}.js`, external: true }));
  },
};

// splitting + outdir (not outfile) so the dynamic import of DockviewWorkspace
// (main.ts) becomes its own chunk: dockview-core loads only on the dockview
// layout, leaving the mobile path unaffected. The named entry keeps the output
// at static/app.js; lazy chunks land beside it and are fetched on demand.
await build({
  entryPoints: { app: "src/main.ts" },
  outdir: OUT,
  bundle: true,
  splitting: true,
  format: "esm",
  target: "es2022",
  minify: true,
  sourcemap: true,
  alias: solidAlias,
  mainFields: ["module", "browser", "main"],
  conditions: ["chakra-source", "import", "browser", "default"],
  plugins: [sharedBlocks, solidPlugin()],
  logLevel: "info",
});

// <chakra-chat> is a separate entry (#314). A page loads it with one script
// tag from another origin, and it shares no module instances with app.js.
// The rooms client is its one lazy chunk (#324), fetched beside it only when
// a page sets room-join, so a chat without a room loads one file.
await build({
  entryPoints: { "chakra-chat": "src/element/chakra-chat.ts" },
  outdir: OUT,
  bundle: true,
  splitting: true,
  chunkNames: "chakra-chat-[name]-[hash]",
  format: "esm",
  target: "es2022",
  minify: true,
  sourcemap: true,
  alias: solidAlias,
  mainFields: ["module", "browser", "main"],
  conditions: ["chakra-source", "import", "browser", "default"],
  plugins: [sharedBlocks],
  logLevel: "info",
});

// Dockview's structural CSS goes out as its own file so the shell links it only
// on the dockview layout; the mobile page never requests it. Themes are applied
// in JS (themeLight/themeDark), not via CSS files.
//
// dockview-core 8 ships no .css file. Only its UMD build (dist/dockview-core.js)
// carries the stylesheet, as a string it injects on load; the ESM build esbuild
// bundles from has none, so without this the dock renders unstyled. Pull the
// string out of the UMD build and fail the build if that shape ever changes.
const umd = readFileSync(require.resolve("dockview-core/dist/dockview-core.js"), "utf8");
const css = umd.match(/cssinject:[^\n]*dockview\.css[\s\S]*?\.textContent = ("(?:[^"\\]|\\.)*");/);
if (!css) throw new Error("build: dockview-core's UMD build no longer embeds dockview.css; find where v" + require("dockview-core/package.json").version + " ships it");
writeFileSync(`${OUT}/dockview.css`, runInNewContext(css[1]));

// xterm.js ships its stylesheet as a file. TerminalOutput links it the first
// time a tty process is on screen (#218).
writeFileSync(`${OUT}/xterm.css`, readFileSync(require.resolve("@xterm/xterm/css/xterm.css")));
