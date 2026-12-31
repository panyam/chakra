import { fileURLToPath } from "node:url";
import { defineConfig } from "vitest/config";

// agentweb's tests run against @panyam/chakra-web's source, as tsc and
// esbuild do through the "chakra-source" condition, so they need no build of
// the package first. solid-js resolves to its browser build, as in the page. Its
// server build has stores that don't keep a row's identity across an update.
export default defineConfig({
  ssr: { resolve: { conditions: ["browser", "module", "import", "default"] } },
  test: { server: { deps: { inline: [/solid-js/, /tsappkit/] } } },
  resolve: {
    alias: [
      { find: /^@panyam\/chakra-web$/, replacement: fileURLToPath(new URL("../ts/src/index.ts", import.meta.url)) },
      { find: /^@panyam\/chakra-web\/view$/, replacement: fileURLToPath(new URL("../ts/src/view/index.ts", import.meta.url)) },
    ],
  },
});
