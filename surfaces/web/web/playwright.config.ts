import { defineConfig, devices } from "@playwright/test";
import { copilotAgentPort, copilotAppPort, freePorts, pagesPort, roomsAgentPort, roomsAppPort, serverPort as port } from "./e2e/ports";

// The e2e checks drive the page the Go binary serves, bundle included, over
// internal/e2eserver's stub connections. They run with `make test-web-e2e`.
// The <chakra-chat> checks load host pages from pagesPort, a second origin,
// so the element calls the API across origins as it would from another app.
export default defineConfig({
  testDir: "e2e",
  testMatch: "*.e2e.ts",
  forbidOnly: !!process.env.CI,
  reporter: process.env.CI ? "github" : "list",
  use: { baseURL: `http://127.0.0.1:${port}`, trace: "retain-on-failure" },
  projects: [{ name: "chromium", use: { ...devices["Desktop Chrome"] } }],
  webServer: [
    {
      command: `node web/e2e/pages/build.mjs && go run ./internal/e2eserver -addr 127.0.0.1:${port} -pages-addr 127.0.0.1:${pagesPort}`,
      cwd: "..",
      url: `http://127.0.0.1:${port}/`,
      reuseExistingServer: !process.env.CI && !freePorts,
      timeout: 120_000,
    },
    {
      // The <chakra-chat> room checks (#324): an app origin with a relay, a
      // rooms bridge and a page on 8097, and agentweb on 8096. It is its own
      // Go module, so massrelay stays out of this one.
      command: `go run . -app-addr 127.0.0.1:${roomsAppPort} -agent-addr 127.0.0.1:${roomsAgentPort}`,
      cwd: "../../../tests/chat_element_rooms_e2e",
      url: `http://127.0.0.1:${roomsAppPort}/`,
      reuseExistingServer: !process.env.CI && !freePorts,
      timeout: 180_000,
    },
    {
      // Copilot's kanban board (#400): the app on 8095 and agentweb on 8094,
      // on a scripted model that answers the done-check trigger.
      command: `go run . -stub -app-addr 127.0.0.1:${copilotAppPort} -agent-addr 127.0.0.1:${copilotAgentPort}`,
      cwd: "../../../examples/agents/copilot/web",
      url: `http://127.0.0.1:${copilotAppPort}/`,
      reuseExistingServer: !process.env.CI && !freePorts,
      timeout: 180_000,
    },
  ],
});
