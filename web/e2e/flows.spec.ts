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

test("create a project, rename it, then delete it", async ({ page }) => {
  const slug = `temp-${Date.now().toString(36)}`;
  await page.goto(`${P}/projects`);
  await expect(page.getByTestId("projects-list")).toContainText("acme-billing");
  await page.getByLabel("Name", { exact: true }).fill("Temp Co");
  await page.getByTestId("project-slug").fill(slug);
  await page.getByTestId("create-project").click();
  // The first key is shown once, with its plaintext.
  await expect(page.getByTestId("first-key")).toContainText("hk_live_");
  await page.getByRole("button", { name: "Done" }).click();
  const row = page.getByTestId("project-row").filter({ hasText: slug });
  await expect(row).toBeVisible();
  await row.getByLabel(`Name for ${slug}`).fill("Temp Company");
  await row.getByRole("button", { name: "Save name" }).click();
  await expect(page.getByText("Project renamed")).toBeVisible();
  await row.getByTestId("delete-project").click();
  // ui.md 2.7: deleting a project requires typing its (renamed) name.
  await expect(page.getByTestId("delete-project-dialog")).toBeVisible();
  await expect(page.getByTestId("delete-project-submit")).toBeDisabled();
  await page.getByTestId("delete-project-confirm").fill("Temp Company");
  await expect(page.getByTestId("delete-project-submit")).toBeEnabled();
  await page.getByTestId("delete-project-submit").click();
  await expect(page.getByTestId("projects-list")).not.toContainText(slug);
});

test("an invalid domain is refused before the API call", async ({ page }) => {
  await page.goto(`${P}/setup`);
  await page.getByTestId("domain-input").fill("https://example.com/path");
  await page.getByTestId("add-domain").click();
  await expect(page.getByRole("alert")).toContainText("without https://");
});
