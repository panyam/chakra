import { expect, test, type APIRequestContext, type Page } from "@playwright/test";

// A product's list page shows the server's sessions (#722), and each session has
// a page of its own (#728). Each test makes its own sessions, since the checks
// share one server.

const call = async (request: APIRequestContext, method: string, data: object) => {
  const res = await request.post(`/chakra.web.v1.HostService/${method}`, { data });
  expect(res.ok(), await res.text()).toBe(true);
  return res.json();
};

const makeSession = async (request: APIRequestContext, title: string, product = "") => {
  const { sessionId } = await call(request, "CreateSession", { product });
  await call(request, "UpdateSession", { sessionId, session: { title }, updateMask: "title" });
  return sessionId as string;
};

const openList = async (page: Page) => {
  await page.goto("/chat/sessions");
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
  for (const s of sessions.filter((x: any) => x.title && x.product !== "coding")) await expect(row(page, s.sessionId)).toContainText(s.title);
});

test("a session starts without a provider, and deleting it takes two clicks", async ({ page, request }) => {
  await openList(page);
  await expect(row(page, "default")).toBeVisible();
  await expect(page.getByText("Providers", { exact: true })).toHaveCount(0);
  await page.getByRole("button", { name: "New session" }).click();
  await expect(page).toHaveURL(/\/chat\/sessions\/[0-9a-f]+$/);
  const id = page.url().split("/").pop()!;
  await expect(page.getByPlaceholder(/Message the agent/)).toBeVisible();

  await page.getByRole("link", { name: /Sessions/ }).click();
  await expect(page).toHaveURL("/chat/sessions");
  const mine = row(page, id);
  await mine.getByRole("button", { name: "Delete" }).click();
  await mine.getByRole("button", { name: "Keep" }).click();
  await expect(mine.getByRole("button", { name: "Rename" })).toBeVisible();
  await mine.getByRole("button", { name: "Delete" }).click();
  await mine.getByRole("button", { name: "Delete for good" }).click();
  await expect(mine).toHaveCount(0);

  const { sessions } = await call(request, "ListSessions", {});
  expect(sessions.map((s: any) => s.sessionId)).not.toContain(id);
});

test("two tabs show two sessions, and a reload keeps each", async ({ context, request }) => {
  const ids = [await makeSession(request, "Left"), await makeSession(request, "Right")];
  const tabs = [await context.newPage(), await context.newPage()];
  for (const i of [0, 1]) {
    await tabs[i].goto(`/chat/sessions/${ids[i]}`);
    await tabs[i].getByPlaceholder(/Message the agent/).fill(`only in tab ${i}`);
    await tabs[i].keyboard.press("Enter");
    await expect(tabs[i].locator(".line.user", { hasText: `only in tab ${i}` })).toBeVisible();
  }
  for (const i of [0, 1]) {
    await tabs[i].reload();
    await expect(tabs[i].locator(".line.user", { hasText: `only in tab ${i}` })).toBeVisible();
    await expect(tabs[i].getByText(`only in tab ${1 - i}`)).toHaveCount(0);
    await expect(tabs[i]).toHaveTitle(`${["Left", "Right"][i]} · agentweb`);
  }
});

test("the way back says that another session waits", async ({ page, request }) => {
  const other = await makeSession(request, "Needs you", "element");
  void request.post("/chakra.web.v1.HostService/Submit", { data: { sessionId: other, input: "go" } }).catch(() => {});
  await page.goto("/chat/sessions/default");
  await expect(page.getByRole("link", { name: /Sessions \(\d+ waiting\)/ })).toBeVisible({ timeout: 10_000 });
});

test("a session that is gone says so and leads to the list", async ({ page }) => {
  await page.goto("/chat/sessions/00ff");
  await expect(page.getByText("This session is gone.")).toBeVisible();
  await page.getByRole("link", { name: "See the other sessions" }).click();
  await expect(page).toHaveURL("/chat/sessions");
});

test("a saved layout loses the Sessions panel and shows Usage", async ({ page }) => {
  await page.goto("/chat/sessions/default");
  await expect(page.locator(".dv-tab", { hasText: "Usage" })).toBeVisible();
  // The page saves its layout a moment after it draws the tabs.
  await expect.poll(() => page.evaluate(() => localStorage.getItem("agentweb-dock-layout"))).toContain('"Usage"');
  // The layout as the page saved it when it had a Sessions panel in place of
  // Memory, and called Usage Budget.
  await page.evaluate(() => {
    const key = "agentweb-dock-layout";
    const old = localStorage.getItem(key)!.replaceAll('"memory"', '"sessions"').replaceAll('"Memory"', '"Sessions"').replaceAll('"Usage"', '"Budget"');
    window.addEventListener("pagehide", () => localStorage.setItem(key, old));
  });
  await page.reload();
  await expect(page.locator(".dv-tab", { hasText: "Usage" })).toBeVisible();
  await expect(page.locator(".dv-tab", { hasText: "Sessions" })).toHaveCount(0);
  await expect(page.locator(".dv-tab", { hasText: "Budget" })).toHaveCount(0);
});

test("the phone layout has the same list, and links keep it", async ({ page, request }) => {
  const id = await makeSession(request, "On the phone");
  await page.setViewportSize({ width: 390, height: 800 });
  await page.goto("/chat/sessions?layout=mobile");
  await expect(row(page, id)).toContainText("On the phone");
  await expect(row(page, id).getByRole("button", { name: "Delete" })).toBeInViewport({ ratio: 1 });
  const box = await row(page, id).boundingBox();
  expect(box!.x + box!.width).toBeLessThanOrEqual(390);

  await row(page, id).getByRole("link").click();
  await expect(page).toHaveURL(`/chat/sessions/${id}?layout=mobile`);
  await expect(page.getByRole("button", { name: "More" })).toBeVisible();
  await page.getByRole("link", { name: /Sessions/ }).click();
  await expect(page).toHaveURL("/chat/sessions?layout=mobile");
});

test("a message from outside shows who sent it, starts a turn, and comes back after a reload", async ({ page, request }) => {
  const id = await makeSession(request, "Waiting for the build");
  await page.goto(`/chat/sessions/${id}`);
  await call(request, "MessageSession", { sessionId: id, fromName: "nightly build", text: "the build is green" });
  const line = page.getByRole("log").getByText("message from nightly build: the build is green");
  await expect(line).toBeVisible();
  // It started a turn, and the turn ended.
  await expect
    .poll(async () => (await call(request, "ListEvents", { sessionId: id })).frames.map((f: any) => f.kind))
    .toEqual(expect.arrayContaining(["session-message", "trigger-fired", "turn-done"]));
  await expect(page.getByRole("log").getByText("on it")).toBeVisible();
  await expect(page.getByText("from another surface")).toHaveCount(0);
  await page.reload();
  await expect(line).toBeVisible();
});
