import { expect, test, type Page } from "@playwright/test";
import jsQR from "jsqr";
import { server } from "./ports";

const rpc = "/chakra.web.v1.HostService/";

// scan reads the QR codes in a screenshot, the way a phone's camera would.
async function scan(page: Page): Promise<string[]> {
  const found: string[] = [];
  for (const code of await page.getByRole("img", { name: /QR code/ }).all()) {
    const png = (await code.screenshot()).toString("base64");
    const { data, width, height } = await page.evaluate(async (b64) => {
      const img = new Image();
      img.src = `data:image/png;base64,${b64}`;
      await img.decode();
      const c = document.createElement("canvas");
      [c.width, c.height] = [img.width, img.height];
      const g = c.getContext("2d")!;
      g.drawImage(img, 0, 0);
      return { data: [...g.getImageData(0, 0, c.width, c.height).data], width: c.width, height: c.height };
    }, png);
    found.push(jsQR(new Uint8ClampedArray(data), width, height)?.data ?? "unreadable");
  }
  return found;
}

test("a phone scans the code and approves the tool call", async ({ page, browser, request }) => {
  const { sessionId } = await (await request.post(rpc + "CreateSession", { data: { profile: "element" } })).json();
  await page.goto(`/chat/sessions/${sessionId}`);
  await page.getByRole("button", { name: "Share" }).click();
  const dialog = page.getByRole("dialog", { name: "Share this session" });
  await expect(dialog.getByRole("img")).toHaveCount(2);
  await expect(dialog).toContainText("a public one works from anywhere");
  const links = await scan(page);
  expect(links).toEqual([`${server}/chat/sessions/${sessionId}`, `https://devbox.example.com/chat/sessions/${sessionId}`]);
  await dialog.getByRole("button", { name: "Close" }).click();
  await expect(dialog).toBeHidden();

  const phone = await (await browser.newContext({ viewport: { width: 390, height: 700 }, userAgent: "Mobi" })).newPage();
  await phone.goto(links[0]);
  await expect(phone.getByPlaceholder(/Message the agent/)).toBeVisible();
  void request.post(rpc + "Submit", { data: { sessionId, input: "go" } }).catch(() => {});
  await phone.locator(".conv-ask-msg").waitFor();
  await phone.getByRole("button", { name: /accept|approve|yes|allow/i }).first().click();
  await expect(phone.locator(".conv-ask-msg")).toHaveCount(0);
  await expect(page.locator(".conv-ask-msg")).toHaveCount(0);
  await phone.context().close();
});

test("typing /share opens the dialog, and Copy works without HTTPS", async ({ page }) => {
  await page.addInitScript(() => {
    Object.defineProperty(navigator, "clipboard", { value: undefined });
    document.addEventListener("copy", () => {
      const el = document.activeElement as HTMLTextAreaElement;
      (window as any).copied = el.value.slice(el.selectionStart, el.selectionEnd);
    });
  });
  await page.goto("/chat/sessions/default");
  await page.getByPlaceholder(/Message the agent/).fill("/share");
  await page.keyboard.press("Enter");
  const dialog = page.getByRole("dialog", { name: "Share this session" });
  await dialog.getByRole("button", { name: "Copy link" }).first().click();
  await expect(dialog.getByRole("button", { name: "Copied" })).toHaveCount(1);
  expect(await page.evaluate(() => (window as any).copied)).toBe(`${server}/chat/sessions/default`);
});

test("a server that only this machine reaches says how to change that", async ({ page }) => {
  await page.route(/HostService\/GetSessionLinks$/, (r) => r.fulfill({ json: {} }));
  await page.goto("/chat/sessions/default");
  await page.getByRole("button", { name: "Share" }).click();
  await expect(page.getByRole("dialog")).toContainText("Only this machine can open this server");
  await expect(page.getByRole("img", { name: /QR code/ })).toHaveCount(0);
});

test("the dialog and the button fit a phone", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 700 });
  await page.goto("/chat/sessions/default?layout=mobile");
  await expect(page.getByRole("button", { name: "Share" })).toBeInViewport({ ratio: 1 });
  await page.getByRole("button", { name: "Share" }).click();
  await expect(page.getByRole("img", { name: /QR code/ }).first()).toBeInViewport({ ratio: 1 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
});
