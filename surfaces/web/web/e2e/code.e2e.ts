import { expect, test } from "@playwright/test";

// The coding agent is a product beside chat, with its own list and its own
// page per session (#178, #728).
test("the home page leads to each product's sessions", async ({ page }) => {
  await page.goto("/");
  await expect(page.getByRole("link", { name: /^Chat/ })).toContainText(/\d+ sessions?/);
  await page.getByRole("link", { name: /^coding/ }).click();
  await expect(page).toHaveURL("/code/sessions");
  await expect(page.locator(".topbar-brand")).toHaveText("agentweb · coding");
});

test("a new coding session opens at its own URL, beside chat", async ({ page }) => {
  await page.goto("/code/");
  await expect(page).toHaveURL("/code/sessions");
  await page.getByRole("button", { name: "New session" }).click();
  await expect(page).toHaveURL(/\/code\/sessions\/coding-[0-9a-f]+$/);
  await expect(page.getByText(/model .*stub-coder/)).toBeVisible();
  const url = page.url();

  // The chat page shows the default session. The picker check may have
  // switched its connection, since both run against one server.
  await page.goto("/chat/sessions/default");
  await expect(page.getByText(/model (local|deepseek) \(/)).toBeVisible();
  await expect(page.getByText(/stub-coder/)).toHaveCount(0);

  // A coding session under chat's URL goes to its own.
  await page.goto(url.replace("/code/", "/chat/"));
  await expect(page).toHaveURL(url);
  await expect(page.getByText(/model .*stub-coder/)).toBeVisible();
});
