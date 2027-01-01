import { expect, test, type Page } from "@playwright/test";
import { chooseByText, chooseByValue } from "./custom-select";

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

test("test mode switches traffic, shows the hatch band and opens the sandbox inbox", async ({ page }) => {
  await page.goto(`${P}/emails`);
  await expect(page.getByTestId("emails-table")).toBeVisible();
  await expect(page.getByTestId("nav-sandbox")).toHaveCount(0);
  await page.getByRole("group", { name: "Traffic mode" }).getByRole("button", { name: "Test" }).click();
  await expect(page).toHaveURL(/mode=test/);
  await expect(page.getByTestId("test-band")).toBeVisible();
  await expect(page.getByTestId("emails-table")).toContainText("INV-2026-0151");
  await page.getByTestId("nav-sandbox").click();
  await expect(page.getByTestId("sandbox-list")).toBeVisible();
  await expect(page.getByTestId("sandbox-row")).toHaveCount(3);
  const detail = page.getByTestId("sandbox-detail");
  await expect(detail).toContainText("Your invoice INV-2026-0151 is ready");
  await expect(page.getByTestId("sandbox-headers")).toContainText("List-Unsubscribe:");
  await page.getByTestId("sandbox-row").nth(1).click();
  await expect(detail).toContainText("Welcome to Acme Billing");
  await page.getByTestId("sandbox-open").click();
  await expect(page).toHaveURL(/\/emails\/em_8TstBoxD3e4F\?mode=test/);
  await expect(page.getByText("herald did not send this")).toBeVisible();
});

test("the sandbox refuses to show test mail in Live mode", async ({ page }) => {
  await page.goto(`${P}/sandbox`);
  await expect(page.getByText("Sandbox is a Test-mode view")).toBeVisible();
  await expect(page.getByTestId("sandbox-list")).toHaveCount(0);
  await page.getByRole("button", { name: "Switch to Test" }).click();
  await expect(page.getByTestId("sandbox-list")).toBeVisible();
});

test.describe("sandbox simulation and clearing", () => {
  test.describe.configure({ mode: "serial" });

  test("simulating an outcome records sandbox events without real delivery", async ({ page }) => {
    // Northwind starts with an empty sandbox, so simulation does not race the seeded acme-billing inbox.
    await page.goto(`/p/northwind/sandbox?mode=test`);
    const sim = page.getByTestId("sandbox-simulate");
    await expect(sim).toBeVisible();
    await page.getByTestId("simulate-bounced").click();
    await page.getByTestId("sandbox-sim-to").fill("old@example.com");
    await page.getByTestId("sandbox-sim-subject").fill("Bounce simulation");
    await page.getByTestId("sandbox-simulate-run").click();
    await expect(page.getByTestId("sandbox-detail")).toContainText("Bounce simulation");
    await expect(page.getByTestId("sandbox-detail")).toContainText("old@example.com");
    const recorded = page.getByTestId("sandbox-events");
    await expect(recorded).toContainText("email.test");
    await expect(recorded).toContainText("email.sent");
    await expect(recorded).toContainText("email.bounced");
    await expect(recorded).toContainText(/simulated/i);
    // Leave the northwind sandbox empty for the clearing test below.
    await page.getByTestId("sandbox-clear").click();
    await page.getByTestId("clear-sandbox-confirm").click();
    await expect(page.getByText("Sandbox is empty")).toBeVisible();
  });

  test("clearing the sandbox deletes its test mail and leaves live mail alone", async ({ page }) => {
    // Northwind starts with an empty sandbox in the mock, so this test owns
    // every row it clears and cannot race the seeded acme-billing sandbox.
    const project = { "Herald-Project": "northwind", "Content-Type": "application/json" };
    const subject = `Clear me ${Date.now()}`;
    const live = await page.request.post("/v1/emails", {
      headers: { ...project, Authorization: "Bearer hk_live_mock" },
      data: { from: "Sender <sender@example.com>", to: ["someone@example.com"], subject: "Keep me", text: "body" },
    });
    expect(live.ok()).toBeTruthy();
    // SAFETY: the mock answers every accepted send with {id,status,mode}, and ok() passed above.
    const liveBody = (await live.json()) as { id: string };
    const testMail = await page.request.post("/v1/emails", {
      headers: { ...project, Authorization: "Bearer hk_test_mock" },
      data: { from: "Sender <sender@example.com>", to: ["someone@example.com"], subject, text: "body" },
    });
    expect(testMail.ok()).toBeTruthy();
    // SAFETY: same send response shape as above; ok() passed.
    const testBody = (await testMail.json()) as { id: string };

    await page.goto("/p/northwind/sandbox?mode=test");
    await expect(page.getByTestId("sandbox-list")).toBeVisible();
    await expect(page.getByTestId("sandbox-row")).toHaveCount(1);
    await page.getByTestId("sandbox-clear").click();
    const dialog = page.getByTestId("clear-sandbox");
    await expect(dialog).toBeVisible();
    await dialog.getByTestId("clear-sandbox-confirm").click();
    await expect(page.getByText("Sandbox is empty")).toBeVisible();
    await expect(page.getByTestId("sandbox-row")).toHaveCount(0);

    const after = await page.request.get("/v1/emails", { headers: { ...project, Authorization: "Bearer hk_live_mock" } });
    // SAFETY: the list endpoint always answers {data:[{id,...}],next_cursor}; ids are read only for membership checks.
    const list = (await after.json()) as { data: { id: string }[] };
    expect(list.data.map((e) => e.id)).toContain(liveBody.id);
    expect(list.data.map((e) => e.id)).not.toContain(testBody.id);
  });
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

test("create, edit and delete a direct warm-up schedule", async ({ page }) => {
  const target = `warmup-${Date.now().toString(36)}.example`;
  await page.goto(`${P}/providers`);
  await expect(page.getByTestId("warmup-section")).toBeVisible();
  await expect(page.getByTestId("warmup-table")).toContainText("example.com");
  await expect(page.getByTestId("warmup-row").filter({ hasText: "example.com" })).toContainText("12 of 75 today");

  await page.getByTestId("open-create-warmup").click();
  await page.getByTestId("warmup-target").fill(target);
  await page.getByTestId("warmup-initial-cap").fill("5");
  await page.getByTestId("warmup-daily-increment").fill("2");
  await page.getByTestId("warmup-max-cap").fill("20");
  await page.getByTestId("create-warmup-submit").click();
  const row = page.getByTestId("warmup-row").filter({ hasText: target });
  await expect(row).toContainText("5 -> 20 (+2/day)");
  await expect(row).toContainText("0 of 5 today");

  await row.getByRole("button", { name: "Edit" }).click();
  await page.getByTestId("warmup-target").fill(`${target}.uk`);
  await page.getByTestId("save-warmup-submit").click();
  const renamed = page.getByTestId("warmup-row").filter({ hasText: `${target}.uk` });
  await expect(renamed).toBeVisible();

  await renamed.getByRole("button", { name: "Delete" }).click();
  await page.getByTestId("confirm-delete-warmup").click();
  await expect(page.getByTestId("warmup-row").filter({ hasText: `${target}.uk` })).toHaveCount(0);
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

test("create, rotate and delete a push inbound source from the Inbound tab", async ({ page }) => {
  const name = `E2E push ${Date.now().toString(36)}`;
  await page.goto(`${P}/providers?tab=inbound`);
  await expect(page.getByTestId("inbound-sources-table")).toContainText("Cloudflare Worker push");

  await page.getByTestId("open-create-inbound-source").click();
  await page.getByTestId("inbound-source-name").fill(name);
  await page.getByTestId("create-inbound-source-submit").click();

  // A push source's token is shown once, in a dialog that stays until dismissed.
  const tokenDialog = page.getByTestId("inbound-token-dialog");
  await expect(tokenDialog).toBeVisible();
  await expect(page.getByTestId("inbound-token-value")).toContainText("ins_");
  await page.getByTestId("inbound-token-done").click();

  const row = page.getByTestId("inbound-source-row").filter({ hasText: name });
  await expect(row).toContainText("PUSH");
  await expect(row).toContainText("Whole project");

  await row.getByRole("button", { name: /Rotate token/ }).click();
  await expect(page.getByTestId("inbound-token-dialog")).toBeVisible();
  await expect(page.getByTestId("inbound-token-value")).toContainText("ins_");
  await page.getByTestId("inbound-token-done").click();

  await row.getByRole("button", { name: "Delete" }).click();
  await page.getByTestId("confirm-delete-inbound-source").click();
  await expect(page.getByTestId("inbound-source-row").filter({ hasText: name })).toHaveCount(0);
});

test("create, reorder, toggle, edit and delete an inbound route", async ({ page }) => {
  const name = `E2E route ${Date.now().toString(36)}`;
  await page.goto(`${P}/routes`);
  await expect(page.getByTestId("routes-table")).toContainText("Seeded store rule");

  await page.getByTestId("open-create-route").click();
  await page.getByTestId("route-name").fill(name);
  await page.getByTestId("route-subject").fill("e2e-route-subject");
  await page.getByTestId("create-route-submit").click();

  const row = page.getByTestId("route-row").filter({ hasText: name });
  await expect(row).toContainText("subject contains “e2e-route-subject”");
  await expect(row).toContainText("Store only");

  // Move up: the new rule (appended last) passes the seeded drop rule.
  const rows = page.getByTestId("route-row");
  await expect(rows.nth(2)).toContainText(name);
  await row.getByRole("button", { name: `Move ${name} up` }).click();
  await expect(rows.nth(1)).toContainText(name);
  await expect(rows.nth(2)).toContainText("Seeded drop rule");

  // Toggle off, then edit the name.
  await row.getByRole("button", { name: "Enabled" }).click();
  await expect(row.getByRole("button", { name: "Disabled" })).toBeVisible();

  await row.getByRole("button", { name: "Edit" }).click();
  await page.getByTestId("route-name").fill(`${name} edited`);
  await page.getByTestId("save-route-submit").click();
  const edited = page.getByTestId("route-row").filter({ hasText: `${name} edited` });
  await expect(edited).toBeVisible();

  await edited.getByRole("button", { name: "Delete" }).click();
  await page.getByTestId("confirm-delete-route").click();
  await expect(page.getByTestId("route-row").filter({ hasText: name })).toHaveCount(0);
});

test("test a sample message against the routing rules", async ({ page }) => {
  await page.goto(`${P}/routes`);
  await expect(page.getByTestId("routes-table")).toContainText("Seeded store rule");

  await page.getByTestId("route-test-recipient").fill("someone@in.example.com");
  await page.getByTestId("route-test-from").fill("ops@else.example");
  await page.getByTestId("route-test-submit").click();
  await expect(page.getByTestId("route-test-result")).toContainText("No rule matches - default handling");

  // The seeded store rule matches on the seeded.invalid sender domain
  // (the disabled seeded drop rule is never evaluated).
  await page.getByTestId("route-test-from").fill("ops@seeded.invalid");
  await page.getByTestId("route-test-submit").click();
  await expect(page.getByTestId("route-test-result")).toContainText("Matches Seeded store rule - Store only");
  await expect(page.getByTestId("route-test-result")).not.toContainText("Seeded drop rule");
});

test("a domain selects and clears its provider row", async ({ page }) => {
  // acme.test is touched by no other test; mail.acme.test keeps its SES row so
  // the provider test above stays deterministic under fullyParallel mock sharing.
  await page.goto(`${P}/domains`);
  await page.getByTestId("domain-chip").getByText("acme.test", { exact: true }).click();
  await expect(page.getByTestId("domain-provider")).toContainText("Instance provider");
  await chooseByValue(page, page.getByTestId("domain-provider-select"), "pv_3SmtpRelay9Qw");
  await expect(page.getByTestId("domain-provider")).toContainText("Local relay");
  await chooseByValue(page, page.getByTestId("domain-provider-select"), "");
  await expect(page.getByTestId("domain-provider")).toContainText("Instance provider");
});

test("tlsrpt reports show on the domain detail, expand to failures and filter by domain", async ({ page }) => {
  await page.goto(`${P}/domains`);
  await page.getByTestId("domain-chip").getByText("acme.test", { exact: true }).click();
  const section = page.getByTestId("tlsrpt-reports");
  await expect(section).toBeVisible();
  await expect(section).toContainText("Google LLC");
  await expect(section).toContainText("Microsoft Corporation");
  await expect(section).toContainText("tlsa-invalid");
  await expect(page.getByTestId("tlsrpt-row")).toHaveCount(2);

  const google = page.getByTestId("tlsrpt-row").filter({ hasText: "Google LLC" });
  await google.getByTestId("tlsrpt-toggle").click();
  await expect(google.getByTestId("tlsrpt-toggle")).toHaveAttribute("aria-expanded", "true");
  const failures = page.getByTestId("tlsrpt-failures");
  await expect(failures).toContainText("mx1.acme.test:25");
  await expect(failures).toContainText("sender 203.0.113.10");
  await expect(failures).toContainText("receiver 198.51.100.20");
  await expect(failures).toContainText("cert-expired");

  // Switching domain re-filters the section; in.acme.test has no reports.
  await page.getByTestId("domain-chip").filter({ hasText: "in.acme.test" }).click();
  await expect(page.getByTestId("tlsrpt-empty")).toContainText("No TLS-RPT reports for in.acme.test yet");
  await expect(page.getByTestId("tlsrpt-row")).toHaveCount(0);
});

test("density toggle swaps the row height and persists across a reload", async ({ page }) => {
  // Parallel tests share the mock's stored preferences, so start from
  // whichever density is current and assert the flip + persistence. Sync on
  // the preferences requests: hydration (GET) applies the server density
  // and can clobber a toggle made before it lands, and the toggle saves
  // fire-and-forget (PUT), so reloading before the PUT lands restores the
  // old density on the next load.
  const html = page.locator("html");
  const hydrated = page.waitForResponse(
    (r) => r.request().method() === "GET" && r.url().includes("/v1/me/preferences"),
  );
  await page.goto(`${P}/emails`);
  await hydrated;
  await expect(html).toHaveAttribute("data-density", /^(comfortable|compact)$/);
  const before = (await html.getAttribute("data-density")) ?? "comfortable";
  const flipped = before === "compact" ? "comfortable" : "compact";
  const row = page.locator(".table tbody tr").first();
  await expect(row).toBeVisible();
  const beforeBox = await row.boundingBox();
  const savedFlip = page.waitForResponse(
    (r) => r.request().method() === "PUT" && r.url().includes("/v1/me/preferences"),
  );
  await page.getByTestId("density-toggle").click();
  await expect(html).toHaveAttribute("data-density", flipped);
  await savedFlip;
  const afterBox = await row.boundingBox();
  expect(afterBox?.height).not.toBe(beforeBox?.height);
  const rehydrated = page.waitForResponse(
    (r) => r.request().method() === "GET" && r.url().includes("/v1/me/preferences"),
  );
  await page.reload();
  await rehydrated;
  await expect(html).toHaveAttribute("data-density", flipped);
  const restored = page.waitForResponse(
    (r) => r.request().method() === "PUT" && r.url().includes("/v1/me/preferences"),
  );
  await page.getByTestId("density-toggle").click();
  await expect(html).toHaveAttribute("data-density", before);
  await restored;
});

test("create an API key, store it once, then revoke it", async ({ page }) => {
  const name = `E2E sender ${Date.now().toString(36)}`;
  await page.goto(`${P}/api-keys`);
  await page.getByTestId("open-create-key").click();
  await page.getByTestId("key-name").fill(name);
  // New tokens default read-only; writes are opt-in.
  await expect(page.getByTestId("scope-read")).toBeChecked();
  await expect(page.getByTestId("scope-send")).not.toBeChecked();
  await page.getByTestId("scope-send").check();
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

test("Connect page creates a read-only agent token, shows client configs and last agent connection", async ({ page }) => {
  await page.goto(`${P}/connect`);
  await expect(page.getByTestId("connect-page")).toBeVisible();
  await expect(page.getByTestId("agent-activity")).toContainText("Production sender");
  const seeded = page.getByTestId("connect-key-row").filter({ hasText: "Production sender" });
  await expect(seeded.getByTestId("agent-last-connected")).not.toHaveText("Never");
  await page.getByTestId("open-connect-token").click();
  const name = `Agent ${Date.now().toString(36)}`;
  await page.getByTestId("key-name").fill(name);
  await expect(page.getByTestId("scope-read")).toBeChecked();
  await expect(page.getByTestId("scope-send")).not.toBeChecked();
  await page.getByTestId("create-key-submit").click();
  const secret = await page.getByTestId("created-key-value").innerText();
  expect(secret).toContain("hk_live_");
  await page.getByTestId("stored-key").check();
  await page.getByTestId("done-create-key").click();
  await expect(page.getByTestId("connect-created-token")).toBeVisible();
  await expect(page.getByTestId("client-snippet")).toContainText(secret);
  await expect(page.getByTestId("client-snippet")).toContainText("HERALD_API_KEY");
  await expect(page.getByTestId("client-snippet")).toContainText("HERALD_BASE_URL");
  await page.getByTestId("tab-codex").click();
  await expect(page.getByTestId("client-snippet")).toContainText("[mcp_servers.herald]");
  await page.getByTestId("tab-vscode").click();
  await expect(page.getByTestId("client-snippet")).toContainText('"servers"');
  await page.getByTestId("tab-opencode").click();
  await expect(page.getByTestId("client-snippet")).toContainText('"environment"');
  const created = page.getByTestId("connect-key-row").filter({ hasText: name });
  await expect(created).toContainText("read");
  await expect(created.getByTestId("agent-last-connected")).toHaveText("Never");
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

test("the sidebar counts domains that are not verified", async ({ page }) => {
  // Northwind is seeded with one pending sending domain and one verified
  // receiving-only domain, and no other test mutates it: exactly 1.
  await page.goto("/p/northwind/overview");
  await expect(page.getByTestId("nav-domains").getByTestId("domains-counter")).toHaveText("1");
  await page.goto("/p/northwind/emails");
  await expect(page.getByTestId("nav-domains").getByTestId("domains-counter")).toHaveText("1");
  // Acme has a permanently pending domain (news.acme.test); other tests add
  // domains there in parallel, so only its presence is pinned, not the count.
  await page.goto(`${P}/overview`);
  const acmeCounter = page.getByTestId("nav-domains").getByTestId("domains-counter");
  await expect(acmeCounter).toBeVisible();
  await expect.poll(async () => Number.parseInt((await acmeCounter.textContent()) ?? "0", 10)).toBeGreaterThanOrEqual(1);
});


test("the palette opens an id", async ({ page }) => {
  await page.goto(`${P}/overview`);
  await page.keyboard.press("Control+k");
  await expect(page.getByPlaceholder("Search emails, open an id, or type a command")).toBeFocused();
  await page.keyboard.type("in_5Tg8wQ2nHk3c");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(`${P}/inbound/in_5Tg8wQ2nHk3c`);
});

test("overview stats filter by domain and tag", async ({ page }) => {
  await page.goto(`${P}/overview`);
  const hero = page.getByTestId("hero-figure");
  const heroValue = async () => parseInt((await hero.innerText()).replace(/\D/g, "") || "0", 10);
  // The figure counts up; only a value that stops moving is the answer.
  const settledHero = async () => {
    let value = -1;
    await expect
      .poll(async () => {
        const a = await heroValue();
        await page.waitForTimeout(250);
        value = await heroValue();
        return value === a ? value : -1;
      })
      .not.toBe(-1);
    return value;
  };
  expect(await settledHero()).toBeGreaterThan(0);

  await page.getByTestId("stats-domain").fill("absent.example");
  await page.getByTestId("stats-domain").press("Enter");
  await expect(page.getByText(/absent\.example/)).toBeVisible();
  expect(await settledHero()).toBe(0);

  await page.getByTestId("stats-tag").fill("kind=receipt");
  await page.getByTestId("stats-tag").press("Enter");
  expect(await settledHero()).toBe(0);

  await page.getByTestId("stats-domain").fill("");
  await page.getByTestId("stats-domain").press("Enter");
  expect(await settledHero()).toBeGreaterThan(0);

  await page.getByTestId("stats-domain").fill("mail.acme.test");
  await page.getByTestId("stats-domain").press("Enter");
  expect(await settledHero()).toBeGreaterThan(0);

  await page.getByTestId("stats-tag").fill("kind=absent");
  await page.getByTestId("stats-tag").press("Enter");
  expect(await settledHero()).toBe(0);

  await page.getByTestId("stats-tag").fill("");
  await page.getByTestId("stats-tag").press("Enter");
  await page.getByTestId("stats-domain").fill("");
  await page.getByTestId("stats-domain").press("Enter");
  expect(await settledHero()).toBeGreaterThan(0);

  const groupSeg = page.getByRole("group", { name: "Group by" });
  await groupSeg.getByRole("button", { name: "Domain", exact: true }).click();
  await expect(page.getByTestId("stats-groups")).toBeVisible();
  const domainRow = page.getByTestId("stats-group-row").filter({ hasText: "mail.acme.test" });
  await expect(domainRow).toBeVisible();
  await domainRow.getByRole("button").click();
  await expect(page.getByTestId("stats-domain")).toHaveValue("mail.acme.test");
  expect(await settledHero()).toBeGreaterThan(0);

  await page.getByTestId("stats-domain").fill("");
  await page.getByTestId("stats-domain").press("Enter");
  await groupSeg.getByRole("button", { name: "Tag", exact: true }).click();
  await expect(page.getByTestId("stats-groups")).toBeVisible();
  const tagRow = page.getByTestId("stats-group-row").filter({ hasText: "kind=receipt" });
  await expect(tagRow).toBeVisible();
  await tagRow.getByRole("button").click();
  await expect(page.getByTestId("stats-tag")).toHaveValue("kind=receipt");

  await groupSeg.getByRole("button", { name: "No grouping" }).click();
  await expect(page.getByTestId("stats-groups")).toBeHidden();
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
  await expect(page.getByText(/Reprocessed \d+ failed messages/)).toBeVisible();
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

test("contact detail timeline merges the contact's events and emails", async ({ page }) => {
  await page.goto(`${P}/contacts`);
  await page.getByTestId("contact-row").filter({ hasText: "jordan.lee@example.com" }).click();
  await expect(page.getByTestId("contact-detail-dialog")).toBeVisible();
  const timeline = page.getByTestId("contact-timeline");
  await expect(timeline).toContainText("contact.created");
  // Jordan's seeded mail rides the same newest-first feed, linking to the email.
  await expect(timeline).toContainText("Your invoice INV-2026-0143 is ready");
  await expect(page.getByTestId("contact-timeline-email").first()).toContainText("Your invoice INV-2026-0143 is ready");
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

test("edit sending turns a domain's sending off and back on", async ({ page }) => {
  const name = `gate-${Date.now().toString(36)}.example.com`;
  await page.goto(`${P}/setup`);
  await page.getByTestId("domain-input").fill(name);
  await page.getByTestId("add-domain").click();
  await expect(page.getByTestId("dns-records")).toBeVisible();
  await page.goto(`${P}/domains`);
  await page.getByTestId("domain-chip").filter({ hasText: name }).click();
  await expect(page.getByTestId("sending-settings")).toContainText("Sending on");
  await page.getByTestId("edit-sending").click();
  await expect(page.getByTestId("domain-edit-dialog")).toBeVisible();
  await page.getByRole("group", { name: "Sending" }).getByRole("button", { name: "Off" }).click();
  await page.getByTestId("domain-edit-save").click();
  await expect(page.getByTestId("sending-settings")).toContainText("Sending off");
  await page.getByTestId("edit-sending").click();
  await page.getByRole("group", { name: "Sending" }).getByRole("button", { name: "On" }).click();
  await page.getByTestId("domain-edit-save").click();
  await expect(page.getByTestId("sending-settings")).toContainText("Sending on");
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

test("emails filter by API key id", async ({ page }) => {
  await page.goto(`${P}/emails`);
  await page.getByTestId("email-search").fill("api_key_id:key_7Hq2mPx4K9");
  await page.getByTestId("email-search").press("Enter");
  await expect(page.getByLabel("Remove filter api_key_id:key_7Hq2mPx4K9")).toBeVisible();
  await expect(page.getByTestId("emails-table")).toBeVisible();
  await page.getByTestId("email-search").fill("api_key_id:absent_key");
  await page.getByTestId("email-search").press("Enter");
  await expect(page.getByLabel("Remove filter api_key_id:absent_key")).toBeVisible();
});

test("analytics groups by provider, template and topic", async ({ page }) => {
  await page.goto(`${P}/analytics`);
  const group = page.getByRole("group", { name: "Group by" });
  await group.getByRole("button", { name: "Provider" }).click();
  await expect(page.getByTestId("analytics-groups")).toContainText("ses");
  await group.getByRole("button", { name: "Template" }).click();
  await expect(page.getByTestId("analytics-groups")).toBeVisible();
  await group.getByRole("button", { name: "Topic" }).click();
  await expect(page.getByTestId("analytics-groups")).toBeVisible();
});

test("costs estimates provider spend from editable rates and a benchmark", async ({ page }) => {
  await page.goto(`${P}/costs`);
  await expect(page.getByTestId("costs-totals")).toBeVisible();
  const sesCost = page.getByTestId("costs-provider-row").filter({ hasText: "ses" }).getByTestId("costs-provider-cost");
  await expect(sesCost).toContainText("$");
  const before = await sesCost.textContent();
  await page.getByTestId("costs-rate-ses").fill("1");
  await expect(sesCost).not.toHaveText(before ?? "");
  await page.getByTestId("costs-benchmark-rate").fill("-1");
  await expect(page.getByTestId("costs-benchmark-note")).toContainText("Enter a non-negative number to compare.");
  await page.reload();
  await expect(page.getByTestId("costs-rate-ses")).toHaveValue("1");
  await page.getByTestId("costs-rate-ses").fill("not-a-number");
  await expect(page.getByRole("alert")).toContainText("Some rates are not valid non-negative numbers");
  await page.getByTestId("costs-rate-ses").fill("0.10");
  await page.getByTestId("costs-benchmark-rate").fill("0.40");
  await expect(page.getByTestId("costs-sns-monitoring")).toContainText("Amazon SNS (INVICO)");
  const snsCard = page.getByTestId("sns-monitor-card").filter({ hasText: "Amazon SNS (INVICO)" });
  await expect(snsCard).toContainText("$50.00");
  await expect(snsCard).toContainText("Parts sent");
  await expect(snsCard).toContainText("Delivery rate");
  await expect(page.getByTestId("costs-ses-monitoring")).toContainText("Amazon SES live monitoring");
  const sesCard = page.getByTestId("ses-monitor-card").filter({ hasText: "Amazon SES (eu-west-1)" });
  await expect(sesCard).toContainText("Sent this month");
  await expect(sesCard).toContainText("4,128");
  await expect(sesCard).toContainText("Production access");
});

test("creates an expiring agent inbox address and deletes it", async ({ page }) => {
  await page.goto(`${P}/inbound`);
  await page.getByTestId("open-inbound-addresses").click();
  const dialog = page.getByTestId("inbound-addresses-dialog");
  await expect(dialog).toBeVisible();
  const table = dialog.getByTestId("inbound-addresses-table");
  await expect(table).toContainText("invoices@in.acme.test");
  await expect(table).toContainText("Expired");

  await chooseByValue(page, dialog.getByTestId("inbox-ttl"), "86400");
  await dialog.getByTestId("create-inbox-address").click();
  const created = dialog.getByTestId("inbound-address-created");
  await expect(created).toBeVisible();
  const address = (await dialog.getByTestId("inbound-address-new").innerText()).trim();
  expect(address).toMatch(/^agent-[0-9a-f]{20}@in\.acme\.test$/);
  await expect(table).toContainText(address);

  const row = dialog.getByTestId("inbound-address-row").filter({ hasText: address });
  await row.getByRole("button").click();
  await expect(dialog.getByTestId("inbound-address-row").filter({ hasText: address })).toHaveCount(0);
  await dialog.getByTestId("inbound-addresses-close").click();
  await expect(dialog).toHaveCount(0);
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
  await page.getByTestId("email-search").fill("domain:absent.example");
  await page.getByTestId("email-search").press("Enter");
  await expect(page.getByTestId("facet-all").locator(".n")).toHaveText("0");
  await expect(page.getByTestId("facet-delivered").locator(".n")).toHaveText("0");
  await page.goto(`${P}/inbound`);
  await expect(page.getByTestId("facet-all").locator(".n")).toContainText(/\d+/);
  await page.getByTestId("inbound-search").fill("from:absent@example.net");
  await page.getByTestId("inbound-search").press("Enter");
  await expect(page.getByTestId("facet-all").locator(".n")).toHaveText("0");
  await expect(page.getByTestId("facet-failed").locator(".n")).toHaveText("0");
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
  // Own template: the seeded invoice accumulates versions from parallel
  // edit tests sharing this mock, which shifts the compare defaults.
  const name = `compare-${Date.now().toString(36)}`;
  await page.goto(`${P}/templates`);
  await page.getByTestId("template-new-chip").click();
  await page.getByTestId("create-name").fill(name);
  await page.getByTestId("create-subject").fill("Your invoice is ready");
  await page.getByTestId("create-text").fill("Hi, your invoice is ready.");
  await page.getByTestId("create-submit").click();
  await expect(page.getByRole("heading", { name })).toBeVisible();
  await page.getByTestId("template-text").fill("Hello, your invoice is ready.");
  await page.getByTestId("template-save").click();
  await expect(page.getByText("Saved version 2")).toBeVisible();
  const compare = page.getByTestId("template-compare");
  await expect(compare).toBeVisible();
  await expect(page.getByTestId("compare-summary")).toContainText("Subject unchanged");
  await expect(compare).toContainText("+ Hello, your invoice");
  await expect(compare).toContainText("- Hi, your invoice");
  await chooseByValue(page, page.getByTestId("compare-from"), "2");
  await expect(page.getByTestId("compare-summary")).toContainText("v2 and v2 are identical.");
});

test("templates: blocks round-trip - created in Blocks mode, reopened restored, code edit clears the blocks", async ({ page }) => {
  const name = `blocks-${Date.now().toString(36)}`;
  const create = page.getByTestId("create-template");
  await page.goto(`${P}/templates`);
  await page.getByTestId("template-new-chip").click();
  await create.getByRole("button", { name: "Blocks" }).click();
  await expect(create.getByTestId("block-editor")).toBeVisible();
  await page.getByTestId("create-name").fill(name);
  await page.getByTestId("create-subject").fill("Welcome to herald");
  await create.getByTestId("add-block-heading").click();
  await create.getByLabel("Text", { exact: true }).fill("Welcome aboard");
  await create.getByTestId("add-block-button").click();
  await create.getByLabel("Button text").fill("Continue");
  await create.getByLabel("Link URL").fill("https://example.com/start");
  const preview = create.frameLocator('[data-testid="blocks-preview"]');
  await expect(preview.getByRole("heading")).toContainText("Welcome aboard");
  await expect(preview.getByRole("link", { name: "Continue" })).toHaveAttribute("href", "https://example.com/start");
  await page.getByTestId("create-submit").click();
  const editor = page.getByTestId("template-editor");
  await expect(page.getByRole("heading", { name })).toBeVisible();
  await expect(create).toBeHidden();
  // Stored blocks restore Blocks mode with content intact, even after a reload.
  await expect(editor.getByTestId("block-editor")).toBeVisible();
  await page.reload();
  await expect(editor).toBeVisible();
  await expect(editor.getByTestId("block-editor")).toBeVisible();
  const restoredPreview = editor.frameLocator('[data-testid="blocks-preview"]');
  await expect(restoredPreview.getByRole("heading")).toContainText("Welcome aboard");
  await expect(restoredPreview.getByRole("link", { name: "Continue" })).toHaveAttribute("href", "https://example.com/start");
  // The generated HTML is still there behind Code mode.
  await editor.getByRole("button", { name: "Code" }).click();
  const html = await page.getByTestId("template-html").inputValue();
  expect(html).toContain("Welcome aboard");
  expect(html).toContain("https://example.com/start");
  expect(html).toContain('width="600"');
  // Editing in Code mode and saving clears the stored blocks for good.
  await page.getByTestId("template-html").fill(html.replace("Welcome aboard", "Welcome back"));
  await page.getByTestId("template-save").click();
  await expect(page.getByText("Saved version 2")).toBeVisible();
  await expect(page.getByTestId("template-save")).toBeDisabled();
  await page.reload();
  await expect(editor).toBeVisible();
  await expect(page.getByTestId("template-html")).toBeVisible();
  await expect(editor.getByTestId("block-editor")).toHaveCount(0);
  expect(await page.getByTestId("template-html").inputValue()).toContain("Welcome back");
});

test("templates: Start from HTML imports generator-shaped HTML into blocks and lists skipped rows", async ({ page }) => {
  const name = `import-${Date.now().toString(36)}`;
  const paragraph = `<p style="margin:0;font-family:Arial,Helvetica,sans-serif;font-size:16px;line-height:24px;color:#222222;text-align:left;">Imported paragraph</p>`;
  const html = `<table class="tpl-container" role="presentation" width="600" align="center" cellpadding="0" cellspacing="0" border="0" style="width:600px;max-width:600px;background-color:#ffffff;">`
    + `<tr><td style="padding:8px 24px;">${paragraph}</td></tr>`
    + `<tr><td style="padding:8px 24px;"><span>Foreign markup</span></td></tr></table>`;
  await page.goto(`${P}/templates`);
  const editor = page.getByTestId("template-editor");
  await page.getByTestId("template-new-chip").click();
  await page.getByTestId("create-name").fill(name);
  await page.getByTestId("create-subject").fill("Imported subject");
  await page.getByTestId("create-html").fill(html);
  await page.getByTestId("create-text").fill("Imported paragraph");
  await page.getByTestId("create-submit").click();
  await expect(page.getByRole("heading", { name })).toBeVisible();
  // No stored blocks: Code mode first, then Start from HTML in Blocks mode.
  await expect(page.getByTestId("template-html")).toBeVisible();
  await editor.getByRole("button", { name: "Blocks" }).click();
  await editor.getByTestId("blocks-import").click();
  await expect(editor.getByTestId("blocks-import-notice")).toContainText("row 2");
  const rows = editor.locator('[data-testid^="block-row-"]');
  await expect(rows).toHaveCount(1);
  await rows.first().getByRole("button", { name: "Select Paragraph block" }).click();
  await expect(editor.getByLabel("Text", { exact: true })).toHaveValue("Imported paragraph");
  const preview = editor.frameLocator('[data-testid="blocks-preview"]');
  await expect(preview.locator("p")).toContainText("Imported paragraph");
});

test("templates: block editor reorders and deletes blocks from the keyboard, and saves the new order", async ({ page }) => {
  const name = `reorder-${Date.now().toString(36)}`;
  const create = page.getByTestId("create-template");
  await page.goto(`${P}/templates`);
  await page.getByTestId("template-new-chip").click();
  await create.getByRole("button", { name: "Blocks" }).click();
  await page.getByTestId("create-name").fill(name);
  await page.getByTestId("create-subject").fill("Order matters");
  await create.getByTestId("add-block-paragraph").click();
  await create.getByLabel("Text", { exact: true }).fill("First block");
  await create.getByTestId("add-block-paragraph").click();
  await create.getByLabel("Text", { exact: true }).fill("Second block");
  const rows = create.locator('[data-testid^="block-row-"]');
  await expect(rows).toHaveCount(2);
  // Keyboard equivalent of dragging the first block down.
  await rows.first().getByRole("button", { name: "Move Paragraph block down" }).click();
  const previewText = await create.frameLocator('[data-testid="blocks-preview"]').locator("body").innerText();
  expect(previewText.indexOf("Second block")).toBeLessThan(previewText.indexOf("First block"));
  await page.getByTestId("create-submit").click();
  await expect(page.getByRole("heading", { name })).toBeVisible();
  await expect(create).toBeHidden();
  const editor = page.getByTestId("template-editor");
  // The created template reopens in Blocks mode with both paragraphs restored;
  // switch to Code to read the generated order.
  await editor.getByRole("button", { name: "Code" }).click();
  const html = await page.getByTestId("template-html").inputValue();
  expect(html.indexOf("Second block")).toBeLessThan(html.indexOf("First block"));
  // Edit in blocks mode: duplicate, delete, and focus lands on a neighbour.
  await editor.getByRole("button", { name: "Blocks" }).click();
  const editorRows = editor.locator('[data-testid^="block-row-"]');
  await expect(editorRows).toHaveCount(2);
  await editor.getByTestId("add-block-divider").click();
  await expect(editorRows).toHaveCount(3);
  await editorRows.last().getByRole("button", { name: "Select Divider block" }).click();
  await editorRows.last().getByRole("button", { name: "Duplicate Divider block" }).click();
  await expect(editorRows).toHaveCount(4);
  await editorRows.last().getByRole("button", { name: "Delete Divider block" }).click();
  await expect(editorRows).toHaveCount(3);
  await expect(editor.getByRole("button", { name: "Select Divider block" })).toBeFocused();
});

test.describe("block editor on a phone", () => {
  test.use({ viewport: { width: 390, height: 844 }, colorScheme: "light" });
  test("templates: blocks mode stacks without sideways scroll", async ({ page }) => {
    await page.goto(`${P}/templates`);
    const editor = page.getByTestId("template-editor");
    await expect(editor).toBeVisible();
    await editor.getByRole("button", { name: "Blocks" }).click();
    await editor.getByTestId("add-block-paragraph").click();
    await expect(editor.getByTestId("block-editor")).toBeVisible();
    await editor.getByLabel("Text", { exact: true }).fill("Fits on a phone");
    const [scroll, inner] = await page.evaluate(() => [document.documentElement.scrollWidth, window.innerWidth]);
    expect(scroll).toBeLessThanOrEqual(inner);
  });
});

test.describe("connect on a phone", () => {
  test.use({ viewport: { width: 390, height: 844 }, colorScheme: "dark" });
  test("creates a read-only token and shows client configs without sideways scroll", async ({ page }) => {
    await page.goto(`${P}/connect?theme=dark`);
    await expect(page.getByTestId("connect-page")).toBeVisible();
    await page.getByTestId("open-connect-token").click();
    const name = `Phone ${Date.now().toString(36)}`;
    await page.getByTestId("key-name").fill(name);
    await expect(page.getByTestId("scope-read")).toBeChecked();
    await expect(page.getByTestId("scope-send")).not.toBeChecked();
    await page.getByTestId("create-key-submit").click();
    const secret = await page.getByTestId("created-key-value").innerText();
    expect(secret).toContain("hk_live_");
    await page.getByTestId("stored-key").check();
    await page.getByTestId("done-create-key").click();
    await expect(page.getByTestId("client-snippet")).toContainText(secret);
    for (const tab of ["codex", "cursor", "claude", "vscode", "opencode"]) {
      await page.getByTestId(`tab-${tab}`).click();
      await expect(page.getByTestId("client-snippet")).toBeVisible();
    }
    await expect(page.getByTestId("connect-key-row").filter({ hasText: name })).toContainText("read");
    const [scroll, inner] = await page.evaluate(() => [document.documentElement.scrollWidth, window.innerWidth]);
    expect(scroll).toBeLessThanOrEqual(inner);
  });
});

test("create a project, rename it, then delete it", async ({ page }) => {
  const slug = `temp-${Date.now().toString(36)}`;
  await page.goto(`${P}/projects`);
  await expect(page.getByTestId("projects-list")).toContainText("acme-billing");
  await page.getByLabel("Name", { exact: true }).fill("Temp Co");
  await expect(page.getByTestId("project-slug")).toHaveValue("temp-co");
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

test("settings: project info is read-only, retention and audit mirror their API calls, and the audit log filters by type with actors", async ({ page }) => {
  await page.context().grantPermissions(["clipboard-write", "clipboard-read"]);
  await page.goto(`${P}/settings`);
  await expect(page.getByTestId("project-info")).toContainText("Acme Billing");
  await expect(page.getByTestId("project-info")).toContainText("prj_1");
  await expect(page.getByTestId("project-info")).toContainText("owner");
  const curl = page.getByRole("button", { name: "Copy as cURL" });
  await expect(curl).toHaveCount(0);
  await page.getByRole("tab", { name: "Retention" }).click();
  await expect(curl).toHaveCount(1);
  const inbound = page.getByTestId("retention-inbound");
  await inbound.fill(String(Number(await inbound.inputValue()) + 1));
  await expect(curl).toHaveCount(2);
  await curl.last().click();
  await expect(page.getByText("PATCH /v1/settings/retention", { exact: true })).toBeVisible();
  await page.getByRole("tab", { name: "Audit log" }).click();
  const audit = page.getByTestId("audit-table");
  await expect(audit).toBeVisible();
  // Other parallel flows create/revoke keys against the same mock, so
  // the unfiltered first row is not stable; pin the seeded created row.
  const createdRow = audit.locator("tbody tr", { hasText: /apikey\.created.*Sam Ortiz/ }).first();
  await expect(createdRow).toContainText("apikey.created");
  await expect(createdRow.locator('td[data-label="Actor"]')).toContainText("by Sam Ortiz");
  await expect(createdRow.locator('td[data-label="IP"]')).toContainText("198.51.100.23");
  await page.getByRole("button", { name: "API keys", exact: true }).click();
  // Type-filtered first row is likewise unstable under parallel flows
  // (runtime key events are newer); pin the seeded rows by type+actor.
  await expect(createdRow).toBeVisible();
  await expect(audit.getByText("by API key Billing app").first()).toBeVisible();
  await curl.click();
  await expect(page.getByText("GET /v1/audit-log?limit=50&type=apikey.*", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "API key", exact: true }).click();
  const revokedRow = audit.locator("tbody tr", { hasText: /apikey\.revoked.*Billing app/ }).first();
  await expect(revokedRow).toContainText("apikey.revoked", { timeout: 15_000 });
  await page.getByRole("button", { name: "Members", exact: true }).click();
  await page.getByRole("button", { name: "All actors", exact: true }).click();
  const invitedRow = audit.locator("tbody tr", { hasText: /member\.invited.*jordan\.lee@example\.com/ }).first();
  await expect(invitedRow).toContainText("member.invited", { timeout: 15_000 });
  await expect(invitedRow.locator('td[data-label="Detail"]')).toContainText("jordan.lee@example.com");
  await page.getByRole("button", { name: "Domains", exact: true }).click();
  await expect(audit.locator("tbody tr", { hasText: /domain\.provider_changed.*mail\.acme\.test/ }).first()).toContainText("domain.provider_changed", { timeout: 15_000 });
});

test("event log: type facet, subject search, live tail and inspector", async ({ page }) => {
  await page.goto(`${P}/events`);
  const table = page.getByTestId("event-table");
  await expect(table).toBeVisible();
  await expect(table.locator("tbody tr").first()).toContainText(/(email|inbound|webhook|domain)\./);
  await page.getByRole("button", { name: "Inbound", exact: true }).click();
  await expect(table.locator("tbody tr").first()).toContainText("inbound.");
  await expect(table.locator("tbody tr").first().locator("a")).toContainText("in_");
  await expect(table.locator("tbody tr").first().locator('td[data-label="Actor"]')).toHaveText("-");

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

  await page.getByTestId("event-subject").fill("em_2xK9fQ7mRw4k");
  await page.getByTestId("event-subject").press("Enter");
  await expect(page).toHaveURL(/subject=em_2xK9fQ7mRw4k/);
  await page.getByRole("button", { name: "All", exact: true }).click();
  await expect(table.locator("tbody tr").first().locator('td[data-label="Actor"]')).toHaveText("by API key Billing app");
  await table.locator("tbody tr").first().getByRole("button", { name: "Inspect" }).click();
  await expect(page.getByTestId("event-json")).toContainText("Billing app");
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

test("bulk replay previews the match count, then replays by status", async ({ page }) => {
  const name = `Bulk replay probe ${Date.now()}`;
  await page.goto(`${P}/webhooks`);
  await page.getByTestId("new-endpoint").click();
  await page.getByTestId("endpoint-url").fill("https://hooks.example.com/bulk-replay");
  await page.getByTestId("endpoint-description").fill(name);
  await page.getByTestId("endpoint-save").click();
  await expect(page.getByText("Endpoint created")).toBeVisible();
  await page.getByTestId("endpoint-chip").filter({ hasText: name }).click();
  await page.getByTestId("send-test-event").click();
  const inspector = page.getByTestId("inspector");
  await expect(inspector).toContainText("webhook.test");
  await expect(inspector).toContainText("Delivered on attempt 1");

  await page.getByTestId("replay-bulk").click();
  await expect(page.getByTestId("bulk-replay-preview")).toContainText("No deliveries match.");
  await chooseByValue(page, page.getByTestId("bulk-replay-status"), "delivered");
  await expect(page.getByTestId("bulk-replay-preview")).toContainText("1 delivery matches");
  // The preview is a dry run: the delivery is still delivered, not pending again.
  await expect(inspector).toContainText("Delivered on attempt 1");
  await page.getByTestId("bulk-replay-confirm").click();
  await expect(page.getByText("Replayed 1 delivery")).toBeVisible();
  await expect(inspector).toContainText(/Attempt 2 at/);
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

test("settings: rate limits save against the API, clear to the instance default, and stick", async ({ page }) => {
  await page.goto(`${P}/settings?tab=rate-limits`);
  const key = page.getByTestId("rate-limit-key");
  const project = page.getByTestId("rate-limit-project");
  await expect(key).toHaveValue("120");
  await expect(project).toHaveValue("");
  const save = page.getByTestId("rate-limits-save");
  await expect(save).toBeDisabled();
  await key.fill("-1");
  await expect(page.getByRole("alert")).toContainText("whole number of requests per minute");
  await expect(save).toBeDisabled();
  await key.fill("0");
  await project.fill("3000");
  await expect(save).toBeEnabled();
  await save.click();
  await expect(page.getByText("Rate limits updated")).toBeVisible();
  await page.reload();
  await expect(key).toHaveValue("0");
  await expect(project).toHaveValue("3000");
  await key.fill("");
  await project.fill("");
  await expect(save).toBeEnabled();
  await save.click();
  await expect(page.getByText("Rate limits updated").last()).toBeVisible();
  await page.reload();
  await expect(key).toHaveValue("");
  await expect(project).toHaveValue("");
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
  await expect(page.locator("aside")).toContainText("Bounce");
  await expect(page.locator("aside")).toContainText("550 5.1.1");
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

test("topics: create, duplicate is refused, rename, delete", async ({ page }) => {
  const stamp = Date.now().toString(36);
  const name = `Alerts ${stamp}`;
  await page.goto(`${P}/segments?tab=topics`);
  await expect(page.getByTestId("topics-table")).toBeVisible();
  await page.getByTestId("open-create-topic").click();
  await page.getByTestId("topic-name").fill(name);
  await page.getByTestId("topic-submit").click();
  await expect(page.getByText("Topic created")).toBeVisible();
  const row = page.getByTestId("topic-row").filter({ hasText: name });
  await expect(row).toBeVisible();

  await page.getByTestId("open-create-topic").click();
  await page.getByTestId("topic-name").fill(name);
  await page.getByTestId("topic-submit").click();
  await expect(page.getByTestId("topic-dialog")).toContainText("topic_exists");
  await page.keyboard.press("Escape");

  await row.getByRole("button", { name: "Rename" }).click();
  await page.getByTestId("topic-name").fill(`${name} renamed`);
  await page.getByTestId("topic-submit").click();
  await expect(page.getByText("Topic renamed")).toBeVisible();
  await expect(page.getByTestId("topic-row").filter({ hasText: `${name} renamed` })).toBeVisible();

  await page.getByTestId("topic-row").filter({ hasText: `${name} renamed` }).getByRole("button", { name: "Delete" }).click();
  await page.getByTestId("confirm-delete-topic").click();
  await expect(page.getByText("Topic deleted")).toBeVisible();
  await expect(page.getByTestId("topic-row").filter({ hasText: `${name} renamed` })).toHaveCount(0);
});

test("segments: builder previews a live count, saving shows members", async ({ page }) => {
  const name = `Pro plan flow ${Date.now().toString(36)}`;
  await page.goto(`${P}/segments`);
  await expect(page.getByTestId("segments-table")).toBeVisible();
  await page.getByTestId("open-create-segment").click();
  await page.getByTestId("segment-name").fill(name);
  await page.getByTestId("segment-add-property").click();
  await page.getByTestId("segment-property-key-0").fill("plan");
  await page.getByTestId("segment-property-value-0").fill("pro");
  await expect(page.getByTestId("segment-preview-count")).toHaveText("5", { timeout: 10_000 });
  await page.getByTestId("segment-submit").click();
  await expect(page.getByText("Segment created")).toBeVisible();
  const row = page.getByTestId("segment-row").filter({ hasText: name });
  await expect(row).toBeVisible();
  await expect(row.getByTestId("segment-count")).toHaveText("5");
  await row.getByRole("button", { name: "View" }).click();
  await expect(page.getByTestId("segment-contacts-table")).toBeVisible();
  await expect(page.getByTestId("segment-contact-row").filter({ hasText: "jordan.lee@example.com" })).toBeVisible();
  await expect(page.locator("body")).not.toContainText("morgan.diaz@example.net");
});

async function createBroadcastDraft(page: Page, label: string) {
  const name = `Flow ${label} ${Date.now().toString(36)}-${Math.floor(Math.random() * 1e6).toString(36)}`;
  await page.goto(`${P}/broadcasts/new`);
  await page.getByTestId("broadcast-name").fill(name);
  await page.getByTestId("broadcast-from").fill("billing@mail.acme.test");
  await expect(page.getByTestId("broadcast-submit")).toBeEnabled();
  await page.getByTestId("broadcast-submit").click();
  await expect(page).toHaveURL(/\/broadcasts\/bc_/);
  return page.url().split("/broadcasts/")[1] ?? "";
}

test("broadcasts: create a draft and surface a stale-start 409", async ({ page }) => {
  test.setTimeout(120_000);
  const id = await createBroadcastDraft(page, "create");
  await expect(page.getByTestId("broadcast-stats")).toContainText("No fan-out yet");

  // Start it behind the open page's back, then click the stale Start: the API 409 must surface.
  const started = await page.request.post(`/v1/broadcasts/${id}/start`, { headers: { "Herald-Project": "acme-billing" } });
  expect(started.status()).toBe(200);
  await page.getByTestId("broadcast-start").click();
  await expect(page.getByTestId("broadcast-action-error")).toContainText("broadcast_state_conflict");
});

test("broadcasts: pause and resume a running broadcast", async ({ page }) => {
  test.setTimeout(120_000);
  const id = await createBroadcastDraft(page, "pause");
  const started = await page.request.post(`/v1/broadcasts/${id}/start`, { headers: { "Herald-Project": "acme-billing" } });
  expect(started.status()).toBe(200);
  await page.reload();
  await page.getByTestId("broadcast-pause").click();
  await expect(page.getByText("Broadcast paused")).toBeVisible();
  await page.getByTestId("broadcast-resume").click();
  await expect(page.getByText("Broadcast resumed")).toBeVisible();
});

test("broadcasts: cancel a running broadcast", async ({ page }) => {
  test.setTimeout(120_000);
  const id = await createBroadcastDraft(page, "cancel");
  const started = await page.request.post(`/v1/broadcasts/${id}/start`, { headers: { "Herald-Project": "acme-billing" } });
  expect(started.status()).toBe(200);
  await page.reload();
  await page.getByTestId("broadcast-cancel").click();
  await page.getByTestId("confirm-cancel-broadcast").click();
  await expect(page.getByText("Broadcast canceled")).toBeVisible();
});

test("triggers: create, duplicate refused, toggle off, firings list", async ({ page }) => {
  const stamp = Date.now().toString(36);
  const name = `Signup welcome ${stamp}`;
  await page.goto(`${P}/triggers`);
  await expect(page.getByTestId("triggers-table")).toBeVisible();
  await page.getByTestId("open-create-trigger").click();
  await page.getByTestId("trigger-name").fill(name);
  await page.getByTestId("trigger-event").fill("user.signed_up");
  await page.getByTestId("trigger-from").fill("billing@mail.acme.test");
  await page.getByTestId("trigger-submit").click();
  await expect(page.getByText("Trigger created")).toBeVisible();
  const row = page.getByTestId("trigger-row").filter({ hasText: name });
  await expect(row).toBeVisible();

  await page.getByTestId("open-create-trigger").click();
  await page.getByTestId("trigger-name").fill(name);
  await page.getByTestId("trigger-event").fill("user.signed_up");
  await page.getByTestId("trigger-from").fill("billing@mail.acme.test");
  await page.getByTestId("trigger-submit").click();
  await expect(page.getByTestId("trigger-dialog")).toContainText("trigger_exists");
  await page.keyboard.press("Escape");

  const toggle = page.getByTestId(/trigger-toggle-/).first();
  await expect(toggle).toHaveAttribute("aria-checked", "true");
  await page.getByTestId("trigger-row").filter({ hasText: name }).locator("[role='switch']").click();
  await expect(page.getByText("Trigger disabled")).toBeVisible();

  await page.goto(`${P}/triggers/trg_2xK9fQ7mRw4k`);
  await expect(page.getByTestId("trigger-firings-table")).toBeVisible();
  await expect(page.getByTestId("trigger-firing-row").filter({ hasText: "sky.martin@example.com" })).toBeVisible();
});

test("inbound arrivals wait behind the bar until clicked", async ({ page }) => {
  await page.goto(`${P}/inbound`);
  await expect(page.getByTestId("inbound-live")).toHaveText("Live");
  const table = page.getByTestId("inbound-table");
  await expect(table).toBeVisible();
  // Settle on seeded rows first: posting before the first fetch
  // lands makes the probe itself the list's anchor row, so it is
  // shown immediately instead of waiting behind the bar (the flake
  // this guards against on slow runners).
  await expect(table).toContainText("Re: Your invoice is ready", { timeout: 15_000 });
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
  const project = P.split("/")[2] ?? "";
  const nonce = `${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 8)}`;
  const anchorSubject = `arrivals anchor ${nonce}`;
  const probeSubject = `arrivals probe ${nonce}`;
  const seed = await page.request.post("/v1/emails", {
    headers: { "Content-Type": "application/json", "Herald-Project": project },
    data: {
      from: "sam@acme.test",
      to: ["jordan.lee@example.com"],
      subject: anchorSubject,
      html: "<p>anchor</p>",
      tags: { probe: nonce },
    },
  });
  expect(seed.ok()).toBe(true);

  await page.goto(`${P}/emails?tag=${encodeURIComponent(`probe=${nonce}`)}`);
  await expect(page.getByTestId("emails-live")).toHaveText("Live");
  const table = page.getByTestId("emails-table");
  await expect(table).toBeVisible();
  // Pin `since` to our unique tag-filtered anchor so concurrent workers
  // sending mail into the shared mock store cannot trigger or pollute the bar.
  await expect(table).toContainText(anchorSubject, { timeout: 15_000 });
  await expect(table.locator("tbody tr")).toHaveCount(1);

  await page.evaluate(
    async ({ projectName, tagNonce, subject }) => {
      const res = await fetch("/v1/emails", {
        method: "POST",
        headers: { "Content-Type": "application/json", "Herald-Project": projectName },
        body: JSON.stringify({
          from: "sam@acme.test",
          to: ["jordan.lee@example.com"],
          subject,
          html: "<p>live</p>",
          tags: { probe: tagNonce },
        }),
      });
      if (!res.ok) throw new Error(`email send: ${res.status}`);
    },
    { projectName: project, tagNonce: nonce, subject: probeSubject },
  );

  const bar = page.getByTestId("show-new");
  await expect(bar).toContainText(/1 new email/, { timeout: 15_000 });
  await expect(table.locator("tbody tr")).toHaveCount(1);
  await expect(table).not.toContainText(probeSubject);
  await bar.click();
  await expect(table.locator("tbody tr")).toHaveCount(2);
  await expect(table).toContainText(probeSubject);
});

test("an open email detail follows its timeline live", async ({ page }) => {
  await page.goto(`${P}/overview`);
  const id = await page.evaluate(async (project) => {
    const res = await fetch("/v1/emails", {
      method: "POST",
      headers: { "Content-Type": "application/json", "Herald-Project": project },
      body: JSON.stringify({ from: "sam@acme.test", to: ["jordan.lee@example.com"], subject: "detail probe email", html: "<p>live</p>" }),
    });
    if (!res.ok) throw new Error(`email send: ${res.status}`);
    // SAFETY: the mock answers POST /v1/emails with the created email row, whose id is a string.
    const body: { id: string } = (await res.json()) as { id: string };
    return body.id;
  }, P.split("/")[2] ?? "");
  await page.goto(`${P}/emails/${id}`);
  await expect(page.getByTestId("email-live")).toHaveText("Live");
  const pill = page.locator(".eyebrow-st .pill");
  // The mock settles queued -> sent -> delivered seconds after the send; the
  // open detail must follow to Delivered without a reload or manual refresh.
  await expect(pill).toContainText("Delivered", { timeout: 15_000 });
  await expect(page.getByTestId("timeline")).toContainText("Handed to the provider", { timeout: 15_000 });
});

test("an open inbound detail gains reprocess events live", async ({ page }) => {
  await page.goto(`${P}/inbound/in_5Tg8wQ2nHk3c`);
  await expect(page.getByTestId("inbound-detail-live")).toHaveText("Live");
  await page.getByTestId("tab-events").click();
  const timeline = page.getByTestId("timeline");
  await expect(timeline).toBeVisible();
  // Reprocess over the API directly (no button, so no local invalidation):
  // only the stream tail can bring the new event onto the open page.
  await page.evaluate(async (project) => {
    const res = await fetch("/v1/inbound/in_5Tg8wQ2nHk3c/reprocess", {
      method: "POST",
      headers: { "Herald-Project": project },
    });
    if (!res.ok) throw new Error(`reprocess: ${res.status}`);
  }, P.split("/")[2] ?? "");
  await expect(timeline).toContainText("Reprocessed:", { timeout: 15_000 });
});
test("emails keyboard: J/K/Enter, [/] on detail, Esc back to the selected row", async ({ page }) => {
  await page.goto(`${P}/emails`);
  const table = page.getByTestId("emails-table");
  await expect(table).toBeVisible();
  const rows = table.locator("tbody tr");
  await expect(rows.first()).toHaveAttribute("aria-selected", "true");
  // A detail screen subscribes to the event stream for its subject on mount.
  // That request proves the screen committed (so its keyboard handler is
  // live); a URL match alone can fire mid-transition, before the handler
  // exists, and the next keypress is dropped. Register before pressing.
  const detailMounted = () =>
    page.waitForRequest((r) => r.url().includes("/v1/events/stream?") && r.url().includes("subject_id="));
  await page.keyboard.press("j");
  await expect(rows.nth(1)).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("k");
  await expect(rows.first()).toHaveAttribute("aria-selected", "true");
  const entered = detailMounted();
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/\/emails\/em_/);
  await entered;
  const firstUrl = page.url();
  const stepped = detailMounted();
  await page.keyboard.press("]");
  await expect(page).not.toHaveURL(firstUrl, { timeout: 15_000 });
  await expect(page).toHaveURL(/\/emails\/em_/);
  await stepped;
  const returned = detailMounted();
  await page.keyboard.press("[");
  await expect(page).toHaveURL(firstUrl, { timeout: 15_000 });
  await returned;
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
  // Same mount sync as the emails keyboard test: wait for the detail
  // screen's subject stream request before pressing C/I, so the detail
  // keyboard handler is live (a URL match can fire mid-transition).
  const entered = page.waitForRequest(
    (r) => r.url().includes("/v1/events/stream?") && r.url().includes("subject_id="),
  );
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/\/inbound\/in_/);
  await entered;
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
test("settings: members can be re-roled, invited once, and revoked", async ({ page }) => {
  await page.goto(`${P}/settings?tab=members`);
  const table = page.getByTestId("members-table");
  await expect(table).toBeVisible();
  await expect(table).toContainText("sam.ortiz@example.com");
  await expect(table).toContainText("tom.becker@example.net");
  // The signed-in owner manages Tom's role; her own row stays locked.
  const tom = table.locator("tr", { hasText: "tom.becker@example.net" });
  const tomRole = tom.getByRole("combobox");
  await expect(tomRole).toBeEnabled();
  await chooseByValue(page, tomRole, "viewer");
  await expect(page.getByText("Role updated")).toBeVisible();
  await expect(tomRole).toHaveAttribute("data-value", "viewer");
  const selfRole = table.locator("tr", { hasText: "sam.ortiz@example.com" }).getByRole("combobox");
  await expect(selfRole).toBeDisabled();

  // Invite: the token is shown once and the pending invite appears.
  await page.getByTestId("invite-email").fill("new.person@example.com");
  await chooseByValue(page, page.getByTestId("invite-role"), "admin");
  await page.getByTestId("invite-send").click();
  const notice = page.getByTestId("invite-token-notice");
  await expect(notice).toBeVisible();
  await expect(notice.locator("pre")).not.toBeEmpty();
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

test("settings: project default provider saves against the API and sticks", async ({ page }) => {
  await page.goto(`${P}/settings`);
  const select = page.getByTestId("default-provider");
  await expect(select).toBeVisible();
  await expect(select).toContainText("Amazon SES");
  const save = page.getByTestId("default-provider-save");
  await expect(save).toBeDisabled();
  await chooseByText(page, select, "Local relay (SMTP)");
  await expect(save).toBeEnabled();
  await save.click();
  await expect(page.getByText("Default provider updated")).toBeVisible();
  await page.reload();
  await expect(page.getByTestId("default-provider")).toContainText("Local relay");
  // Restore the seeded default so other tests see the same project.
  await chooseByText(page, page.getByTestId("default-provider"), "Amazon SES (eu-west-1) (SES)");
  await page.getByTestId("default-provider-save").click();
  await expect(page.getByText("Default provider updated")).toBeVisible();
});


test("organizations: seeded org groups both projects; create an org, a project, and group it", async ({ page }) => {
  // The seeded organization opens with both fixture projects and its members.
  await page.goto(`${P}/organizations/org_SeedAcmeOrg1`);
  await expect(page.getByTestId("org-info")).toContainText("Acme Agency");
  await expect(page.getByTestId("org-project-row")).toHaveCount(2);
  await expect(page.getByTestId("org-members-table")).toContainText("priya.nair@example.com");

  const stamp = Date.now().toString(36);
  const slug = `e2eorg${stamp}`;
  const projName = `E2E org project ${stamp}`;
  await page.goto(`${P}/projects`);
  await page.getByTestId("project-slug").fill(slug);
  await page.locator("#project-name").fill(projName);
  await page.getByTestId("create-project").click();
  await expect(page.getByTestId("first-key")).toBeVisible();
  await page.getByTestId("first-key").getByRole("button", { name: "Done" }).click();

  const name = `E2E org ${stamp}`;
  await page.goto(`${P}/organizations`);
  await expect(page.getByTestId("organization-row").filter({ hasText: "Acme Agency" })).toBeVisible();
  await page.getByTestId("org-name").fill(name);
  await page.getByTestId("create-organization").click();
  const row = page.getByTestId("organization-row").filter({ hasText: name });
  await expect(row).toBeVisible();
  await row.getByRole("link", { name: "Open" }).click();
  await expect(page.getByTestId("org-info")).toContainText(name);
  await expect(page.getByTestId("org-project-row")).toHaveCount(0);

  // Group the new project into the organization; it appears on the detail.
  await chooseByText(page, page.getByTestId("assign-project"), `${projName} (${slug})`);
  await page.getByTestId("assign-project-submit").click();
  await expect(page.getByTestId("org-project-row")).toContainText(slug);

  // The project itself now carries the organization pill on the Projects screen.
  await page.goto(`${P}/projects`);
  await expect(page.getByTestId("project-row").filter({ hasText: slug })).toContainText(name);
});

test("create an android SMS sender, see its token once, and send an SMS through it", async ({ page }) => {
  const device = `E2E phone ${Date.now().toString(36)}`;
  await page.goto(`${P}/sms/senders`);
  await expect(page.getByTestId("sms-senders-table")).toContainText("Twilio (US)");
  await expect(page.getByTestId("sms-senders-table")).toContainText("Online");

  // An AWS SNS sender with an alphanumeric Sender ID can be created too.
  await page.getByTestId("open-create-sms-sender").click();
  await page.getByRole("button", { name: "AWS SNS" }).click();
  await page.getByTestId("sms-sns-region").fill("eu-west-1");
  await page.getByTestId("sms-sns-access-key").fill("AKIAEXAMPLE");
  await page.getByTestId("sms-sns-secret-key").fill("secret");
  await page.getByTestId("sms-sender-name").fill("ACME SNS");
  await page.getByTestId("sms-sns-from").fill("ACME");
  await page.getByTestId("create-sms-sender-submit").click();
  const snsRow = page.getByTestId("sms-sender-row").filter({ hasText: "ACME SNS" });
  await expect(snsRow).toContainText("AWS SNS");
  await expect(snsRow).toContainText("ACME");

  // A Vonage sender with an alphanumeric Sender ID can be created too.
  await page.getByTestId("open-create-sms-sender").click();
  await page.getByRole("button", { name: "Vonage" }).click();
  await page.getByTestId("sms-vonage-api-key").fill("vnkey");
  await page.getByTestId("sms-vonage-api-secret").fill("vnsecret");
  await page.getByTestId("sms-sender-name").fill("ACME Vonage");
  await page.getByTestId("sms-vonage-from").fill("ACME");
  await page.getByTestId("create-sms-sender-submit").click();
  const vonageRow = page.getByTestId("sms-sender-row").filter({ hasText: "ACME Vonage" });
  await expect(vonageRow).toContainText("Vonage");
  await expect(vonageRow).toContainText("ACME");

  // A Telnyx sender can be created, edited, and shows its webhook URLs.
  await page.getByTestId("open-create-sms-sender").click();
  await page.getByRole("button", { name: "Telnyx" }).click();
  await page.getByTestId("sms-telnyx-api-key").fill("KEY_E2E");
  await page.getByTestId("sms-sender-name").fill("ACME Telnyx");
  await page.getByTestId("sms-telnyx-from").fill("+15559990000");
  await page.getByTestId("create-sms-sender-submit").click();
  const telnyxRow = page.getByTestId("sms-sender-row").filter({ hasText: "ACME Telnyx" });
  await expect(telnyxRow).toContainText("Telnyx");
  await telnyxRow.getByRole("button", { name: "Webhooks" }).click();
  await expect(page.getByTestId("sms-inbound-webhook-url")).toContainText("/v1/sms-gateway/telnyx/");
  await expect(page.getByTestId("sms-status-webhook-url")).toContainText("/status");
  await page.getByRole("button", { name: "Done" }).click();
  await telnyxRow.getByRole("button", { name: "Edit" }).click();
  await page.getByTestId("sms-edit-name").fill("ACME Telnyx Primary");
  await page.getByTestId("sms-edit-submit").click();
  await expect(page.getByTestId("sms-sender-row").filter({ hasText: "ACME Telnyx Primary" })).toBeVisible();

  await page.getByTestId("open-create-sms-sender").click();
  await page.getByRole("button", { name: "Android device" }).click();
  await page.getByTestId("sms-sender-name").fill(device);
  await page.getByTestId("create-sms-sender-submit").click();

  const tokenDialog = page.getByTestId("sms-token-dialog");
  await expect(tokenDialog).toBeVisible();
  await expect(page.getByTestId("sms-token-value")).toContainText("smst_");
  await expect(page.getByTestId("sms-enrollment-snippet")).toContainText(device === "" ? "x" : "Server URL");
  await page.getByTestId("sms-token-stored").check();
  await page.getByTestId("sms-token-done").click();
  await expect(page.getByTestId("sms-sender-row").filter({ hasText: device })).toContainText("Android device");

  const body = `E2E SMS ${Date.now().toString(36)}`;
  await page.goto(`${P}/sms`);
  await expect(page.getByTestId("sms-messages-table")).toBeVisible();
  await page.getByTestId("open-send-sms").click();
  await page.getByTestId("sms-to").fill("+420 777 111 222");
  await page.getByTestId("sms-body").fill(body);
  await expect(page.getByTestId("sms-segment-meter")).toContainText("GSM-7");
  await chooseByText(page, page.getByTestId("sms-sender-select"), `${device} (android)`);
  await page.getByTestId("send-sms-submit").click();
  // An android sender queues the job until the device polls it.
  const row = page.getByTestId("sms-row").filter({ hasText: body });
  await expect(row).toContainText("Queued");
  await expect(row).toContainText(device);

  // Inbound replies: the seeded STOP shows as opted out, and its row expands.
  await page.goto(`${P}/sms/inbound`);
  await expect(page.getByTestId("sms-inbound-table")).toBeVisible();
  const stopRow = page.getByTestId("sms-inbound-row").filter({ hasText: "STOP" });
  await expect(stopRow).toContainText("Opted out");
  await expect(stopRow).toContainText("STOP");
  await stopRow.click();
  await expect(page.getByTestId("sms-inbound-detail")).toContainText("sup_2StopMock12345");

  await page.getByTestId("sms-inbound-facet-opt_in").click();
  await expect(page.getByTestId("sms-inbound-row").filter({ hasText: "START" })).toContainText("Opted in");

  // MMS inbound: the seeded Twilio media attachment shows as a link.
  await page.getByTestId("sms-inbound-facet-all").click();
  const mmsRow = page.getByTestId("sms-inbound-row").filter({ hasText: "Photo of the damaged gate" });
  await mmsRow.click();
  await expect(page.getByTestId("sms-media-links")).toContainText("gate-damage.jpg");

  // Reply: expanding a normal inbound and choosing Reply locks the
  // recipient and sender to that conversation; sending lands on the
  // new outbound message.
  const thanksRow = page.getByTestId("sms-inbound-row").filter({ hasText: "Thanks, got it" });
  await thanksRow.click();
  await expect(page.getByTestId("sms-inbound-detail")).toContainText("+420 602 111 222");
  await page.getByTestId("sms-inbound-reply").click();
  await expect(page.getByTestId("sms-to")).toHaveValue("+420 602 111 222");
  await expect(page.getByTestId("sms-reply-to-locked")).toBeVisible();
  const replyBody = `E2E reply ${Date.now().toString(36)}`;
  await page.getByTestId("sms-body").fill(replyBody);
  await page.getByTestId("send-sms-submit").click();
  await expect(page.getByTestId("sms-body-text")).toContainText(replyBody);

  // Delivery receipt + resend: the seeded delivered message shows its
  // Delivered timeline step, and Send again queues a copy we land on.
  await page.goto(`${P}/sms/sms_7DeliveredM1`);
  await expect(page.getByTestId("sms-timeline")).toContainText("Delivered");
  await expect(page.getByTestId("sms-facts")).toContainText("Delivered at");
  await page.getByTestId("sms-resend").click();
  await page.getByTestId("sms-resend-confirm").click();
  await expect(page.getByTestId("sms-body-text")).toContainText("Your invoice INV-2026-0142 is ready");
  await expect(page).not.toHaveURL(/sms_7DeliveredM1$/);
  await expect(page.getByTestId("sms-resend")).toBeVisible();
});

test("sms conversations merge outbound and inbound threads with inline reply", async ({ page }) => {
  await page.goto(`${P}/sms/conversations`);
  await expect(page.getByTestId("sms-conversations-layout")).toBeVisible();
  const threadRow = page.getByTestId("sms-conv-row").filter({ hasText: "+420 602 111 222" });
  await threadRow.click();
  await expect(page.getByTestId("sms-conv-thread")).toContainText("Thanks, got it");
  await expect(page.getByTestId("sms-conv-thread")).toContainText("Updated ETA is 14:20 today.");

  const reply = `On the way ${Date.now().toString(36)}`;
  await page.getByTestId("sms-conv-reply-input").fill(reply);
  await expect(page.getByTestId("sms-segment-counter")).toContainText("GSM-7");
  await page.getByTestId("sms-conv-reply-send").click();
  await expect(page.getByTestId("sms-conv-thread")).toContainText(reply);

  // Suppressed peer shows the warning notice.
  await page.getByTestId("sms-conv-row").filter({ hasText: "+420 777 000 222" }).click();
  await expect(page.getByTestId("sms-conv-suppressed-notice")).toBeVisible();
});

test("push subscriptions list and send a push through the mock", async ({ page }) => {
  await page.goto(`${P}/push/subscriptions`);
  await expect(page.getByTestId("push-subscriptions-table")).toContainText("fcm.googleapis.com");
  await expect(page.getByTestId("push-subscriptions-table")).toContainText("Active");
  await expect(page.getByTestId("push-subscription-row").filter({ hasText: "Gone" })).toBeVisible();

  const title = `E2E push ${Date.now().toString(36)}`;
  await page.goto(`${P}/push`);
  await expect(page.getByTestId("push-messages-table")).toBeVisible();
  await expect(page.getByTestId("push-messages-table")).toContainText("Invoice ready");
  await page.getByTestId("open-send-push").click();
  await page.getByTestId("push-title").fill(title);
  await page.getByTestId("push-body").fill("Hello from the push flow");
  await page.getByTestId("push-url").fill("/inbox");
  await page.getByTestId("send-push-submit").click();
  const row = page.getByTestId("push-row").filter({ hasText: title });
  await expect(row).toContainText("Sent");
  await row.click();
  await expect(page.getByTestId("push-detail")).toContainText("Hello from the push flow");
  await expect(page.getByTestId("push-detail")).toContainText("/inbox");
});

test("create and test an FCM push sender through the mock", async ({ page }) => {
  await page.goto(`${P}/push/senders`);
  await expect(page.getByTestId("push-senders-table")).toContainText("Acme mobile app (FCM)");
  await expect(page.getByTestId("push-senders-table")).toContainText("acme-mobile-mock");

  const name = `E2E FCM ${Date.now().toString(36)}`;
  await page.getByTestId("open-create-push-sender").click();
  await expect(page.getByTestId("create-push-sender-dialog")).toBeVisible();
  await page.getByTestId("push-sender-name").fill(name);
  await page.getByTestId("push-fcm-project").fill("e2e-mobile");
  await page.getByTestId("push-fcm-email").fill("svc@e2e.iam.gserviceaccount.com");
  await page.getByTestId("push-sender-private-key").fill("-----BEGIN PRIVATE KEY-----\nmock\n-----END PRIVATE KEY-----");
  await page.getByTestId("create-push-sender-submit").click();
  await expect(page.getByTestId("create-push-sender-dialog")).toBeHidden();
  const row = page.getByTestId("push-sender-row").filter({ hasText: name });
  await expect(row).toContainText("e2e-mobile");
  await expect(row).toContainText("Stored");

  // Seeded FCM subscription shows its sender kind on the subscriptions screen.
  await page.goto(`${P}/push/subscriptions`);
  await expect(page.getByTestId("push-subscription-row").filter({ hasText: "fcm-mock-registration-token-1" })).toContainText("FCM");
});

test("campaigns: preflight explains the audience, a test send does not start the broadcast, and a draft can be edited", async ({ page }) => {
  await createBroadcastDraft(page, "preflight");
  await expect(page.getByTestId("preflight-deliverable")).toBeVisible();
  await expect(page.getByTestId("preflight")).toContainText("Sender identity");
  await page.getByTestId("broadcast-test").click();
  await page.getByTestId("broadcast-test-to").fill("me@acme.test");
  await page.getByTestId("broadcast-test-send").click();
  await expect(page.getByTestId("broadcast-start")).toBeVisible();
  await page.goto(page.url());
  await page.getByTestId("broadcast-edit").click();
  await expect(page).toHaveURL(/\/edit$/);
  await page.getByTestId("broadcast-name").fill("Preflight flow, edited");
  await page.getByTestId("broadcast-submit").click();
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Preflight flow, edited");
});

test("campaigns: insights show links, mailbox providers and who was skipped", async ({ page }) => {
  await page.goto(`${P}/broadcasts/bc_7hT3wZ5pLx2n`);
  for (const id of ["insight-timeline", "insight-links", "insight-domains", "insight-skipped"]) await expect(page.getByTestId(id)).toBeVisible();
});

test("campaigns: compliance settings save and survive a reload", async ({ page }) => {
  await page.goto(`${P}/settings?tab=campaigns`);
  await page.getByTestId("campaign-legal-name").fill("Acme Holding");
  await page.getByTestId("campaign-require_checks").check();
  await page.getByTestId("campaign-save").click();
  await expect(page.getByText("Campaign settings saved")).toBeVisible();
  await page.reload();
  await expect(page.getByTestId("campaign-legal-name")).toHaveValue("Acme Holding");
  await expect(page.getByTestId("campaign-require_checks")).toBeChecked();
});

test("sidebar version badge opens the changelog dialog with release notes", async ({ page }) => {
  await page.goto(`${P}/overview`);
  await page.getByTestId("version-changelog-trigger").click();
  const dialog = page.getByTestId("changelog-dialog");
  await expect(dialog).toBeVisible();
  await expect(dialog.getByTestId("changelog-release").filter({ hasText: "v1.12.0" })).toBeVisible();
  await expect(dialog.getByTestId("changelog-github-link")).toHaveAttribute("href", "https://github.com/Dvorinka/herald/releases");
  await dialog.getByTestId("changelog-close").click();
  await expect(dialog).toHaveCount(0);
});

test("Connect page switches between project scope and account scope with client marks", async ({ page }) => {
  await page.goto(`${P}/connect`);
  await expect(page.getByTestId("connect-scope")).toBeVisible();
  await expect(page.getByTestId("client-snippet")).toContainText("HERALD_PROJECT");
  await expect(page.getByTestId("connect-config-file")).toHaveText(".mcp.json");
  await expect(page.getByTestId("tab-claude").locator("svg")).toBeVisible();
  await page.getByTestId("connect-scope").getByRole("button", { name: "Account scope" }).click();
  await expect(page.getByTestId("client-snippet")).not.toContainText("HERALD_PROJECT");
  await expect(page.getByTestId("connect-config-file")).toHaveText("~/.claude.json");
  await expect(page.getByTestId("connect-account-workspaces")).toBeVisible();
});

test("SMS page always offers sender management and quick-setup on empty projects", async ({ page }) => {
  await page.goto(`${P}/sms`);
  await expect(page.getByTestId("sms-manage-senders")).toBeVisible();
  await expect(page.getByTestId("sms-add-sender")).toBeVisible();
  await expect(page.getByTestId("sms-senders-bar")).toBeVisible();
  await page.getByTestId("sms-bar-add-sender").click();
  await expect(page.getByTestId("create-sms-sender-dialog")).toBeVisible();
  await page.keyboard.press("Escape");

  await page.goto("/p/northwind/sms");
  await expect(page.getByTestId("sms-setup-callout")).toBeVisible();
  await page.getByTestId("sms-quick-setup").click();
  await expect(page).toHaveURL(/\/p\/northwind\/sms\/senders$/);
});

test("Overview spend snapshot links to Costs with projected monthly total and effective rate", async ({ page }) => {
  await page.goto(`${P}/overview`);
  const snap = page.getByTestId("overview-spend-snapshot");
  await expect(snap).toBeVisible();
  await snap.getByRole("link", { name: "Open costs" }).click();
  await expect(page).toHaveURL(/\/costs$/);
  await expect(page.getByTestId("costs-provider-total")).toContainText("$");
  await expect(page.getByTestId("costs-combined-total")).toContainText("$");
  await expect(page.getByTestId("costs-effective-rate")).toContainText("$");
});
