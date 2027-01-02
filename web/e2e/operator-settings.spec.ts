import { expect, test } from "@playwright/test";
import { chooseByValue } from "./custom-select";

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

test("instance settings preview, override, sync, and reset round-trip", async ({ page }) => {
  await page.goto(`${project}/settings?tab=instance`);
  await expect(page.getByTestId("instance-settings-tab")).toBeVisible();
  await page.getByTestId("instance-settings-filter").fill("HERALD_LOG_LEVEL");
  const row = page.getByTestId("instance-setting-log_level");
  await expect(row).toBeVisible();
  const select = row.getByLabel("HERALD_LOG_LEVEL");
  await chooseByValue(page, select, "debug");
  await row.getByRole("button", { name: "Preview" }).click();
  await expect(page.getByTestId("settings-preview")).toContainText("HERALD_LOG_LEVEL");
  await row.getByRole("button", { name: "Save" }).click();
  await expect(page.getByText("Instance setting saved")).toBeVisible();
  await expect(row).toContainText("App override");
  await page.reload();
  await page.getByTestId("instance-settings-filter").fill("HERALD_LOG_LEVEL");
  await expect(page.getByTestId("instance-setting-log_level")).toContainText("App override");
  await page.getByTestId("sync-env-btn").click();
  await expect(page.getByText("Managed ENV file synced")).toBeVisible();
  await page.getByTestId("instance-setting-log_level").getByRole("button", { name: "Reset" }).click();
  await expect(page.getByText("Override cleared")).toBeVisible();
});

test("security and appearance settings tabs stay within desktop and mobile viewports", async ({ page }) => {
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 844 });
    for (const [tab, testId] of [["security", "security-settings-tab"], ["appearance", "appearance-settings-tab"]] as const) {
      await page.goto(`${project}/settings?tab=${tab}`);
      await expect(page.getByTestId(testId)).toBeVisible();
      expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(1);
    }
  }
});
