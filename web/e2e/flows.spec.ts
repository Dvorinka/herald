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

test("inbound arrivals wait behind the bar until clicked", async ({ page }) => {
  await page.goto(`${P}/inbound`);
  await expect(page.getByTestId("inbound-live")).toHaveText("Live");
  const table = page.getByTestId("inbound-table");
  await expect(table).toBeVisible();
  const before = await table.locator("tbody tr").count();
  await page.evaluate(async (project) => {
    const res = await fetch("/v1/inbound", {
      method: "POST",
      headers: { "Content-Type": "message/rfc822", "Herald-Project": project, "X-Herald-Rcpt-To": "billing@in.acme.test" },
      body: "From: Pat <pat@example.net>\r\nTo: billing@in.acme.test\r\nSubject: arrivals probe inbound\r\n\r\nhello\r\n",
    });
    if (!res.ok) throw new Error(`inbound push: ${res.status}`);
  }, P.split("/")[2] ?? "");
  const bar = page.getByTestId("show-new-inbound");
  await expect(bar).toContainText(/new messages?/, { timeout: 15_000 });
  await expect(table.locator("tbody tr")).toHaveCount(before);
  await expect(table).not.toContainText("arrivals probe inbound");
  await bar.click();
  await expect(table.locator("tbody tr")).toHaveCount(before + 1);
  await expect(table).toContainText("arrivals probe inbound");
});

test("email arrivals wait behind the bar until clicked", async ({ page }) => {
  await page.goto(`${P}/emails`);
  await expect(page.getByTestId("emails-live")).toHaveText("Live");
  const table = page.getByTestId("emails-table");
  await expect(table).toBeVisible();
  await page.evaluate(async (project) => {
    const res = await fetch("/v1/emails", {
      method: "POST",
      headers: { "Content-Type": "application/json", "Herald-Project": project },
      body: JSON.stringify({ from: "sam@acme.test", to: ["jordan.lee@example.com"], subject: "arrivals probe email", html: "<p>live</p>" }),
    });
    if (!res.ok) throw new Error(`email send: ${res.status}`);
  }, P.split("/")[2] ?? "");
  const bar = page.getByTestId("show-new");
  await expect(bar).toContainText(/new emails?/, { timeout: 15_000 });
  await expect(table).not.toContainText("arrivals probe email");
  await bar.click();
  // No exact row count: parallel tests send mail into the same mock store.
  await expect(table).toContainText("arrivals probe email");
  await expect(page.getByTestId("show-new")).toBeHidden();
});

test("emails keyboard: J/K/Enter, [/] on detail, Esc back to the selected row", async ({ page }) => {
  await page.goto(`${P}/emails`);
  const table = page.getByTestId("emails-table");
  await expect(table).toBeVisible();
  const rows = table.locator("tbody tr");
  await expect(rows.first()).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("j");
  await expect(rows.nth(1)).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("k");
  await expect(rows.first()).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/\/emails\/em_/);
  const firstUrl = page.url();
  await page.keyboard.press("]");
  await expect(page).not.toHaveURL(firstUrl);
  await expect(page).toHaveURL(/\/emails\/em_/);
  await page.keyboard.press("[");
  await expect(page).toHaveURL(firstUrl);
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(/\/emails\?sel=em_/);
  await expect(page.locator('[data-testid="email-row"][aria-selected="true"]')).toBeVisible();
});

test("inbound keyboard: J/Enter, C then I copies the id, ? opens the shortcuts sheet", async ({ page }) => {
  await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
  await page.goto(`${P}/inbound`);
  const table = page.getByTestId("inbound-table");
  await expect(table).toBeVisible();
  const rows = table.locator("tbody tr");
  await expect(rows.first()).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("j");
  await expect(rows.nth(1)).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/\/inbound\/in_/);
  const id = page.url().split("/").at(-1);
  await page.keyboard.press("c");
  await page.keyboard.press("i");
  await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(id);
  await page.keyboard.press("?");
  const sheet = page.getByTestId("shortcuts-sheet");
  await expect(sheet).toBeVisible();
  await expect(sheet).toContainText("Copy the id of the current item");
  await page.keyboard.press("Escape");
  await expect(sheet).toBeHidden();
});

test("R inserts held inbound arrivals", async ({ page }) => {
  await page.goto(`${P}/inbound`);
  await expect(page.getByTestId("inbound-live")).toHaveText("Live");
  const table = page.getByTestId("inbound-table");
  await expect(table).toBeVisible();
  await page.evaluate(async (project) => {
    const res = await fetch("/v1/inbound", {
      method: "POST",
      headers: { "Content-Type": "message/rfc822", "Herald-Project": project, "X-Herald-Rcpt-To": "billing@in.acme.test" },
      body: "From: Pat <pat@example.net>\r\nTo: billing@in.acme.test\r\nSubject: keyboard arrivals probe\r\n\r\nhello\r\n",
    });
    if (!res.ok) throw new Error(`inbound push: ${res.status}`);
  }, P.split("/")[2] ?? "");
  const bar = page.getByTestId("show-new-inbound");
  await expect(bar).toContainText(/new messages?/, { timeout: 15_000 });
  await expect(table).not.toContainText("keyboard arrivals probe");
  await page.keyboard.press("r");
  await expect(table).toContainText("keyboard arrivals probe");
  await expect(bar).toBeHidden();
});

test("event log keyboard: J selects a row, Enter inspects it", async ({ page }) => {
  await page.goto(`${P}/events`);
  const table = page.getByTestId("event-table");
  await expect(table).toBeVisible();
  const rows = table.locator("tbody tr");
  await page.keyboard.press("j");
  await expect(rows.nth(1)).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("Enter");
  await expect(page.getByTestId("event-json")).toBeVisible();
});
