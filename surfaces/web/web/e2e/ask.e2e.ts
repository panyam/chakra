import { expect, test } from "@playwright/test";

// An ask can show a whole patch. It scrolls, so its buttons stay in the panel.
for (const [name, query, size] of [
  ["desktop", "", { width: 1200, height: 800 }],
  ["phone", "?layout=mobile", { width: 390, height: 700 }],
] as const) {
  test(`a long ask keeps its buttons in reach on a ${name}`, async ({ page, request }) => {
    const res = await request.post("/chakra.web.v1.HostService/CreateSession", { data: { product: "element" } });
    const { sessionId } = await res.json();
    await page.setViewportSize(size);
    await page.goto(`/chat/sessions/${sessionId}${query}`);
    await page.getByPlaceholder(/Message the agent/).fill("go");
    await page.keyboard.press("Enter");
    const message = page.locator(".ask-msg");
    await expect(message).toBeVisible();
    await message.evaluate((el) => (el.textContent = Array.from({ length: 80 }, (_, i) => `+ line ${i}`).join("\n")));
    await page.getByRole("button", { name: "Decline" }).click({ trial: true, timeout: 3000 });
    await message.evaluate((el) => el.scrollTo(0, el.scrollHeight));
    expect(await message.evaluate((el) => el.scrollTop)).toBeGreaterThan(0);
    await page.getByRole("button", { name: "Approve" }).click({ timeout: 3000 });
    await expect(page.getByRole("log").getByText("The answer is 42.")).toBeVisible();
  });
}
