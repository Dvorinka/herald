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

test("create, edit and delete a provider; an in-use provider refuses to delete", async ({ page }) => {
  const name = `E2E relay ${Date.now().toString(36)}`;
  await page.goto(`${P}/providers`);
  await expect(page.getByTestId("providers-table")).toContainText("Local relay");

  // The seeded SES provider is selected by mail.acme.test, so deleting it is refused.
  await page.getByTestId("delete-pv_7SesAcme01xY").click();
  await page.getByTestId("confirm-delete-provider").click();
  await expect(page.getByTestId("delete-provider-dialog").getByRole("alert")).toContainText("provider_in_use");
  await page.getByRole("button", { name: "Cancel" }).click();

  await page.getByTestId("open-create-provider").click();
  await page.getByTestId("provider-name").fill(name);
  await page.getByRole("button", { name: "SMTP", exact: true }).click();
  await page.getByTestId("provider-host").fill("relay-e2e.example.net");
  await page.getByTestId("provider-port").fill("2525");
  await page.getByTestId("provider-username").fill("e2e-user");
  await page.getByTestId("provider-password").fill("e2e-secret");
  await page.getByTestId("create-provider-submit").click();
  const row = page.getByTestId("provider-row").filter({ hasText: name });
  await expect(row).toContainText("relay-e2e.example.net:2525 (starttls)");
  await expect(row).toContainText("Set");

  await row.getByRole("button", { name: "Edit" }).click();
  await page.getByTestId("provider-host").fill("relay-e2e2.example.net");
  await page.getByTestId("save-provider-submit").click();
  await expect(row).toContainText("relay-e2e2.example.net:2525");

  await row.getByRole("button", { name: "Delete" }).click();
  await page.getByTestId("confirm-delete-provider").click();
  await expect(page.getByTestId("provider-row").filter({ hasText: name })).toHaveCount(0);
});

test("test a provider connection from its row", async ({ page }) => {
  await page.goto(`${P}/providers`);
  const row = page.getByTestId("provider-row").filter({ hasText: "Local relay" });
  await page.getByTestId("test-connection-pv_3SmtpRelay9Qw").click();
  await expect(page.getByText("Connection succeeded")).toBeVisible();
  await expect(row).toBeVisible();
});

test("a failed provider connection test reports the failure detail", async ({ page }) => {
  const name = `E2E unreachable ${Date.now().toString(36)}`;
  await page.goto(`${P}/providers`);
  await page.getByTestId("open-create-provider").click();
  await page.getByTestId("provider-name").fill(name);
  await page.getByRole("button", { name: "SMTP", exact: true }).click();
  await page.getByTestId("provider-host").fill("unreachable-e2e.example.net");
  await page.getByTestId("create-provider-submit").click();
  const row = page.getByTestId("provider-row").filter({ hasText: name });
  await expect(row).toBeVisible();
  // SAFETY: the row's own test button is the only match inside this row.
  await row.getByRole("button", { name: "Test" }).click();
  await expect(page.getByText("Connection failed")).toBeVisible();
  await expect(page.getByText(/connection refused/)).toBeVisible();

  await row.getByRole("button", { name: "Delete" }).click();
  await page.getByTestId("confirm-delete-provider").click();
  await expect(page.getByTestId("provider-row").filter({ hasText: name })).toHaveCount(0);
});

test("a domain selects and clears its provider row", async ({ page }) => {
  // acme.test is touched by no other test; mail.acme.test keeps its SES row so
  // the provider test above stays deterministic under fullyParallel mock sharing.
  await page.goto(`${P}/domains`);
  await page.getByTestId("domain-chip").getByText("acme.test", { exact: true }).click();
  await expect(page.getByTestId("domain-provider")).toContainText("Instance provider");
  await page.getByTestId("domain-provider-select").selectOption("pv_3SmtpRelay9Qw");
  await expect(page.getByTestId("domain-provider")).toContainText("Local relay");
  await page.getByTestId("domain-provider-select").selectOption("");
  await expect(page.getByTestId("domain-provider")).toContainText("Instance provider");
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

test("an invalid domain is refused before the API call", async ({ page }) => {
  await page.goto(`${P}/setup`);
  await page.getByTestId("domain-input").fill("https://example.com/path");
  await page.getByTestId("add-domain").click();
  await expect(page.getByRole("alert")).toContainText("without https://");
});
