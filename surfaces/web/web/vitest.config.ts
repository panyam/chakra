import { fileURLToPath } from "node:url";
import { defineConfig } from "vitest/config";

// agentweb's tests run against @panyam/chakra-web's source, as tsc and
// esbuild do through the "chakra-source" condition, so they need no build of
// the package first.
export default defineConfig({
  resolve: {
    alias: { "@panyam/chakra-web": fileURLToPath(new URL("../ts/src/index.ts", import.meta.url)) },
  },
});
