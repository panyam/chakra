import { expect, test } from "@playwright/test";

const rpc = "/chakra.web.v1.HostService/";

// The turn waits for an approval, so it is still running when Stop is pressed.
for (const [name, query, size] of [
  ["desktop", "", { width: 1200, height: 800 }],
  ["phone", "?layout=mobile", { width: 390, height: 700 }],
] as const) {
  test(`Stop ends a turn that another client started, on a ${name}`, async ({ page, request }) => {
    const res = await request.post(rpc + "CreateSession", { data: { profile: "element" } });
    const { sessionId } = await res.json();
    await page.setViewportSize(size);
    await page.goto(`/chat/sessions/${sessionId}${query}`);
    await expect(page.getByPlaceholder(/Message the agent/)).toBeVisible();
    const stop = page.getByRole("button", { name: "Stop the turn" });
    await expect(stop).toHaveCount(0);

    const turn = request.post(rpc + "Submit", { data: { sessionId, input: "go" } }).catch(() => {});
    await expect(page.locator(".conv-ask-msg")).toBeVisible();
    await stop.click({ timeout: 3000 });
    await expect(page.getByText("turn cancelled").first()).toBeVisible();
    await expect(page.locator(".conv-ask-msg")).toHaveCount(0);
    await expect(stop).toHaveCount(0);
    await turn;
  });
}
