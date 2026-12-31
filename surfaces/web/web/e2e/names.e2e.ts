import { expect, test } from "@playwright/test";

const rpc = "/chakra.web.v1.HostService/";

// A desktop page and a phone are on one session, each in its own browser.
test("a desktop page and a phone see who sent, approved and changed something", async ({ browser, page, request }) => {
  const { sessionId } = await (await request.post(rpc + "CreateSession", { data: { profile: "element" } })).json();
  await page.goto(`/chat/sessions/${sessionId}`);
  const context = await browser.newContext({ viewport: { width: 390, height: 700 } });
  const phone = await context.newPage();
  await phone.goto(`/chat/sessions/${sessionId}?layout=mobile`);
  await expect(phone.getByPlaceholder(/Message the agent/)).toBeVisible();

  await page.getByPlaceholder(/Message the agent/).fill("go");
  await page.keyboard.press("Enter");
  await expect(phone.locator(".line.user", { hasText: "go" })).toHaveAttribute("data-from", "from browser");
  await phone.getByRole("button", { name: "Approve" }).click();
  const answer = page.locator(".line.system", { hasText: "approved on phone: " });
  await expect(answer).toBeVisible();
  await expect(page.getByRole("log").getByText("The answer is 42.")).toBeVisible();

  await expect(page.locator("[data-slot=status]")).toContainText("approvals ask");
  await phone.getByPlaceholder(/Message the agent/).fill("/approve allow");
  await phone.keyboard.press("Enter");
  await expect(page.locator(".line.system", { hasText: "approval mode: allow (from phone)" })).toBeVisible();
  await expect(page.locator("[data-slot=status]")).toContainText("approvals allow");
  await expect(phone.locator(".line.system", { hasText: "approval mode: allow" })).toHaveCount(1);

  // A reload still knows which messages are this browser's own.
  await page.reload();
  await expect(answer).toBeVisible();
  await expect(page.locator(".line.user", { hasText: "go" })).toBeVisible();
  await expect(page.locator(".line.user", { hasText: "go" })).not.toHaveAttribute("data-from");
  await context.close();
});
