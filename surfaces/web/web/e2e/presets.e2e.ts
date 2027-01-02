import { expect, test, type Locator } from "@playwright/test";

// A new session behaves as the picked preset, on chat and on every other
// product, and the list says so (#811).
for (const [name, base] of [
  ["chat", "/chat/"],
  ["coding", "/code/"],
]) {
  test(`a new ${name} session gets the preset you pick`, async ({ page, request }) => {
    await page.goto(`${base}sessions`);
    const pick = page.getByLabel("A new session behaves as");
    await expect(pick).toHaveValue("");
    await pick.selectOption("reviewer");
    await expect(page.getByText("Reviews the code and can't edit it")).toBeVisible();
    await page.getByRole("button", { name: "New session" }).click();
    await expect(page).toHaveURL(new RegExp(`${base}sessions/[^/]+$`));
    const id = page.url().split("/").pop();

    const res = await request.post("/chakra.web.v1.HostService/ListSessions", { data: {} });
    expect((await res.json()).sessions.find((s: any) => s.sessionId === id).preset.name).toBe("reviewer");
    await page.goto(`${base}sessions`);
    // A wide table and a phone's rows have the name in different places.
    for (const width of [1100, 390]) {
      await page.setViewportSize({ width, height: 800 });
      await expect(page.locator(`[data-session="${id}"] .ss-sub:visible`)).toContainText("reviewer");
    }
  });
}

test("the preset picker fits a phone", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 800 });
  await page.goto("/repos/sessions?layout=mobile");
  await expect(page.getByLabel("A new session behaves as")).toBeInViewport({ ratio: 1 });
  // It ends where the button above it ends.
  const right = async (l: Locator) => {
    const b = (await l.boundingBox())!;
    return Math.round(b.x + b.width);
  };
  expect(await right(page.getByLabel("A new session behaves as"))).toBe(await right(page.getByRole("button", { name: "New session" })));
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
});
