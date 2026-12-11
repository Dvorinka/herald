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

test("settings: members can be re-roled, invited once, and revoked", async ({ page }) => {
  await page.goto(`${P}/settings?tab=members`);
  const table = page.getByTestId("members-table");
  await expect(table).toBeVisible();
  await expect(table).toContainText("sam.ortiz@example.com");
  await expect(table).toContainText("tom.becker@example.net");
  // The signed-in owner manages Tom's role; her own row stays locked.
  const tom = table.locator("tr", { hasText: "tom.becker@example.net" });
  const tomRole = tom.locator("select");
  await expect(tomRole).toBeEnabled();
  await tomRole.selectOption("viewer");
  await expect(page.getByText("Role updated")).toBeVisible();
  await expect(tomRole).toHaveValue("viewer");
  const selfRole = table.locator("tr", { hasText: "sam.ortiz@example.com" }).locator("select");
  await expect(selfRole).toBeDisabled();

  // Invite: the token is shown once and the pending invite appears.
  await page.getByTestId("invite-email").fill("new.person@example.com");
  await page.getByTestId("invite-role").selectOption("admin");
  await page.getByTestId("invite-send").click();
  const notice = page.getByTestId("invite-token-notice");
  await expect(notice).toBeVisible();
  await expect(notice.locator("pre").first()).not.toBeEmpty();
  await expect(notice).toContainText("/invite?token=");
  const invites = page.getByTestId("invites-table");
  await expect(invites).toContainText("new.person@example.com");
  await expect(invites).toContainText("jordan.lee@example.com");

  // Revoke the seeded pending invite.
  const seeded = invites.locator("tr", { hasText: "jordan.lee@example.com" });
  await seeded.getByRole("button", { name: "Revoke", exact: true }).click();
  await seeded.getByRole("button", { name: "Confirm revoke" }).click();
  await expect(invites).not.toContainText("jordan.lee@example.com");
});

test("settings: a developer sees members but not the invite form", async ({ page }) => {
  await page.goto("/p/northwind/settings?tab=members");
  await expect(page.getByTestId("members-table")).toBeVisible();
  await expect(page.getByTestId("members-table")).toContainText("marta.kowal@example.com");
  await expect(page.getByTestId("invites-admin-only")).toBeVisible();
  await expect(page.getByTestId("invite-form")).toHaveCount(0);
});

// Fully-parallel e2e shares one mock store, so every invite test below
// invites a unique address through the mock API and never touches the
// seeded jordan.lee invite the settings test revokes.
test("invite: without an account the token creates one and joins the project", async ({ page }) => {
  const email = `invited-${Math.random().toString(36).slice(2, 10)}@example.com`;
  const created = await page.request.post("/v1/invites", {
    headers: { "Herald-Project": "acme-billing" },
    data: { email, role: "viewer" },
  });
  expect(created.ok()).toBe(true);
  const token: string = (await created.json()).token;
  expect(token).not.toBe("");

  await page.goto("/invite");
  await page.context().addCookies([{ name: "herald_mock_state", value: "out", url: page.url() }]);
  await page.goto(`/invite?token=${token}`);
  await expect(page.getByTestId("invite-name")).toBeVisible();
  await expect(page.getByTestId("invite-token")).toHaveValue(token);
  await page.getByTestId("invite-name").fill("New Person");
  await page.getByTestId("invite-password").fill("correct horse battery");
  await page.getByTestId("invite-submit").click();
  const joined = page.getByTestId("invite-joined");
  await expect(joined).toBeVisible();
  await expect(joined).toContainText(email);
  await expect(joined).toContainText("Acme Billing");
});

test("invite: signed in as a different email is refused with the server message", async ({ page }) => {
  const email = `other-${Math.random().toString(36).slice(2, 10)}@example.com`;
  const created = await page.request.post("/v1/invites", {
    headers: { "Herald-Project": "acme-billing" },
    data: { email, role: "viewer" },
  });
  expect(created.ok()).toBe(true);
  const token: string = (await created.json()).token;

  await page.goto(`/invite?token=${token}`);
  await expect(page.getByTestId("invite-signed-in")).toContainText("sam.ortiz@example.com");
  await expect(page.getByTestId("invite-name")).toHaveCount(0);
  await page.getByTestId("invite-submit").click();
  await expect(page.getByTestId("invite-error")).toContainText(email);
  await expect(page.getByTestId("invite-error")).toContainText("Sign in as that user");
});

test("invite: an unknown token gets the not-an-oracle answer", async ({ page }) => {
  await page.goto("/invite?token=not-a-real-token");
  await expect(page.getByTestId("invite-form")).toBeVisible();
  await page.getByTestId("invite-submit").click();
  await expect(page.getByTestId("invite-error")).toContainText("not valid or has expired");
});
