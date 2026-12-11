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

test("add and remove a suppression", async ({ page }) => {
  const address = `flow-${Date.now().toString(36)}@example.com`;
  await page.goto(`${P}/suppressions`);
  await expect(page.getByTestId("suppressions-table")).toBeVisible();
  await page.getByTestId("open-add-suppression").click();
  await page.getByTestId("suppression-target").fill(address);
  await page.getByTestId("suppression-reason").fill("Playwright imported bounce");
  await page.getByTestId("create-suppression-submit").click();
  const row = page.getByTestId("suppression-row").filter({ hasText: address });
  await expect(row).toBeVisible();
  await row.getByRole("button", { name: "Remove" }).click();
  await expect(page.getByTestId("remove-suppression-dialog")).toBeVisible();
  await page.getByTestId("confirm-remove-suppression").click();
  await expect(row).toHaveCount(0);
});

test("import CSV previews add, skip and reject, then imports the new rows", async ({ page }) => {
  const fresh = `imp-${Date.now().toString(36)}@example.com`;
  await page.goto(`${P}/suppressions`);
  await page.getByTestId("open-import-suppression").click();
  await page.getByTestId("import-csv").fill(
    ["address,type,reason", "jordan.lee@example.com,bounce,already suppressed", `${fresh},manual,imported bounce`, "not-an-address,manual,broken row"].join("\n"),
  );
  await expect(page.getByTestId("import-preview")).toContainText("1 to add");
  await expect(page.getByTestId("import-preview")).toContainText("1 already suppressed");
  await expect(page.getByTestId("import-preview")).toContainText("1 to reject");
  await page.getByTestId("import-submit").click();
  await expect(page.getByTestId("import-result")).toContainText("Imported 1 new suppression");
  await page.getByTestId("close-import").click();
  await expect(page.getByTestId("suppression-row").filter({ hasText: fresh })).toBeVisible();
});

test("suppression search and type facets filter the list", async ({ page }) => {
  await page.goto(`${P}/suppressions`);
  await page.getByTestId("suppression-search").fill("casey");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/q=casey/);
  await expect(page.getByTestId("suppression-row")).toHaveCount(1);
  await expect(page.getByText("casey.nguyen@example.net")).toBeVisible();
  await expect(page.getByText("jordan.lee@example.com")).toHaveCount(0);
  await page.goto(`${P}/suppressions`);
  await page.getByTestId("filter-complaint").click();
  await expect(page).toHaveURL(/type=complaint/);
  await expect(page.getByTestId("suppression-row")).toHaveCount(1);
});

test("suppressions keyboard: J/K select, Enter opens remove, / focuses search", async ({ page }) => {
  await page.goto(`${P}/suppressions`);
  const table = page.getByTestId("suppressions-table");
  await expect(table).toBeVisible();
  const rows = table.locator("tbody tr");
  await expect(rows.first()).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("j");
  await expect(rows.nth(1)).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("k");
  await expect(rows.first()).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("/");
  await expect(page.getByTestId("suppression-search")).toBeFocused();
  await page.keyboard.press("Escape");
  await page.getByTestId("suppressions-table").locator("tbody").click({ position: { x: 10, y: 10 } });
  await page.keyboard.press("Enter");
  await expect(page.getByTestId("remove-suppression-dialog")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.getByTestId("remove-suppression-dialog")).toBeHidden();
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

test("an invalid domain is refused before the API call", async ({ page }) => {
  await page.goto(`${P}/setup`);
  await page.getByTestId("domain-input").fill("https://example.com/path");
  await page.getByTestId("add-domain").click();
  await expect(page.getByRole("alert")).toContainText("without https://");
});
