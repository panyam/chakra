import { expect, test, type APIRequestContext, type Page } from "@playwright/test";

// The Sessions panel shows the server's list (#722). Each test makes its own
// sessions, since the checks share one server.

const call = async (request: APIRequestContext, method: string, data: object) => {
  const res = await request.post(`/chakra.web.v1.HostService/${method}`, { data });
  expect(res.ok(), await res.text()).toBe(true);
  return res.json();
};

const makeSession = async (request: APIRequestContext, title: string, profile = "") => {
  const { sessionId } = await call(request, "CreateSession", { profile });
  await call(request, "UpdateSession", { sessionId, session: { title }, updateMask: "title" });
  return sessionId as string;
};

const openList = async (page: Page) => {
  await page.goto("/");
  await page.locator(".dv-tab", { hasText: "Sessions" }).click();
};
const row = (page: Page, id: string) => page.locator(`[data-session="${id}"]`);

test("a rename in one browser shows in another", async ({ page, browser, request }) => {
  const id = await makeSession(request, "Before");
  const other = await (await browser.newContext()).newPage();
  await openList(page);
  await openList(other);
  await expect(row(other, id)).toContainText("Before");

  await row(page, id).getByRole("button", { name: "Rename" }).click();
  await page.getByLabel("Session title").fill("After");
  await page.keyboard.press("Enter");

  await expect(row(page, id)).toContainText("After");
  await expect(row(other, id)).toContainText("After", { timeout: 10_000 });
  await other.context().close();
});

test("a refresh leaves a half-typed title alone", async ({ page, request }) => {
  const id = await makeSession(request, "Before");
  await openList(page);
  await row(page, id).getByRole("button", { name: "Rename" }).click();
  await page.getByLabel("Session title").fill("half-ty");
  await call(request, "UpdateSession", { sessionId: id, session: { title: "Changed elsewhere" }, updateMask: "title" });
  await page.waitForResponse(async (r) => r.url().endsWith("/ListSessions") && (await r.text()).includes("Changed elsewhere"));
  await page.keyboard.type("ped");
  await expect(page.getByLabel("Session title")).toHaveValue("half-typed");
});

test("the list has the server's titles and status, and says who waits for approval", async ({ page, request }) => {
  const id = await makeSession(request, "Look it up", "element");
  // Submit answers when the turn ends, and this turn waits for the approval.
  void request.post("/chakra.web.v1.HostService/Submit", { data: { sessionId: id, input: "go" } }).catch(() => {});
  await openList(page);
  await expect(row(page, id)).toContainText("waiting for an answer", { timeout: 10_000 });
  await expect(row(page, id)).toContainText("Look it up");

  const { sessions } = await call(request, "ListSessions", {});
  for (const s of sessions.filter((x: any) => x.title)) await expect(row(page, s.sessionId)).toContainText(s.title);
});

test("a session starts without a provider, and deleting it takes two clicks", async ({ page, request }) => {
  await openList(page);
  await expect(page.getByText("Providers", { exact: true })).toHaveCount(0);
  await expect(row(page, "default")).toContainText("showing");
  await Promise.all([page.waitForEvent("load"), page.getByRole("button", { name: "New session" }).click()]);

  await page.locator(".dv-tab", { hasText: "Sessions" }).click();
  const mine = page.locator(".ss-active");
  await expect(mine).toContainText("showing");
  const id = (await mine.getAttribute("data-session")) ?? "";
  expect(id).not.toBe("default");

  await mine.getByRole("button", { name: "Delete" }).click();
  await mine.getByRole("button", { name: "Keep" }).click();
  await expect(mine.getByRole("button", { name: "Rename" })).toBeVisible();
  await mine.getByRole("button", { name: "Delete" }).click();
  await Promise.all([page.waitForEvent("load"), mine.getByRole("button", { name: "Delete for good" }).click()]);

  const { sessions } = await call(request, "ListSessions", {});
  expect(sessions.map((s: any) => s.sessionId)).not.toContain(id);
  await page.locator(".dv-tab", { hasText: "Sessions" }).click();
  await expect(row(page, id)).toHaveCount(0);
});

test("the phone layout has the same list", async ({ page, request }) => {
  const id = await makeSession(request, "On the phone");
  await page.setViewportSize({ width: 390, height: 800 });
  await page.goto("/?layout=mobile");
  await page.getByRole("button", { name: "More" }).click();
  await page.getByRole("button", { name: "Sessions" }).click();
  await expect(row(page, id)).toContainText("On the phone");
  await expect(row(page, id).getByRole("button", { name: "Delete" })).toBeInViewport({ ratio: 1 });
  const box = await row(page, id).boundingBox();
  expect(box!.x + box!.width).toBeLessThanOrEqual(390);
});
