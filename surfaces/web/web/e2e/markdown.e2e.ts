import { expect, test } from "@playwright/test";

// A turn's two answers are two messages, each formatted, with the tool call
// between them.
for (const [name, query, size] of [
  ["desktop", "", { width: 1200, height: 800 }],
  ["phone", "?layout=mobile", { width: 390, height: 700 }],
] as const) {
  test(`an answer's markdown is formatted on a ${name}, and after a reload`, async ({ page, request }) => {
    const res = await request.post("/chakra.web.v1.HostService/CreateSession", { data: { product: "markdown" } });
    const { sessionId } = await res.json();
    await page.setViewportSize(size);
    const libraries: string[] = [];
    page.on("request", (r) => r.url().includes("/static/blocks/") && libraries.push(r.url()));
    await page.goto(`/chat/sessions/${sessionId}${query}`);
    await expect(page.getByPlaceholder(/Message the agent/)).toBeVisible();
    expect(libraries).toEqual([]); // they load with the first block
    await page.getByPlaceholder(/Message the agent/).fill("**which** binaries?");
    await page.keyboard.press("Enter");
    const check = async () => {
      const log = page.getByRole("log");
      await expect(log.getByRole("heading", { name: "Binaries" })).toBeVisible();
      await expect(log.getByRole("cell", { name: "surfaces/chat" })).toBeVisible();
      // Until the diagram shows, its source is a second <pre>.
      await expect(log.getByRole("img", { name: "diagram" })).toBeVisible();
      await expect(log.locator(".line.assistant pre")).toHaveText("func main() {}");
      await expect(log.locator(".hl-keyword")).toHaveText("func");
      await expect(log.locator(".line")).toHaveClass([/user/, /assistant/, /tool/, /assistant/]);
      await expect(log.locator(".line").nth(0)).toHaveText("**which** binaries?");
      await expect(log.locator(".line").nth(1)).toHaveText("Let me look.");
      await expect(log.locator(".line").nth(2).locator(".result-head")).toHaveText("lookup · done");
      await expect(log.locator(".line").nth(2).locator(".result")).toHaveText("42");
    };
    await check();
    await page.reload();
    await check();
  });
}
