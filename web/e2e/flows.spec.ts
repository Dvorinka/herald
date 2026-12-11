import { expect, test } from "@playwright/test";

const P = "/p/acme-billing";

test("send a test email from the shell and open it", async ({ page }) => {
  await page.goto(`${P}/emails`);
  await page.getByRole("button", { name: "Send test email" }).first().click();
  const dialog = page.getByTestId("send-test");
  await expect(dialog).toBeVisible();
  await page.getByTestId("send-test-submit").click();
  await page.getByRole("button", { name: "Open" }).click();
  await expect(page).toHaveURL(/\/emails\/em_/);
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Test from herald");
});

test("the palette opens an id", async ({ page }) => {
  await page.goto(`${P}/overview`);
  await page.keyboard.press("Control+k");
  await expect(page.getByPlaceholder("Search emails, open an id, or type a command")).toBeFocused();
  await page.keyboard.type("in_5Tg8wQ2nHk3c");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(`${P}/inbound/in_5Tg8wQ2nHk3c`);
});

test("the raw message is byte-identical to what was stored", async ({ page }) => {
  await page.goto(`${P}/inbound/in_5Tg8wQ2nHk3c`);
  await page.getByTestId("tab-raw").click();
  await expect(page.getByTestId("byte-identical")).toBeVisible();
  await expect(page.locator(".raw .hl").first()).toContainText("Content-Type: text/html");
  const download = page.waitForEvent("download");
  await page.getByTestId("download-eml").click();
  expect((await download).suggestedFilename()).toBe("in_5Tg8wQ2nHk3c.eml");
});

test("reprocessing malformed bytes says it still fails", async ({ page }) => {
  await page.goto(`${P}/inbound/in_5Tg8wQ2nHk3c`);
  await page.getByTestId("reprocess").click();
  await expect(page.getByText("Reprocessed, still failing")).toBeVisible();
});

test("replaying a delivery to a failing endpoint reports the failure", async ({ page }) => {
  await page.goto(`${P}/webhooks`);
  await expect(page.getByTestId("fuse-notice")).toBeVisible();
  await page.getByTestId("replay").click();
  await expect(page.getByText("Replayed, still failing")).toBeVisible();
});

test("check DNS now refreshes the domain", async ({ page }) => {
  await page.goto(`${P}/domains`);
  await page.getByTestId("check-dns").click();
  await expect(page.getByText(/Checked (just now|\d+ s ago)/)).toBeVisible();
  await expect(page.getByRole("heading", { name: "SPF sender policy is missing" })).toBeVisible();
  await expect(page.getByTestId("provider-instructions")).toContainText("Easy DKIM");
});

test("setup: add a domain, watch DNS verify, send the first email", async ({ page }) => {
  test.setTimeout(90_000);
  const name = `mail-${Date.now().toString(36)}.example.com`;
  await page.goto(`${P}/setup`);
  await page.getByTestId("domain-input").fill(name);
  await page.getByTestId("add-domain").click();
  await expect(page.getByTestId("dns-records")).toBeVisible();
  await expect(page.getByTestId("provider-instructions")).toContainText("Amazon SES");
  await expect(page.getByTestId("continue")).toBeDisabled();
  await expect(async () => {
    await page.getByTestId("check-dns").click();
    await expect(page.getByTestId("continue")).toBeEnabled({ timeout: 2_000 });
  }).toPass({ timeout: 60_000, intervals: [3_000] });
  await page.getByTestId("continue").click();
  await page.getByTestId("send-test-email").click();
  await expect(page.getByRole("heading", { name: "Delivered. herald is ready." })).toBeVisible({ timeout: 15_000 });
});

test("templates: preview renders variables and test send queues the rendered email", async ({ page }) => {
  await page.goto(`${P}/templates`);
  await expect(page.getByTestId("template-editor")).toBeVisible();
  await page.getByTestId("var-invoice").fill("INV-2026-0142");
  await page.getByTestId("var-amount_due").fill("1,240.00 EUR");
  await page.getByTestId("var-due_date").fill("20 December 2026");
  await page.getByTestId("template-preview-btn").click();
  await expect(page.getByTestId("rendered-subject")).toHaveText("Your invoice INV-2026-0142 is ready");
  await page.getByTestId("template-test-open").click();
  await page.getByTestId("test-send-submit").click();
  await page.getByRole("button", { name: "Open" }).click();
  await expect(page).toHaveURL(/\/emails\/em_/);
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Your invoice INV-2026-0142 is ready");
});

test("templates: create a template and save a new version of it", async ({ page }) => {
  const name = `receipt-${Date.now().toString(36)}`;
  await page.goto(`${P}/templates`);
  await page.getByTestId("template-new-chip").click();
  await page.getByTestId("create-name").fill(name);
  await page.getByTestId("create-subject").fill("Thanks, {{name}}");
  await page.getByTestId("create-text").fill("Hi {{name}}, your receipt is ready.");
  await page.getByTestId("create-submit").click();
  // The redirected-to first template also matches /templates/tp_/, so wait
  // for the created template's own heading before editing.
  await expect(page.getByRole("heading", { name })).toBeVisible();
  await expect(page).toHaveURL(/\/templates\/tp_/);
  await expect(page.getByTestId("template-editor")).toBeVisible();
  await page.getByTestId("template-subject").fill("Thanks for your payment, {{name}}");
  await page.getByTestId("template-save").click();
  await expect(page.getByText("Saved version 2")).toBeVisible();
  await expect(page.getByTestId("version-row").first()).toContainText("v2");
});

test("templates: comparing versions shows the changed lines and identical versions", async ({ page }) => {
  await page.goto(`${P}/templates`);
  const compare = page.getByTestId("template-compare");
  await expect(compare).toBeVisible();
  await expect(page.getByTestId("compare-summary")).toContainText("Subject unchanged");
  await expect(compare).toContainText("+ Hello, your invoice");
  await expect(compare).toContainText("- Hi, your invoice");
  await page.getByTestId("compare-from").selectOption("2");
  await expect(page.getByTestId("compare-summary")).toContainText("v2 and v2 are identical.");
});

test("an invalid domain is refused before the API call", async ({ page }) => {
  await page.goto(`${P}/setup`);
  await page.getByTestId("domain-input").fill("https://example.com/path");
  await page.getByTestId("add-domain").click();
  await expect(page.getByRole("alert")).toContainText("without https://");
});
