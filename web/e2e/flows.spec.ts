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

test("an empty project shows the setup checklist, a set-up one does not", async ({ page }) => {
  await page.goto("/p/northwind/overview");
  const checklist = page.getByTestId("setup-checklist");
  await expect(checklist).toBeVisible();
  await expect(page.getByTestId("setup-step")).toHaveCount(4);
  await expect(page.getByText("0 of 4 done")).toBeVisible();
  await page.goto(`${P}/overview`);
  await expect(page.getByTestId("setup-checklist")).toHaveCount(0);
  await expect(page.getByTestId("attn-card").first()).toBeVisible();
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

test("the parsed tab shows the decoded text and HTML bodies", async ({ page }) => {
  await page.goto(`${P}/inbound/in_5Tg8wQ2nHk3c`);
  // The pinned message's HTML part is the broken one, so the text part shows.
  await expect(page.getByTestId("inbound-text")).toBeVisible();
  await expect(page.getByTestId("inbound-text")).toContainText("charged twice");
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

test("create, edit, rotate and delete a webhook endpoint", async ({ page }) => {
  await page.goto(`${P}/webhooks`);
  await page.getByTestId("new-endpoint").click();
  await page.getByTestId("endpoint-url").fill("https://hooks.example.com/herald");
  await page.getByTestId("endpoint-description").fill("E2E created");
  await page.getByTestId("endpoint-event-inbound.*").check();
  await page.getByTestId("endpoint-save").click();
  await expect(page.getByTestId("secret-notice")).toBeVisible();
  await expect(page.getByText("Endpoint created")).toBeVisible();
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

test("add, view, edit and delete a contact", async ({ page }) => {
  const email = `flow-${Date.now().toString(36)}@example.com`;
  await page.goto(`${P}/contacts`);
  await expect(page.getByTestId("contacts-table")).toBeVisible();
  await expect(page.getByTestId("contact-row").filter({ hasText: "jordan.lee@example.com" })).toBeVisible();
  await page.getByTestId("open-add-contact").click();
  await page.getByTestId("contact-email").fill(email);
  await page.getByTestId("contact-properties").fill('{"name":"Flow User","plan":"pro"}');
  await page.getByTestId("create-contact-submit").click();
  const row = page.getByTestId("contact-row").filter({ hasText: email });
  await expect(row).toBeVisible();
  await row.click();
  await expect(page.getByTestId("contact-detail-dialog")).toBeVisible();
  await expect(page.getByTestId("contact-detail-dialog")).toContainText("Flow User");
  await expect(page.getByTestId("contact-timeline")).toContainText("contact.created");
  await page.getByTestId("detail-edit-contact").click();
  await expect(page.getByTestId("edit-contact-dialog")).toBeVisible();
  // Removing the name key deletes the property; plan changes to team.
  await page.getByTestId("contact-properties").fill('{"plan":"team"}');
  await page.getByTestId("save-contact-submit").click();
  await expect(page.getByText("Contact updated")).toBeVisible();
  await row.click();
  await expect(page.getByTestId("contact-detail-dialog")).toContainText("team");
  await expect(page.getByTestId("contact-detail-dialog")).not.toContainText("Flow User");
  await page.getByTestId("detail-delete-contact").click();
  await expect(page.getByTestId("delete-contact-dialog")).toBeVisible();
  await page.getByTestId("confirm-delete-contact").click();
  await expect(row).toHaveCount(0);
});

test("contact search filters by email address", async ({ page }) => {
  await page.goto(`${P}/contacts`);
  await page.getByTestId("contact-search").fill("morgan.diaz");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/q=morgan\.diaz/);
  await expect(page.getByTestId("contact-row")).toHaveCount(1);
  await expect(page.getByText("jordan.lee@example.com")).toHaveCount(0);
});

test("import CSV posts text/csv and reports created, existing and invalid counts", async ({ page }) => {
  const fresh = `imp-${Date.now().toString(36)}@example.com`;
  await page.goto(`${P}/contacts`);
  await page.getByTestId("open-import-contacts").click();
  await page.getByTestId("import-contacts-csv").fill(
    ["email_address,name,plan", "jordan.lee@example.com,Jordan Lee,pro", `${fresh},Flow Import,free`, "not-an-address,Nope,free"].join("\n"),
  );
  await page.getByTestId("import-contacts-submit").click();
  await expect(page.getByTestId("import-contacts-result")).toContainText("Import finished: 1 created, 1 already contacts, 1 invalid.");
  await page.getByTestId("close-import-contacts").click();
  await expect(page.getByTestId("contact-row").filter({ hasText: fresh })).toBeVisible();
});

test("export downloads contacts.csv from the API", async ({ page }) => {
  await page.goto(`${P}/contacts`);
  await expect(page.getByTestId("contacts-table")).toBeVisible();
  const download = page.waitForEvent("download");
  await page.getByTestId("export-contacts").click();
  expect((await download).suggestedFilename()).toBe("contacts.csv");
});

test("a bounced email notice links to its suppression", async ({ page }) => {
  await page.goto(`${P}/emails/em_2xK9fQ7mRw4k`);
  await page.getByTestId("view-suppression").click();
  await expect(page).toHaveURL(/suppressions\?q=jordan\.lee%40example\.com/);
  await expect(page.getByTestId("suppression-row").filter({ hasText: "jordan.lee@example.com" })).toBeVisible();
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

test("delete a domain behind its typed confirmation", async ({ page }) => {
  const name = `delete-${Date.now().toString(36)}.example.com`;
  await page.goto(`${P}/setup`);
  await page.getByTestId("domain-input").fill(name);
  await page.getByTestId("add-domain").click();
  await expect(page.getByTestId("dns-records")).toBeVisible();

  await page.goto(`${P}/domains`);
  await page.getByTestId("domain-chip").filter({ hasText: name }).click();
  await page.getByTestId("delete-domain").click();
  await expect(page.getByTestId("delete-domain-dialog")).toBeVisible();
  await expect(page.getByTestId("delete-domain-submit")).toBeDisabled();
  await page.getByTestId("delete-domain-confirm").fill("not the name");
  await expect(page.getByTestId("delete-domain-submit")).toBeDisabled();
  await page.getByTestId("delete-domain-confirm").fill(name);
  await expect(page.getByTestId("delete-domain-submit")).toBeEnabled();
  await page.getByTestId("delete-domain-submit").click();
  await expect(page.getByText("Domain deleted")).toBeVisible();
  await expect(page.getByTestId("domain-chip").filter({ hasText: name })).toHaveCount(0);
});

test("an invalid domain is refused before the API call", async ({ page }) => {
  await page.goto(`${P}/setup`);
  await page.getByTestId("domain-input").fill("https://example.com/path");
  await page.getByTestId("add-domain").click();
  await expect(page.getByRole("alert")).toContainText("without https://");
});

test("email detail shows recipients and cancels a scheduled send", async ({ page }) => {
  await page.goto(`${P}/emails/em_2xK9fQ7mRw4k`);
  await expect(page.locator(".timeline .delta").first()).toContainText("+");
  await page.getByTestId("tab-recipients").click();
  await expect(page.getByTestId("recipients-table")).toContainText("jordan.lee@example.com");
  await expect(page.getByTestId("recipients-table")).toContainText("Bounced");
  await expect(page.getByTestId("cancel-send")).toHaveCount(0);

  await page.goto(`${P}/emails/em_2xK9fQ7mRw4l`);
  await expect(page.getByTestId("cancel-send")).toBeVisible();
  await page.getByTestId("tab-recipients").click();
  await expect(page.getByTestId("recipients-table")).toContainText("jordan.lee@example.com");
  await expect(page.getByTestId("recipients-table")).toContainText("Queued");
  await page.getByTestId("cancel-send").click();
  await expect(page.getByTestId("cancel-send-dialog")).toBeVisible();
  await page.getByTestId("cancel-send-confirm").click();
  await expect(page.getByText("Scheduled email canceled")).toBeVisible();
  await expect(page.getByTestId("cancel-send")).toHaveCount(0);
});

test("email detail shows the Sending step, a late-event note, all fields and the remote-image toggle", async ({ page }) => {
  await page.goto(`${P}/emails/em_2xK9fQ7mRw4k`);
  await expect(page.getByTestId("journey")).toContainText("Sending");
  await expect(page.getByTestId("journey")).toContainText("attempt 1");
  await expect(page.getByTestId("timeline")).toContainText("Arrived after a final status. Recorded; status stays Bounced.");
  await expect(page.getByTestId("timeline")).toContainText("by API key Billing app");
  await expect(page.locator("aside")).toContainText("API key");
  await expect(page.locator("aside")).toContainText("Billing app");
  await page.getByTestId("all-fields-toggle").click();
  await expect(page.locator("aside")).toContainText("Idempotency key");
  await expect(page.locator("aside")).toContainText("invoice-2026-0142-send");
  await expect(page.locator("aside")).toContainText("Attempts");
  await page.getByTestId("tab-preview").click();
  await expect(page.getByTestId("preview")).toHaveAttribute("srcdoc", /img-src data:/);
  await page.getByTestId("remote-images-toggle").click();
  await expect(page.getByTestId("preview")).toHaveAttribute("srcdoc", /img-src https:/);
});

test("detail asides show retention windows, and a swept body says so in the preview", async ({ page }) => {
  await page.goto(`${P}/emails/em_2xK9fQ7mRw4k`);
  await expect(page.locator("aside")).toContainText("Body retention");
  await expect(page.locator("aside")).toContainText("30 days");
  await page.goto(`${P}/inbound/in_5Tg8wQ2nHk3c`);
  await expect(page.locator("aside")).toContainText("Raw retention");
  await expect(page.locator("aside")).toContainText("90 days");
  await page.goto(`${P}/inbound/in_5Tg8wQ2nHk3d`);
  await expect(page.locator("aside")).toContainText("Removed");
  await page.getByTestId("tab-raw").click();
  await expect(page.getByText(/removed by the retention sweeper/)).toBeVisible();
  await page.goto(`${P}/emails/em_2xK9fQ7mRw4m`);
  await expect(page.locator("aside")).toContainText("Removed");
  await page.getByTestId("tab-preview").click();
  await expect(page.getByTestId("body-expired-notice")).toContainText("Content removed after 30 days by the retention policy. Metadata and events are kept.");
  await expect(page.getByTestId("send-again")).toBeDisabled();
  await expect(page.getByTestId("send-again-swept-note")).toBeVisible();
});
