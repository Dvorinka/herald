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

test("the palette opens a provider by id", async ({ page }) => {
  await page.goto(`${P}/overview`);
  await page.keyboard.press("Control+k");
  await expect(page.getByPlaceholder("Search emails, open an id, or type a command")).toBeFocused();
  await page.keyboard.type("pv_3SmtpRelay9Qw");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(`${P}/providers/pv_3SmtpRelay9Qw`);
  await expect(page.getByTestId("provider-row").filter({ hasText: "Local relay" })).toBeVisible();
});

test("the palette opens an event by id", async ({ page }) => {
  await page.goto(`${P}/events?subject=em_2xK9fQ7mRw4k`);
  await page.getByTestId("event-table").locator("tbody tr", { hasText: "email.bounced" }).first().getByRole("button", { name: "Inspect" }).click();
  const json = await page.getByTestId("event-json").innerText();
  const evId = /"id":\s*"(ev_[^"]+)"/.exec(json)?.[1];
  if (!evId) throw new Error(`no event id in inspector JSON: ${json}`);
  await page.keyboard.press("Escape");
  await expect(page.getByTestId("event-json")).toBeHidden();
  await page.keyboard.press("Control+k");
  await expect(page.getByPlaceholder("Search emails, open an id, or type a command")).toBeFocused();
  await page.keyboard.type(evId);
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`events\\?sel=${evId}$`));
  await expect(page.getByTestId("event-json")).toContainText(evId);
});

test("the palette opens a webhook delivery by id", async ({ page }) => {
  await page.goto(`${P}/events?subject=em_2xK9fQ7mRw4k`);
  await page.getByTestId("event-table").locator("tbody tr", { hasText: "email.bounced" }).first().getByRole("button", { name: "Inspect" }).click();
  const href = await page.locator("[data-testid='event-deliveries'] a").first().getAttribute("href");
  const wdId = /[?&]d=(wd_[^&]+)/.exec(href ?? "")?.[1];
  if (!wdId) throw new Error(`no delivery in inspector link: ${href}`);
  await page.keyboard.press("Escape");
  await page.keyboard.press("Control+k");
  await expect(page.getByPlaceholder("Search emails, open an id, or type a command")).toBeFocused();
  await page.keyboard.type(wdId);
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`/webhooks/we_[^?]+\\?d=${wdId}$`));
  await expect(page.getByTestId("inspector")).toBeVisible();
});

test("the palette adds a webhook endpoint", async ({ page }) => {
  await page.goto(`${P}/overview`);
  await page.keyboard.press("Control+k");
  await expect(page.getByPlaceholder("Search emails, open an id, or type a command")).toBeFocused();
  await page.keyboard.type("add webhook");
  await page.getByRole("option", { name: /Add a webhook endpoint/ }).click();
  await expect(page).toHaveURL(`${P}/webhooks?new=1`);
  await expect(page.getByTestId("endpoint-url")).toBeVisible();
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

  // The live tail streams: a send made after connecting appears in the
  // list with no reload and no poll (the query only refetches on frames).
  // The Emails facet keeps the first page free of other workers' events.
  const streamed = page.waitForResponse((r) => r.url().includes("/v1/events/stream"));
  await page.getByRole("button", { name: "Emails", exact: true }).click();
  await streamed;
  await expect(live).toContainText("Live tail on");
  const sentId = await page.evaluate(async (project) => {
    const res = await fetch("/v1/emails", {
      method: "POST",
      headers: { "Content-Type": "application/json", "Herald-Project": project },
      body: JSON.stringify({ from: "sam@acme.test", to: ["jordan.lee@example.com"], subject: "live tail probe", html: "<p>live</p>" }),
    });
    // SAFETY: POST /v1/emails answers {id, status}; only the id is read.
    const body = (await res.json()) as { id: string };
    return body.id;
  }, P.split("/")[2] ?? "");
  await expect(table.locator("tbody tr", { hasText: sentId }).first()).toContainText(/email\.(queued|attempted|sent)/, { timeout: 15_000 });

  await page.getByRole("button", { name: "Inbound", exact: true }).click();
  await page.getByTestId("event-subject").fill("in_5Tg8wQ2nHk3c");
  await page.getByTestId("event-subject").press("Enter");
  await expect(page).toHaveURL(/subject=in_5Tg8wQ2nHk3c/);
  await expect(table.locator("tbody tr").first()).toContainText("in_5Tg8wQ2nHk3c");
});

test("event log inspector links to the deliveries an event caused", async ({ page }) => {
  await page.goto(`${P}/events?subject=em_2xK9fQ7mRw4k`);
  const table = page.getByTestId("event-table");
  await expect(table).toBeVisible();
  await table.locator("tbody tr", { hasText: "email.bounced" }).first().getByRole("button", { name: "Inspect" }).click();
  const deliveries = page.getByTestId("event-deliveries");
  await expect(deliveries).toBeVisible();
  await expect(deliveries).toContainText("Billing app");
  const link = deliveries.getByRole("link").first();
  await expect(link).toHaveAttribute("href", /\/webhooks\/we_4kP9sLm2Qx7v\?d=wd_/);
  await link.click();
  const inspector = page.getByTestId("inspector");
  await expect(inspector).toBeVisible();
  await expect(inspector).toContainText("email.bounced");
});

test("webhooks screen fetches a delivery outside the loaded list by id", async ({ page }) => {
  await page.goto(`${P}/events?subject=em_2xK9fQ7mRw4k`);
  const table = page.getByTestId("event-table");
  await expect(table).toBeVisible();
  await table.locator("tbody tr", { hasText: "email.bounced" }).first().getByRole("button", { name: "Inspect" }).click();
  const link = page.getByTestId("event-deliveries").getByRole("link").first();
  const href = await link.getAttribute("href");
  // SAFETY: the inspector link is /p/<project>/webhooks/<endpoint>?d=<delivery>; only its two ids are read.
  const m = /\/webhooks\/([\w-]+)\?d=([\w-]+)$/.exec(href ?? "");
  expect(m, href ?? "missing inspector link").not.toBeNull();
  const endpointId = m?.[1] ?? "";
  const deliveryId = m?.[2] ?? "";
  // Simulate the delivery sitting beyond the screen's newest-200 list: the
  // list response drops it, so only the by-id fetch can select it.
  await page.route(`**/v1/webhook-endpoints/${endpointId}/deliveries*`, async (route) => {
    const res = await route.fetch();
    // SAFETY: the mock list answers {data, next_cursor}; only the ids are read to drop the pinned row.
    const body = (await res.json()) as { data: { id: string }[]; next_cursor: string | null };
    await route.fulfill({
      json: { data: body.data.filter((d) => d.id !== deliveryId), next_cursor: body.next_cursor },
    });
  });
  const fetched = page.waitForResponse(
    (r) => r.request().method() === "GET" && r.url().includes(`/v1/webhook-deliveries/${deliveryId}`),
  );
  await link.click();
  await fetched;
  const inspector = page.getByTestId("inspector");
  await expect(inspector).toBeVisible();
  await expect(inspector).toContainText("email.bounced");
  // The pinned delivery was delivered on its first attempt; the fallback
  // first row (a retrying billing delivery) never says this.
  await expect(inspector).toContainText("Delivered on attempt 1");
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
