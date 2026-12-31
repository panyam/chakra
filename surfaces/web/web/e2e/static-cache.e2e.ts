import { expect, test } from "@playwright/test";
import { pagesPort, serverPort } from "./ports";

// The same host name on both ports makes them one site, and pages of one site
// share the browser's cache.
const agentweb = `http://localhost:${serverPort}`;
const otherApp = `http://localhost:${pagesPort}`;

test("a reload downloads no script again, and another origin can use a cached one", async ({ page }) => {
  await page.goto(`${agentweb}/chat/`);
  const load = () =>
    page.evaluate(() => {
      const files = performance.getEntriesByType("resource") as PerformanceResourceTiming[];
      return files.filter((f) => f.name.includes("/static/") && f.name.endsWith(".js")).map((f) => ({ url: f.name, sent: f.transferSize, size: f.encodedBodySize, plain: f.decodedBodySize }));
    });
  await expect.poll(async () => (await load()).length).toBeGreaterThan(1);
  for (const f of await load()) expect(f.size, f.url).toBeLessThan(f.plain / 2);

  await page.reload();
  await expect.poll(async () => (await load()).length).toBeGreaterThan(1);
  const again = await load();
  for (const f of again) expect(f.sent, f.url).toBeLessThan(1000); // a 304, or nothing at all

  const chunk = again.find((f) => f.url.includes("/chunk-"))!.url;
  // Chromium sends an Origin header for a script module and none for a plain
  // fetch. So this is the copy with no CORS headers.
  await page.evaluate((url) => fetch(url).then((r) => r.text()), chunk);
  await page.goto(`${otherApp}/plain.html`);
  expect(await page.evaluate((url) => fetch(url).then((r) => r.ok, String), chunk)).toBe(true);
});
