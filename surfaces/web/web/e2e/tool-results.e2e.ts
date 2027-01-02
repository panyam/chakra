import { expect, test, type Page } from "@playwright/test";
import { pagesPort } from "./ports";

// A tool's result in <chakra-chat-view>, on a page that has no chakra server.
type Content = Record<string, unknown>;
const show = (page: Page, ...results: (Content[] | Content)[]) =>
  page.evaluate((rs) => {
    const items = rs.map((r, i) => ({ id: `t${i}`, role: "tool", status: "done", text: `tool${i} · done`, result: Array.isArray(r) ? { content: r } : r }));
    (document.querySelector("chakra-chat-view") as any).state = { items };
  }, results);
const text = (t: string) => ({ type: "text", text: t });
const doc = (mimeType: string, t: string, uri = "") => ({ type: "resource", resource: { mimeType, text: t, uri } });
const lines = (n: number) => Array.from({ length: n }, (_, i) => `row ${i}`).join("\n");
const button = (page: Page, name: string) => page.getByRole("log").getByRole("button", { name, exact: true });
const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==";

for (const [name, query, size] of [
  ["desktop", "", { width: 1200, height: 800 }],
  ["phone", "?layout=mobile", { width: 390, height: 700 }],
] as const) {
  test(`agentweb shows a session's results on a ${name}, also after the next message and a reload`, async ({ page, request }) => {
    const res = await request.post("/chakra.web.v1.HostService/CreateSession", { data: { product: "results" } });
    const { sessionId } = await res.json();
    await page.setViewportSize(size);
    await page.goto(`/chat/sessions/${sessionId}${query}`);
    const log = page.getByRole("log");
    const send = async (t: string, answer: string) => {
      await page.getByPlaceholder(/Message the agent/).fill(t);
      await page.keyboard.press("Enter");
      await expect(log.getByText(answer)).toBeVisible();
    };
    await send("run them", "All four ran.");
    await send("thanks", "You're welcome.");
    const check = async () => {
      const tool = log.locator(".line.tool");
      await expect(tool.locator(".result-head")).toHaveText(["picture · done", "list · done", "check · error", "logs · done"]);
      await expect(tool.nth(0).getByRole("img", { name: "dot" })).toBeVisible();
      await expect(tool.nth(1).locator("pre")).toContainText('"title": "first"');
      await expect(tool.nth(2).locator(".result")).toHaveText("argument not permitted");
      await expect(tool.nth(3)).toContainText("row 9");
      await expect(tool.nth(3)).not.toContainText(/read_tool_result|row 999/);
      await tool.nth(3).getByRole("button", { name: "Expand" }).click();
      await expect(tool.nth(3)).toContainText("row 999");
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    };
    await check();
    await page.reload();
    await check();
  });
}

test("agentweb loads a picture from its own address, once", async ({ page, request }) => {
  const rpc = "/chakra.web.v1.HostService";
  const { sessionId } = await (await request.post(`${rpc}/CreateSession`, { data: { product: "results" } })).json();
  await request.post(`${rpc}/Submit`, { data: { sessionId, input: "run them" } });
  const events = await (await request.post(`${rpc}/ListEvents`, { data: { sessionId, limit: 500 } })).text();
  expect(events).toContain('"stored"');
  expect(events).not.toContain(png.slice(0, 40));

  await page.goto(`/chat/sessions/${sessionId}`);
  const img = page.getByRole("log").getByRole("img", { name: "dot" });
  await img.scrollIntoViewIfNeeded();
  await expect.poll(() => img.evaluate((i: HTMLImageElement) => i.naturalWidth)).toBe(1);
  const src = await img.evaluate((i: HTMLImageElement) => i.src);
  expect(src).toContain(`${rpc}/blobs/sha256:`);
  await page.goto("about:blank");
  await page.goto(`/chat/sessions/${sessionId}`);
  await img.scrollIntoViewIfNeeded();
  await expect.poll(() => img.evaluate((i: HTMLImageElement) => i.naturalWidth)).toBe(1);
  // transferSize is 0 for a picture that came from the browser's cache.
  expect(await page.evaluate((u) => (performance.getEntriesByName(u)[0] as PerformanceResourceTiming).transferSize, src)).toBe(0);
});

test.describe("in <chakra-chat-view>", () => {
  test.beforeEach(async ({ page }) => {
    await page.goto(`http://127.0.0.1:${pagesPort}/view.html`);
    await page.waitForFunction(() => customElements.get("chakra-chat-view"));
  });

  test("each content type is drawn its own way", async ({ page }) => {
    await show(
      page,
      [text('[{"id":12345678901234567890,"ok":true}]')],
      [doc("text/markdown", "# Title\n\n| a |\n|---|\n| b |", "file:///notes.md")],
      [doc("text/x-diff", "@@ -1 +1 @@\n-old\n+new")],
      [doc("text/x-go", "func main() {}")],
      [{ type: "image", mimeType: "image/png", data: png, name: "dot" }],
      [{ type: "resource_link", uri: "https://x.test/r", name: "Report" }, { type: "resource_link", uri: "file:///etc/x", name: "local" }],
      [{ type: "audio", mimeType: "audio/wav", data: "A".repeat(4096) }],
      { content: [], structuredContent: { answer: 42 } },
      [text("just text")],
    );
    const line = (i: number) => page.locator(".line.tool").nth(i);
    await expect(line(0).locator("pre")).toHaveText('[\n  {\n    "id": 12345678901234567890,\n    "ok": true\n  }\n]');
    await expect(line(0).locator(".hl-literal")).toHaveText("true");
    await expect(line(1).getByRole("heading", { name: "Title" })).toBeVisible();
    await expect(line(1)).toContainText("file:///notes.md");
    await expect(line(2).locator(".add")).toHaveText("+new");
    await expect(line(3).locator(".hl-keyword")).toHaveText("func");
    await expect(line(4).getByRole("img", { name: "dot" })).toBeVisible();
    await expect(line(5).getByRole("link")).toHaveText(["Report"]);
    await expect(line(5)).toContainText("local (file:///etc/x)");
    await expect(line(6).locator(".result")).toHaveText("audio/wav · 3 KB");
    await expect(line(7).locator("pre")).toHaveText('{\n  "answer": 42\n}');
    await expect(line(8).locator(".result")).toHaveText("just text");

    await line(4).getByRole("button", { name: "Open the image full screen" }).click();
    await expect(page.getByRole("dialog", { name: "Image" }).getByRole("img")).toBeVisible();
  });

  test("a stored file shows from its address, or gets a download link", async ({ page }) => {
    const svg = '<svg xmlns="http://www.w3.org/2000/svg" width="20" height="20"><rect width="20" height="20"/></svg>';
    const asked: string[] = [];
    await page.route("**/files/**", (r) => {
      asked.push(r.request().url().split("/files/")[1]! + (r.request().headers()["x-token"] ? " with token" : ""));
      if (r.request().url().includes("gone")) return r.fulfill({ status: 404, body: "no such file" });
      const isSvg = r.request().url().includes("svg");
      return r.fulfill({ contentType: isSvg ? "image/svg+xml" : "image/png", body: isSvg ? svg : Buffer.from(png, "base64") });
    });
    const stored = (hash: string, mimeType: string) => ({ type: "image", mimeType, name: hash, stored: { hash, size: "2048" } });
    const results = [[stored("dot", "image/png")], [stored("svg", "image/svg+xml")], [{ type: "resource", resource: { mimeType: "application/pdf", uri: "file:///r.pdf", stored: { hash: "pdf", size: "2048" } } }], [stored("gone", "image/png")]];
    const loaded = (name: string) => expect.poll(() => page.getByRole("img", { name }).evaluate((i: HTMLImageElement) => i.naturalWidth)).toBeGreaterThan(0);
    const tool = (i: number) => page.locator(".line.tool").nth(i);

    await show(page, ...results);
    await expect(tool(0).locator(".result")).toHaveText("dot · image/png · 2 KB"); // the page set no files

    for (const token of [false, true]) {
      await page.evaluate((withToken) => {
        const view = document.querySelector("chakra-chat-view") as any;
        view.state = { items: [] };
        view.files = { url: (hash: string) => `/files/${hash}` };
        if (withToken) view.files.load = async (u: string) => {
          const r = await fetch(u, { headers: { "x-token": "s" } });
          if (!r.ok) throw new Error(await r.text());
          return URL.createObjectURL(await r.blob());
        };
      }, token);
      asked.length = 0;
      await show(page, ...results);
      await loaded("dot");
      await loaded("svg");
      await expect(tool(2).locator(".result")).toHaveText("file:///r.pdf · application/pdf · 2 KB · Download");
      await expect(tool(3)).toContainText(token ? "no such file" : "the browser can't show it");
      expect(asked.some((a) => a.startsWith("pdf"))).toBe(false); // only when the user asks
      expect(asked.every((a) => a.endsWith("with token") === token)).toBe(true);
      await tool(1).getByRole("button", { name: "Raw text" }).click();
      await expect(tool(1).locator("pre")).toHaveText(svg);
      const download = page.waitForEvent("download");
      await tool(2).getByRole("link", { name: "Download" }).click();
      await download;
    }
  });

  test("a result starts as a preview, and the buttons change its size", async ({ page }) => {
    await show(page, [text(lines(500))]);
    const body = page.locator(".result");
    await expect(body.locator("pre")).toHaveText(lines(10));
    await button(page, "Expand").click();
    await expect(body.locator("pre")).toHaveText(lines(500));
    // It scrolls inside, so its buttons are still in the log.
    const log = (await page.getByRole("log").boundingBox())!;
    expect((await body.boundingBox())!.height).toBeLessThanOrEqual(log.height * 0.7 + 1);
    await expect(button(page, "Shorten")).toBeInViewport();
    await expect(body.locator("pre")).toContainText("row 0");
    await button(page, "Shorten").click();
    await expect(body.locator("pre")).toHaveText(lines(10));
    await button(page, "Minimize").click();
    await expect(body).toBeHidden();
    await expect(page.locator(".line.tool")).toHaveText("tool0 · done");
    await page.getByText("tool0 · done").click();
    await expect(body.locator("pre")).toHaveText(lines(10));

    // A keyboard goes back and forth without losing its place.
    await button(page, "Expand").focus();
    await page.keyboard.press("Enter");
    await expect(button(page, "Shorten")).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(button(page, "Expand")).toBeFocused();
  });

  test("a short result shows whole, and several items share the preview", async ({ page }) => {
    await show(page, [text(lines(12))], [text(lines(8)), text("second"), text(lines(9)), text("last")]);
    const tools = page.locator(".line.tool");
    await expect(tools.nth(0).locator("pre")).toHaveText(lines(12));
    await expect(tools.nth(0).getByRole("button")).toHaveCount(1); // Minimize
    await expect(tools.nth(1).locator("pre")).toHaveText([lines(8), "second", "row 0"]);
    await tools.nth(1).getByRole("button", { name: "Expand" }).click();
    await expect(tools.nth(1).locator("pre")).toHaveText([lines(8), "second", lines(9), "last"]);
  });

  test("a failed call lines up with the others, and text has one font", async ({ page }) => {
    await show(page, [text("[1]")], [text("plain")]);
    await page.evaluate(() => {
      const view = document.querySelector("chakra-chat-view") as any;
      view.state = { items: view.state.items.map((i: object, n: number) => ({ ...i, status: n ? "error" : "done" })) };
    });
    const [a, b] = await Promise.all([0, 1].map((i) => page.locator(".result").nth(i).boundingBox()));
    expect([b!.x, b!.width]).toEqual([a!.x, a!.width]);
    const code = page.locator(".result pre code");
    await expect(code).toHaveCSS("font-family", await page.locator(".result pre").nth(1).evaluate((e) => getComputedStyle(e).fontFamily));
  });

  test("Raw shows the exact text, and an open result is not redrawn", async ({ page }) => {
    const json = '{"b":1,  "a":[1,2]}';
    await show(page, [text(json)]);
    const pre = page.locator(".result pre");
    await expect(pre).toContainText('"b": 1');
    await button(page, "Raw text").click();
    await expect(pre).toHaveText(json, { useInnerText: true });
    await expect(button(page, "Raw text")).toHaveAttribute("aria-pressed", "true");
    await page.evaluate(() => {
      const view = document.querySelector("chakra-chat-view") as any;
      view.state = { items: view.state.items.map((i: object) => ({ ...i })), streaming: "more" };
    });
    await expect(pre).toHaveText(json, { useInnerText: true });
    await button(page, "Raw text").click();
    await expect(pre).toContainText('"b": 1');
  });

  test("Expand loads a result that has only its start, and says when it can't", async ({ page }) => {
    await page.evaluate(() => {
      let calls = 0;
      const loadResult = async () => {
        if (!calls++) throw new Error("not found");
        return { content: [{ type: "text", text: JSON.stringify({ whole: true }) }] };
      };
      (document.querySelector("chakra-chat-view") as any).state = { items: [{ role: "tool", text: "big · done", result: { content: [{ type: "text", text: '{"who' }] }, loadResult }] };
    });
    const body = page.locator(".result");
    await button(page, "Expand").click();
    await expect(body).toHaveText('{"whoThe full result can\'t be loaded: not found');
    await button(page, "Expand").click();
    await expect(body).toHaveText('{\n  "whole": true\n}');
    await button(page, "Shorten").click();
    await expect(button(page, "Expand")).toHaveCount(0); // all of it fits
  });

  test("an unsafe result runs nothing and makes no request", async ({ page }) => {
    const requests: string[] = [];
    page.on("request", (r) => !r.url().startsWith("data:") && requests.push(r.url()));
    const svg = '<svg xmlns="http://www.w3.org/2000/svg" width="40" height="40" onload="window.hit=1"><script>window.hit=2</script><image href="https://evil.example/a.png" width="9" height="9"/><rect width="40" height="40"/></svg>';
    await show(
      page,
      [text("<script>window.hit=3</script><img src=https://evil.example/b.png>")],
      [doc("text/html", "<img src=x onerror=window.hit=4>")],
      [doc("image/svg+xml", svg)],
      [{ type: "image", mimeType: "image/svg+xml", data: Buffer.from(svg).toString("base64") }],
      [{ type: "resource_link", uri: "javascript:window.hit=5", name: "click" }],
      [doc("text/markdown", "![p](https://evil.example/c.png) <img src=x onerror=window.hit=6>")],
      [{ type: "image", mimeType: 'image/png"onerror="window.hit=7', data: "x" }],
    );
    await expect(page.locator(".result img")).toHaveCount(2);
    for (const img of await page.locator(".result img").all()) await expect(img).toHaveJSProperty("naturalWidth", 40);
    await expect(page.getByRole("log").getByRole("link")).toHaveText(["image: p"]);
    await page.waitForTimeout(300);
    expect(requests).toEqual([]);
    expect(await page.evaluate(() => (window as any).hit)).toBeUndefined();
  });

  test("a page draws its own type, and a type that fails shows its text", async ({ page }) => {
    await show(page, [doc("text/csv", "a,b\n1,2")], [doc("text/x-broken; charset=utf-8", "source stays")], [{ type: "image", mimeType: "image/png", data: "bm90IGEgcG5n" }]);
    const results = page.locator(".result");
    await expect(results.nth(0).getByRole("cell")).toHaveText(["a", "b", "1", "2"]);
    await expect(results.nth(1)).toHaveText("source staysThis text/x-broken result can't be drawn: no such shape");
    await expect(results.nth(2)).toHaveText("image/png · 9 B: the browser can't show it");
  });

  test("opening the last result keeps its top in view", async ({ page }) => {
    await show(page, [text(lines(9))], [text(lines(9))], [doc("text/x-go", lines(400))]);
    await button(page, "Expand").click();
    await expect(page.locator(".result.full")).toBeVisible();
    await page.waitForTimeout(300);
    await expect(page.getByText("tool2 · done")).toBeInViewport();
  });
});
