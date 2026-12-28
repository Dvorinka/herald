import { expect, test } from "@playwright/test";

const project = "/p/acme-billing";

test("alert thresholds send only changed fields and survive reload", async ({ page }) => {
  await page.goto(`${project}/settings?tab=alerts`);
  const rate = page.getByLabel("Bounce rate (%)");
  await expect(rate).toHaveValue("2");
  await rate.fill("0");
  const save = page.getByRole("button", { name: "Save alerts" });
  await expect(save).toBeDisabled();
  await rate.fill("3.5");
  const patch = page.waitForRequest((req) => req.method() === "PATCH" && req.url().endsWith("/settings/alert-thresholds"));
  await save.click();
  expect((await patch).postDataJSON()).toEqual({ bounce_rate: 0.035 });
  await expect(page.getByText("Alerts updated")).toBeVisible();
  await page.reload();
  await expect(rate).toHaveValue("3.5");
  await rate.fill("2");
  await save.click();
  await expect(page.getByText("Alerts updated")).toBeVisible();
});

test("mobile audit deep link, sender controls and costs stay in view", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  for (const [path, ready] of [["overview", "volume"], ["settings?tab=audit", "audit-table"], ["sms/senders", "sms-senders-table"], ["costs", "costs-providers"]] as const) {
    await page.goto(`${project}/${path}`);
    await expect(page.getByTestId(ready)).toBeVisible();
    if (path.startsWith("settings")) await expect(page.getByRole("tab", { selected: true })).toBeInViewport({ ratio: 0.95 });
    if (path === "costs") {
      const rate = page.getByTestId("costs-rate-ses");
      await rate.scrollIntoViewIfNeeded();
      await expect(rate).toBeInViewport({ ratio: 0.95 });
    }
    if (path.startsWith("sms")) await expect(page.getByTestId("sms-sender-row").first().getByRole("button").last()).toBeInViewport();
    expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
  }
});
