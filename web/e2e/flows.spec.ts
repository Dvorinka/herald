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

test("emails filter by query tokens", async ({ page }) => {
  await page.goto(`${P}/emails`);
  await page.getByTestId("email-search").fill("domain:absent.example");
  await page.getByTestId("email-search").press("Enter");
  await expect(page.getByText(/at domain “absent.example”/)).toBeVisible();
  await expect(page.getByTestId("query-chip").filter({ hasText: "domain" })).toBeVisible();
  await page.getByTestId("email-search").fill("domain:MAIL.ACME.TEST");
  await page.getByTestId("email-search").press("Enter");
  await expect(page.getByTestId("emails-table")).toBeVisible();
  await page.getByTestId("email-search").fill("from:billing@mail.acme.tes");
  await page.getByTestId("email-search").press("Enter");
  await expect(page.getByText(/from “billing@mail.acme.tes”/)).toBeVisible();
  await page.getByTestId("email-search").fill("from:BILLING@MAIL.ACME.TEST");
  await page.getByTestId("email-search").press("Enter");
  await expect(page.getByTestId("emails-table")).toBeVisible();
  await page.getByTestId("email-search").fill("provider:ses subject:invoice");
  await page.getByTestId("email-search").press("Enter");
  await expect(page.getByTestId("query-chip").filter({ hasText: "provider" })).toBeVisible();
  await expect(page.getByTestId("emails-table")).toBeVisible();
  await page.getByLabel("Remove filter provider:ses").click();
  await expect(page.getByLabel("Remove filter provider:ses")).toHaveCount(0);
});

test("inbound filters by query tokens", async ({ page }) => {
  await page.goto(`${P}/inbound`);
  await page.getByTestId("inbound-search").fill("from:morgan.diaz@example.net");
  await page.getByTestId("inbound-search").press("Enter");
  await expect(page.getByTestId("inbound-table")).toBeVisible();
  await expect(page.getByText("Re: Invoice INV-2026-0139")).toBeVisible();
  await page.getByTestId("inbound-search").fill("to:absent@in.acme.test");
  await page.getByTestId("inbound-search").press("Enter");
  await expect(page.getByText(/to “absent@in.acme.test”/)).toBeVisible();
  await page.getByTestId("inbound-search").fill("to:billing@in.acme.test");
  await page.getByTestId("inbound-search").press("Enter");
  await expect(page.getByText("Re: Invoice INV-2026-0139")).toBeVisible();
  await page.getByTestId("inbound-search").fill("subject:invoice morgan");
  await page.getByTestId("inbound-search").press("Enter");
  await expect(page.getByTestId("query-chip").filter({ hasText: "subject" })).toBeVisible();
  await expect(page.getByText("Re: Invoice INV-2026-0139")).toBeVisible();
});

test("status facets show counts that respect the other filters", async ({ page }) => {
  await page.goto(`${P}/emails`);
  await expect(page.getByTestId("facet-all").locator(".n")).toContainText(/\d+/);
  await expect(page.getByTestId("facet-in_flight").locator(".n")).toContainText(/\d+/);
  await page.getByTestId("facet-in_flight").click();
  await expect(page.getByText("Scheduled maintenance notice")).toBeVisible();
  await page.goto(`${P}/emails`);
  await page.getByTestId("email-search").fill("domain:absent.example");
  await page.getByTestId("email-search").press("Enter");
  await expect(page.getByTestId("facet-all").locator(".n")).toHaveText("0");
  await expect(page.getByTestId("facet-delivered").locator(".n")).toHaveText("0");
  await expect(page.getByTestId("facet-in_flight").locator(".n")).toHaveText("0");
  await page.goto(`${P}/inbound`);
  await expect(page.getByTestId("facet-all").locator(".n")).toContainText(/\d+/);
  await expect(page.getByTestId("facet-received").locator(".n")).toContainText(/[1-9]\d*/);
  await page.getByTestId("facet-received").click();
  await expect(page.getByText("Just landed, not parsed yet")).toBeVisible();
  await page.goto(`${P}/inbound`);
  await page.getByTestId("inbound-search").fill("from:absent@example.net");
  await page.getByTestId("inbound-search").press("Enter");
  await expect(page.getByTestId("facet-all").locator(".n")).toHaveText("0");
  await expect(page.getByTestId("facet-failed").locator(".n")).toHaveText("0");
  await expect(page.getByTestId("facet-received").locator(".n")).toHaveText("0");
});

test("the palette opens a token search on the emails list", async ({ page }) => {
  await page.goto(`${P}/overview`);
  await page.keyboard.press("Control+k");
  await expect(page.getByPlaceholder("Search emails, open an id, or type a command")).toBeFocused();
  await page.keyboard.type("status:bounced");
  await expect(page.getByText(/Emails matching/)).toBeVisible();
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(`${P}/emails?status=bounced`);
  await expect(page.getByTestId("query-chip").filter({ hasText: "status" })).toBeVisible();
});

test("an invalid domain is refused before the API call", async ({ page }) => {
  await page.goto(`${P}/setup`);
  await page.getByTestId("domain-input").fill("https://example.com/path");
  await page.getByTestId("add-domain").click();
  await expect(page.getByRole("alert")).toContainText("without https://");
});
