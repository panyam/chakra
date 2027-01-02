import { expect, test } from "@playwright/test";

// A product with several sources has them as checkboxes, and a new session
// works on the ticked ones (#731).
test("a new session works on the folders you tick, and the list names them", async ({ page, request }) => {
  await page.goto("/repos/sessions");
  const start = page.getByRole("button", { name: "New session" });
  await expect(page.getByRole("checkbox")).toHaveCount(3);
  await expect(page.getByRole("checkbox", { checked: true })).toHaveCount(0);
  await expect(start).toBeDisabled();
  await expect(page.locator(".ss-source", { hasText: "app/main" })).toContainText("fix-login");

  // notes first, though api/main is above it and so is primary.
  await page.getByRole("checkbox", { name: /notes/ }).check();
  await expect(start).toBeEnabled();
  await page.getByRole("checkbox", { name: /api\/main/ }).check();
  await expect(page.getByText("Relative paths start in api/main.")).toBeVisible();
  await start.click();
  await expect(page).toHaveURL(/\/repos\/sessions\/repos-[0-9a-f]+$/);
  const id = page.url().split("/").pop();

  await page.goto("/repos/sessions");
  await expect(page.locator(`[data-session="${id}"]`)).toContainText("api/main, notes");
  const res = await request.post("/chakra.web.v1.HostService/ListSessions", { data: {} });
  const mine = (await res.json()).sessions.find((s: any) => s.sessionId === id);
  expect(mine.sources.map((s: any) => s.id)).toEqual(["/w/api/main", "/w/notes"]);
});

test("the folders fit a phone", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 800 });
  await page.goto("/repos/sessions?layout=mobile");
  for (const box of await page.getByRole("checkbox").all()) await expect(box).toBeInViewport({ ratio: 1 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
});

// The stub's turns end at once, so the test marks the session as running in
// the server's own answer.
test("a folder says which session works in it now", async ({ page, request }) => {
  const call = async (method: string, data: object) => (await request.post(`/chakra.web.v1.HostService/${method}`, { data })).json();
  const { sessionId } = await call("CreateSession", { product: "repos", sourceIds: ["/w/notes"] });
  let busy = false;
  await page.route(/HostService\/ListSessions$/, async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    if (busy) Object.assign(body.sessions.find((s: any) => s.sessionId === sessionId), { title: "Tidy the notes", status: "SESSION_STATUS_RUNNING" });
    await route.fulfill({ response: res, json: body });
  });
  await page.goto("/repos/sessions");
  const notes = page.locator(".ss-source", { hasText: "/w/notes" });
  await expect(page.locator(`[data-session="${sessionId}"]`)).toBeVisible();
  await expect(notes).not.toContainText("In use now");
  busy = true;
  await expect(notes).toContainText("In use now by Tidy the notes", { timeout: 10_000 });
  await expect(page.locator(".ss-source", { hasText: "api/main" })).not.toContainText("In use now");
});
