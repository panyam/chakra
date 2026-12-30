import { expect, test, type APIRequestContext, type Page } from "@playwright/test";

// The session list sorts, searches and filters in the browser (#741). The
// checks share one server, so each one searches for its own sessions.

const call = async (request: APIRequestContext, method: string, data: object) => {
  const res = await request.post(`/chakra.web.v1.HostService/${method}`, { data });
  expect(res.ok(), await res.text()).toBe(true);
  return res.json();
};
const make = async (request: APIRequestContext, title: string, spec: object = {}) => {
  const { sessionId } = await call(request, "CreateSession", spec);
  await rename(request, sessionId, title);
  return sessionId as string;
};
const rename = (request: APIRequestContext, sessionId: string, title: string) =>
  call(request, "UpdateSession", { sessionId, session: { title }, updateMask: "title" });
const names = (page: Page) => page.locator("[data-session] .ss-name");
const search = (page: Page) => page.getByRole("searchbox", { name: "Search sessions" });
const header = (page: Page, name: string) => page.getByRole("columnheader", { name });

test("the last used session is first, and a header sorts and reverses", async ({ page, request }) => {
  for (const t of ["srt beta", "srt alpha", "srt gamma"]) await make(request, t);
  await page.goto("/chat/sessions");
  await search(page).fill("srt");
  await expect(names(page)).toHaveText(["srt gamma", "srt alpha", "srt beta"]);
  await expect(header(page, "Last used")).toHaveAttribute("aria-sort", "descending");

  await header(page, "Title").getByRole("button").click();
  await expect(names(page)).toHaveText(["srt alpha", "srt beta", "srt gamma"]);
  await expect(header(page, "Title")).toHaveAttribute("aria-sort", "ascending");
  await header(page, "Title").getByRole("button").click();
  await expect(names(page)).toHaveText(["srt gamma", "srt beta", "srt alpha"]);
});

test("the view is in the URL, so a reload and Back keep it", async ({ page, request }) => {
  await make(request, "url one");
  await make(request, "url two");
  await page.goto("/chat/sessions");
  await search(page).fill("url");
  await header(page, "Title").getByRole("button").click();
  await page.getByLabel("Status", { exact: true }).selectOption("idle");
  await expect(page).toHaveURL("/chat/sessions?sort=title&q=url&status=idle");

  await page.reload();
  await expect(search(page)).toHaveValue("url");
  await expect(names(page)).toHaveText(["url one", "url two"]);

  await names(page).first().click();
  await expect(page.getByPlaceholder(/Message the agent/)).toBeVisible();
  await page.goBack();
  await expect(page.getByLabel("Status", { exact: true })).toHaveValue("idle");
  await expect(names(page)).toHaveText(["url one", "url two"]);
});

test("a filter shows the sessions that wait, and Clear shows them all", async ({ page, request }) => {
  const waits = await make(request, "flt waits", { profile: "element" });
  await make(request, "flt idle");
  void request.post("/chakra.web.v1.HostService/Submit", { data: { sessionId: waits, input: "go" } }).catch(() => {});
  await page.goto("/chat/sessions?q=flt");
  await page.getByLabel("Status", { exact: true }).selectOption("waiting");
  await expect(names(page)).toHaveText(["flt waits"], { timeout: 10_000 });

  await search(page).fill("flt nothing like this");
  await expect(page.getByText("No session matches.")).toBeVisible();
  await page.getByRole("button", { name: "Clear" }).click();
  await expect(page).toHaveURL("/chat/sessions");
  await expect(names(page).filter({ hasText: "flt" })).toHaveCount(2);
});

test("a folder filter keeps the sessions that work there", async ({ page, request }) => {
  const { sessionId: both } = await call(request, "CreateSession", { profile: "repos", sourceIds: ["/w/api/main", "/w/notes"] });
  const { sessionId: notes } = await call(request, "CreateSession", { profile: "repos", sourceIds: ["/w/notes"] });
  await page.goto("/repos/sessions");
  await expect(page.locator(`[data-session="${notes}"]`)).toBeVisible();
  await page.getByLabel("Folder", { exact: true }).selectOption({ label: "api/main" });
  await expect(page.locator(`[data-session="${notes}"]`)).toHaveCount(0);
  await expect(page.locator(`[data-session="${both}"]`)).toBeVisible();
});

test("a half-typed title holds its row still, and the list catches up after it", async ({ page, request }) => {
  const [first, second] = [await make(request, "hld b"), await make(request, "hld c")];
  await page.goto("/chat/sessions?q=hld&sort=title");
  await expect(names(page)).toHaveText(["hld b", "hld c"]);
  await page.locator(`[data-session="${second}"]`).getByRole("button", { name: "Rename" }).click();
  const input = page.getByLabel("Session title");
  await input.fill("hld ");

  // Another client's rename would move the row above, and drop it from the search.
  await rename(request, first, "zzz");
  await rename(request, second, "other");
  await page.waitForResponse(async (r) => r.url().endsWith("/ListSessions") && (await r.text()).includes('"other"'));
  await page.keyboard.type("a");
  await expect(input).toHaveValue("hld a");
  await expect(page.locator(`[data-session="${first}"]`)).toBeVisible();

  await page.keyboard.press("Enter");
  await expect(names(page)).toHaveText(["hld a"]);
});

test("a phone has the same controls, with a menu to sort", async ({ page, request }) => {
  for (const t of ["phn alpha", "phn beta"]) await make(request, t);
  await page.setViewportSize({ width: 390, height: 800 });
  await page.goto("/chat/sessions?layout=mobile");
  await search(page).fill("phn");
  await expect(names(page)).toHaveText(["phn beta", "phn alpha"]);
  await page.getByLabel("Sort by", { exact: true }).selectOption({ label: "Title, A to Z" });
  await expect(names(page)).toHaveText(["phn alpha", "phn beta"]);
  await expect(page).toHaveURL("/chat/sessions?layout=mobile&sort=title&q=phn");
  await expect(header(page, "Title")).toBeHidden();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
});

test("a list that the browser keeps sorts by provider, and has no status or folder", async ({ page }) => {
  await page.route(/HostService\/ListSessions$/, (r) => r.fulfill({ status: 403, json: { code: "permission_denied", message: "private" } }));
  await page.addInitScript(() => {
    const own = (id: string, label: string, provider: string) => ({ id, label, provider, created: 1 });
    localStorage.setItem("agentweb-settings-v1", JSON.stringify({ token: "", providers: [], sessions: [own("1", "one", "zeta"), own("2", "two", "acme")] }));
  });
  await page.goto("/chat/sessions?status=waiting");
  await expect(names(page)).toHaveText(["one", "two"]);
  await expect(page.getByLabel("Status", { exact: true })).toHaveCount(0);
  await header(page, "Provider").getByRole("button").click();
  await expect(names(page)).toHaveText(["two", "one"]);
});
