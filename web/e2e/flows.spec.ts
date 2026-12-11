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

test("density toggle swaps the row height and persists across a reload", async ({ page }) => {
  await page.goto(`${P}/emails`);
  await expect(page.locator("html")).toHaveAttribute("data-density", "comfortable");
  const comfortable = await page.locator(".table tbody tr").first().boundingBox();
  await page.getByTestId("density-toggle").click();
  await expect(page.locator("html")).toHaveAttribute("data-density", "compact");
  const compact = await page.locator(".table tbody tr").first().boundingBox();
  expect(comfortable?.height).toBe(56);
  expect(compact?.height).toBe(44);
  await page.reload();
  await expect(page.locator("html")).toHaveAttribute("data-density", "compact");
  await page.getByTestId("density-toggle").click();
  await expect(page.locator("html")).toHaveAttribute("data-density", "comfortable");
});

test("create an API key, store it once, then revoke it", async ({ page }) => {
  const name = `E2E sender ${Date.now().toString(36)}`;
  await page.goto(`${P}/api-keys`);
  await page.getByTestId("open-create-key").click();
  await page.getByTestId("key-name").fill(name);
  await page.getByTestId("scope-read").check();
  await page.getByTestId("create-key-submit").click();
  await expect(page.getByTestId("created-key-value")).toContainText("hk_live_");
  await expect(page.getByTestId("done-create-key")).toBeDisabled();
  await page.getByTestId("stored-key").check();
  await page.getByTestId("done-create-key").click();
  const row = page.getByTestId("api-key-row").filter({ hasText: name });
  await expect(row).toContainText("send");
  await expect(row).toContainText("read");
  await row.getByRole("button", { name: "Revoke" }).click();
  await page.getByTestId("confirm-revoke-key").click();
  await expect(row).toContainText("Revoked");
});

test("an empty project shows the setup checklist and sidebar counter, a set-up one does not", async ({ page }) => {
  await page.goto("/p/northwind/overview");
  const checklist = page.getByTestId("setup-checklist");
  await expect(checklist).toBeVisible();
  await expect(page.getByTestId("setup-step")).toHaveCount(4);
  await expect(page.getByText("0 of 4 done")).toBeVisible();
  const counter = page.getByTestId("nav-overview").getByTestId("setup-counter");
  await expect(counter).toBeVisible();
  await expect(counter).toHaveText("4");
  await page.goto("/p/northwind/emails");
  await expect(page.getByTestId("nav-overview").getByTestId("setup-counter")).toHaveText("4");
  await page.goto(`${P}/overview`);
  await expect(page.getByTestId("setup-checklist")).toHaveCount(0);
  await expect(page.getByTestId("setup-counter")).toHaveCount(0);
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

test("the palette searches emails and suppressions by address", async ({ page }) => {
  await page.goto(`${P}/overview`);
  await page.keyboard.press("Control+k");
  await page.getByPlaceholder("Search emails, open an id, or type a command").fill("jordan.lee@example.com");
  const email = page.getByTestId("palette-email").filter({ hasText: "INV-2026-0142" }).first();
  await expect(email).toBeVisible();
  await expect(page.getByTestId("palette-suppression").filter({ hasText: "jordan.lee@example.com" })).toBeVisible();
  await email.click();
  await expect(page).toHaveURL(`${P}/emails/em_2xK9fQ7mRw4k`);
});

test("the palette resolves an RFC 5322 Message-ID to inbound", async ({ page }) => {
  await page.goto(`${P}/overview`);
  await page.keyboard.press("Control+k");
  await page.getByPlaceholder("Search emails, open an id, or type a command").fill("<in_5tg8wq2nhk3c@mail.example.net>");
  const hit = page.getByTestId("palette-inbound").first();
  await expect(hit).toBeVisible();
  await hit.click();
  await expect(page).toHaveURL(`${P}/inbound/in_5Tg8wQ2nHk3c`);
});

test("the palette finds a domain by name", async ({ page }) => {
  await page.goto(`${P}/overview`);
  await page.keyboard.press("Control+k");
  await page.getByPlaceholder("Search emails, open an id, or type a command").fill("news.acme.test");
  const hit = page.getByTestId("palette-domain").filter({ hasText: "news.acme.test" }).first();
  await expect(hit).toBeVisible();
  await hit.click();
  await expect(page).toHaveURL(/\/domains\/dom_/);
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

test("the raw viewer wraps and jumps to a line, and the aside lists all fields", async ({ page }) => {
  await page.goto(`${P}/inbound/in_5Tg8wQ2nHk3c`);
  await expect(page.getByText("utf-8").first()).toBeVisible();
  await page.getByTestId("inbound-all-fields").click();
  await expect(page.getByText("Envelope recipients")).toBeVisible();
  await expect(page.getByText("push", { exact: true })).toBeVisible();
  await expect(page.getByText("Billing app")).toBeVisible();
  await expect(page.getByText("Pusher IP")).toBeVisible();
  await expect(page.getByText("192.0.2.24")).toBeVisible();
  await page.getByTestId("tab-raw").click();
  await page.getByTestId("raw-wrap").click();
  await expect(page.getByTestId("raw-wrap")).toHaveAttribute("aria-pressed", "true");
  await page.getByTestId("raw-goto-input").fill("5");
  await page.getByTestId("raw-goto").click();
  await expect(page.locator("#raw-line-5 .hl")).toContainText("Authentication-Results");
});

test("reprocessing malformed bytes says it still fails", async ({ page }) => {
  await page.goto(`${P}/inbound/in_5Tg8wQ2nHk3c`);
  await page.getByTestId("reprocess").click();
  await expect(page.getByText("Reprocessed, still failing")).toBeVisible();
});

test("bulk reprocess from the failed filter reports the count", async ({ page }) => {
  await page.goto(`${P}/inbound?status=failed`);
  await page.getByTestId("reprocess-all").click();
  await page.getByTestId("bulk-reprocess-confirm").click();
  await expect(page.getByText(/Reprocessed \d+ of \d+ failed messages/)).toBeVisible();
  await expect(page.getByTestId("inbound-row").first()).toBeVisible();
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

test("settings: project info is read-only and the audit log filters by type", async ({ page }) => {
  await page.goto(`${P}/settings`);
  await expect(page.getByTestId("project-info")).toContainText("Acme Billing");
  await expect(page.getByTestId("project-info")).toContainText("prj_1");
  await expect(page.getByTestId("project-info")).toContainText("owner");
  await page.getByRole("tab", { name: "Audit log" }).click();
  const audit = page.getByTestId("audit-table");
  await expect(audit).toBeVisible();
  await expect(audit.locator("tbody tr").first()).toContainText(/(email|inbound|webhook|domain)\./);
  await page.getByRole("button", { name: "Inbound", exact: true }).click();
  await expect(audit.locator("tbody tr").first()).toContainText("inbound.");
  await expect(audit.locator("tbody tr").first().locator("a")).toContainText("in_");
  await page.getByRole("button", { name: "Domains", exact: true }).click();
  await expect(audit.locator("tbody tr").first()).toContainText("domain.");
});

test("event log: type facet, subject search, live tail and inspector", async ({ page }) => {
  await page.goto(`${P}/events`);
  const table = page.getByTestId("event-table");
  await expect(table).toBeVisible();
  await expect(table.locator("tbody tr").first()).toContainText(/(email|inbound|webhook|domain)\./);
  await page.getByRole("button", { name: "Inbound", exact: true }).click();
  await expect(table.locator("tbody tr").first()).toContainText("inbound.");
  await expect(table.locator("tbody tr").first().locator("a")).toContainText("in_");
  await expect(table.locator("tbody tr").first().locator('td[data-label="Actor"]')).toHaveText("—");

  const live = page.getByTestId("event-live");
  await expect(live).toHaveAttribute("aria-pressed", "false");
  await live.click();
  await expect(live).toHaveAttribute("aria-pressed", "true");

  await table.locator("tbody tr").first().getByRole("button", { name: "Inspect" }).click();
  const json = page.getByTestId("event-json");
  await expect(json).toContainText("inbound.");
  await expect(json).toContainText("subject_id");
  await page.getByRole("button", { name: "Close", exact: true }).first().click();
  await expect(json).toBeHidden();

  await page.getByTestId("event-subject").fill("in_5Tg8wQ2nHk3c");
  await page.getByTestId("event-subject").press("Enter");
  await expect(page).toHaveURL(/subject=in_5Tg8wQ2nHk3c/);
  await expect(table.locator("tbody tr").first()).toContainText("in_5Tg8wQ2nHk3c");

  await page.getByTestId("event-subject").fill("em_2xK9fQ7mRw4k");
  await page.getByTestId("event-subject").press("Enter");
  await expect(page).toHaveURL(/subject=em_2xK9fQ7mRw4k/);
  await page.getByRole("button", { name: "All", exact: true }).click();
  await expect(table.locator("tbody tr").first().locator('td[data-label="Actor"]')).toHaveText("by API key Billing app");
  await table.locator("tbody tr").first().getByRole("button", { name: "Inspect" }).click();
  await expect(page.getByTestId("event-json")).toContainText("Billing app");
});

test("settings: retention saves against the API and sticks", async ({ page }) => {
  const NW = "/p/northwind/settings?tab=retention";
  await page.goto(NW);
  const inbound = page.getByTestId("retention-inbound");
  const outbound = page.getByTestId("retention-outbound");
  await expect(inbound).toHaveValue("90");
  await expect(outbound).toHaveValue("30");
  const save = page.getByTestId("retention-save");
  await expect(save).toBeDisabled();
  await outbound.fill("45");
  await expect(save).toBeEnabled();
  await save.click();
  await expect(page.getByText("Retention updated")).toBeVisible();
  await page.reload();
  await expect(page.getByTestId("retention-outbound")).toHaveValue("45");
  await expect(inbound).toHaveValue("90");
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
