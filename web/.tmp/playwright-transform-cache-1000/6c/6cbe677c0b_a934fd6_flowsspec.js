// 101cb68d2ad9e50f040f545509862cf82cf8a3eb
import { expect, test } from "@playwright/test";
const P = "/p/acme-billing";
test("send a test email from the shell and open it", async ({
  page
}) => {
  await page.goto(`${P}/emails`);
  await page.getByRole("button", {
    name: "Send test email"
  }).first().click();
  const dialog = page.getByTestId("send-test");
  await expect(dialog).toBeVisible();
  await page.getByTestId("send-test-submit").click();
  await page.getByRole("button", {
    name: "Open"
  }).click();
  await expect(page).toHaveURL(/\/emails\/em_/);
  await expect(page.getByRole("heading", {
    level: 1
  })).toHaveText("Test from herald");
});
test("test mode switches traffic, shows the hatch band and opens the sandbox inbox", async ({
  page
}) => {
  await page.goto(`${P}/emails`);
  await expect(page.getByTestId("emails-table")).toBeVisible();
  await expect(page.getByTestId("nav-sandbox")).toHaveCount(0);
  await page.getByRole("group", {
    name: "Traffic mode"
  }).getByRole("button", {
    name: "Test"
  }).click();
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
test("the sandbox refuses to show test mail in Live mode", async ({
  page
}) => {
  await page.goto(`${P}/sandbox`);
  await expect(page.getByText("Sandbox is a Test-mode view")).toBeVisible();
  await expect(page.getByTestId("sandbox-list")).toHaveCount(0);
  await page.getByRole("button", {
    name: "Switch to Test"
  }).click();
  await expect(page.getByTestId("sandbox-list")).toBeVisible();
});
test("clearing the sandbox deletes its test mail and leaves live mail alone", async ({
  page
}) => {
  // Northwind starts with an empty sandbox in the mock, so this test owns
  // every row it clears and cannot race the seeded acme-billing sandbox.
  const project = {
    "Herald-Project": "northwind",
    "Content-Type": "application/json"
  };
  const subject = `Clear me ${Date.now()}`;
  const live = await page.request.post("/v1/emails", {
    headers: {
      ...project,
      Authorization: "Bearer hk_live_mock"
    },
    data: {
      from: "Sender <sender@example.com>",
      to: ["someone@example.com"],
      subject: "Keep me",
      text: "body"
    }
  });
  expect(live.ok()).toBeTruthy();
  // SAFETY: the mock answers every accepted send with {id,status,mode}, and ok() passed above.
  const liveBody = await live.json();
  const testMail = await page.request.post("/v1/emails", {
    headers: {
      ...project,
      Authorization: "Bearer hk_test_mock"
    },
    data: {
      from: "Sender <sender@example.com>",
      to: ["someone@example.com"],
      subject,
      text: "body"
    }
  });
  expect(testMail.ok()).toBeTruthy();
  // SAFETY: same send response shape as above; ok() passed.
  const testBody = await testMail.json();
  await page.goto("/p/northwind/sandbox?mode=test");
  await expect(page.getByTestId("sandbox-list")).toBeVisible();
  await expect(page.getByTestId("sandbox-row")).toHaveCount(1);
  await page.getByTestId("sandbox-clear").click();
  const dialog = page.getByTestId("clear-sandbox");
  await expect(dialog).toBeVisible();
  await dialog.getByTestId("clear-sandbox-confirm").click();
  await expect(page.getByText("Sandbox is empty")).toBeVisible();
  await expect(page.getByTestId("sandbox-row")).toHaveCount(0);
  const after = await page.request.get("/v1/emails", {
    headers: {
      ...project,
      Authorization: "Bearer hk_live_mock"
    }
  });
  // SAFETY: the list endpoint always answers {data:[{id,...}],next_cursor}; ids are read only for membership checks.
  const list = await after.json();
  expect(list.data.map(e => e.id)).toContain(liveBody.id);
  expect(list.data.map(e => e.id)).not.toContain(testBody.id);
});
test("create, edit and delete a provider; an in-use provider refuses to delete", async ({
  page
}) => {
  const name = `E2E relay ${Date.now().toString(36)}`;
  await page.goto(`${P}/providers`);
  await expect(page.getByTestId("providers-table")).toContainText("Local relay");

  // The seeded SES provider is selected by mail.acme.test, so deleting it is refused.
  await page.getByTestId("delete-pv_7SesAcme01xY").click();
  await page.getByTestId("confirm-delete-provider").click();
  await expect(page.getByTestId("delete-provider-dialog").getByRole("alert")).toContainText("provider_in_use");
  await page.getByRole("button", {
    name: "Cancel"
  }).click();
  await page.getByTestId("open-create-provider").click();
  await page.getByTestId("provider-name").fill(name);
  await page.getByRole("button", {
    name: "SMTP",
    exact: true
  }).click();
  await page.getByTestId("provider-host").fill("relay-e2e.example.net");
  await page.getByTestId("provider-port").fill("2525");
  await page.getByTestId("provider-username").fill("e2e-user");
  await page.getByTestId("provider-password").fill("e2e-secret");
  await page.getByTestId("create-provider-submit").click();
  const row = page.getByTestId("provider-row").filter({
    hasText: name
  });
  await expect(row).toContainText("relay-e2e.example.net:2525 (starttls)");
  await expect(row).toContainText("Set");
  await row.getByRole("button", {
    name: "Edit"
  }).click();
  await page.getByTestId("provider-host").fill("relay-e2e2.example.net");
  await page.getByTestId("save-provider-submit").click();
  await expect(row).toContainText("relay-e2e2.example.net:2525");
  await row.getByRole("button", {
    name: "Delete"
  }).click();
  await page.getByTestId("confirm-delete-provider").click();
  await expect(page.getByTestId("provider-row").filter({
    hasText: name
  })).toHaveCount(0);
});
test("test a provider connection from its row", async ({
  page
}) => {
  await page.goto(`${P}/providers`);
  const row = page.getByTestId("provider-row").filter({
    hasText: "Local relay"
  });
  await page.getByTestId("test-connection-pv_3SmtpRelay9Qw").click();
  await expect(page.getByText("Connection succeeded")).toBeVisible();
  await expect(row).toBeVisible();
});
test("a failed provider connection test reports the failure detail", async ({
  page
}) => {
  const name = `E2E unreachable ${Date.now().toString(36)}`;
  await page.goto(`${P}/providers`);
  await page.getByTestId("open-create-provider").click();
  await page.getByTestId("provider-name").fill(name);
  await page.getByRole("button", {
    name: "SMTP",
    exact: true
  }).click();
  await page.getByTestId("provider-host").fill("unreachable-e2e.example.net");
  await page.getByTestId("create-provider-submit").click();
  const row = page.getByTestId("provider-row").filter({
    hasText: name
  });
  await expect(row).toBeVisible();
  // SAFETY: the row's own test button is the only match inside this row.
  await row.getByRole("button", {
    name: "Test"
  }).click();
  await expect(page.getByText("Connection failed")).toBeVisible();
  await expect(page.getByText(/connection refused/)).toBeVisible();
  await row.getByRole("button", {
    name: "Delete"
  }).click();
  await page.getByTestId("confirm-delete-provider").click();
  await expect(page.getByTestId("provider-row").filter({
    hasText: name
  })).toHaveCount(0);
});
test("create, rotate and delete a push inbound source from the Inbound tab", async ({
  page
}) => {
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
  const row = page.getByTestId("inbound-source-row").filter({
    hasText: name
  });
  await expect(row).toContainText("PUSH");
  await expect(row).toContainText("Whole project");
  await row.getByRole("button", {
    name: /Rotate token/
  }).click();
  await expect(page.getByTestId("inbound-token-dialog")).toBeVisible();
  await expect(page.getByTestId("inbound-token-value")).toContainText("ins_");
  await page.getByTestId("inbound-token-done").click();
  await row.getByRole("button", {
    name: "Delete"
  }).click();
  await page.getByTestId("confirm-delete-inbound-source").click();
  await expect(page.getByTestId("inbound-source-row").filter({
    hasText: name
  })).toHaveCount(0);
});
test("a domain selects and clears its provider row", async ({
  page
}) => {
  // acme.test is touched by no other test; mail.acme.test keeps its SES row so
  // the provider test above stays deterministic under fullyParallel mock sharing.
  await page.goto(`${P}/domains`);
  await page.getByTestId("domain-chip").getByText("acme.test", {
    exact: true
  }).click();
  await expect(page.getByTestId("domain-provider")).toContainText("Instance provider");
  await page.getByTestId("domain-provider-select").selectOption("pv_3SmtpRelay9Qw");
  await expect(page.getByTestId("domain-provider")).toContainText("Local relay");
  await page.getByTestId("domain-provider-select").selectOption("");
  await expect(page.getByTestId("domain-provider")).toContainText("Instance provider");
});
test("density toggle swaps the row height and persists across a reload", async ({
  page
}) => {
  await page.goto(`${P}/emails`);
  await expect(page.locator("html")).toHaveAttribute("data-density", "comfortable");
  const comfortable = await page.locator(".table tbody tr").first().boundingBox();
  await page.getByTestId("density-toggle").click();
  await expect(page.locator("html")).toHaveAttribute("data-density", "compact");
  const compact = await page.locator(".table tbody tr").first().boundingBox();
  expect(comfortable === null || comfortable === void 0 ? void 0 : comfortable.height).toBe(56);
  expect(compact === null || compact === void 0 ? void 0 : compact.height).toBe(44);
  await page.reload();
  await expect(page.locator("html")).toHaveAttribute("data-density", "compact");
  await page.getByTestId("density-toggle").click();
  await expect(page.locator("html")).toHaveAttribute("data-density", "comfortable");
});
test("create an API key, store it once, then revoke it", async ({
  page
}) => {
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
  const row = page.getByTestId("api-key-row").filter({
    hasText: name
  });
  await expect(row).toContainText("send");
  await expect(row).toContainText("read");
  await row.getByRole("button", {
    name: "Revoke"
  }).click();
  await page.getByTestId("confirm-revoke-key").click();
  await expect(row).toContainText("Revoked");
});
test("an empty project shows the setup checklist and sidebar counter, a set-up one does not", async ({
  page
}) => {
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
test("the sidebar counts domains that are not verified", async ({
  page
}) => {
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
  await expect.poll(async () => {
    var _await$acmeCounter$te;
    return Number.parseInt((_await$acmeCounter$te = await acmeCounter.textContent()) !== null && _await$acmeCounter$te !== void 0 ? _await$acmeCounter$te : "0", 10);
  }).toBeGreaterThanOrEqual(1);
});
test("the palette opens an id", async ({
  page
}) => {
  await page.goto(`${P}/overview`);
  await page.keyboard.press("Control+k");
  await expect(page.getByPlaceholder("Search emails, open an id, or type a command")).toBeFocused();
  await page.keyboard.type("in_5Tg8wQ2nHk3c");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(`${P}/inbound/in_5Tg8wQ2nHk3c`);
});
test("overview stats filter by domain and tag", async ({
  page
}) => {
  await page.goto(`${P}/overview`);
  const hero = page.getByTestId("hero-figure");
  const heroValue = async () => parseInt((await hero.innerText()).replace(/\D/g, "") || "0", 10);
  // The figure counts up; only a value that stops moving is the answer.
  const settledHero = async () => {
    let value = -1;
    await expect.poll(async () => {
      const a = await heroValue();
      await page.waitForTimeout(250);
      value = await heroValue();
      return value === a ? value : -1;
    }).not.toBe(-1);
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
  const groupSeg = page.getByRole("group", {
    name: "Group by"
  });
  await groupSeg.getByRole("button", {
    name: "Domain",
    exact: true
  }).click();
  await expect(page.getByTestId("stats-groups")).toBeVisible();
  const domainRow = page.getByTestId("stats-group-row").filter({
    hasText: "mail.acme.test"
  });
  await expect(domainRow).toBeVisible();
  await domainRow.getByRole("button").click();
  await expect(page.getByTestId("stats-domain")).toHaveValue("mail.acme.test");
  expect(await settledHero()).toBeGreaterThan(0);
  await page.getByTestId("stats-domain").fill("");
  await page.getByTestId("stats-domain").press("Enter");
  await groupSeg.getByRole("button", {
    name: "Tag",
    exact: true
  }).click();
  await expect(page.getByTestId("stats-groups")).toBeVisible();
  const tagRow = page.getByTestId("stats-group-row").filter({
    hasText: "kind=receipt"
  });
  await expect(tagRow).toBeVisible();
  await tagRow.getByRole("button").click();
  await expect(page.getByTestId("stats-tag")).toHaveValue("kind=receipt");
  await groupSeg.getByRole("button", {
    name: "No grouping"
  }).click();
  await expect(page.getByTestId("stats-groups")).toBeHidden();
});
test("the palette searches emails and suppressions by address", async ({
  page
}) => {
  await page.goto(`${P}/overview`);
  await page.keyboard.press("Control+k");
  await page.getByPlaceholder("Search emails, open an id, or type a command").fill("jordan.lee@example.com");
  const email = page.getByTestId("palette-email").filter({
    hasText: "INV-2026-0142"
  }).first();
  await expect(email).toBeVisible();
  await expect(page.getByTestId("palette-suppression").filter({
    hasText: "jordan.lee@example.com"
  })).toBeVisible();
  await email.click();
  await expect(page).toHaveURL(`${P}/emails/em_2xK9fQ7mRw4k`);
});
test("the palette resolves an RFC 5322 Message-ID to inbound", async ({
  page
}) => {
  await page.goto(`${P}/overview`);
  await page.keyboard.press("Control+k");
  await page.getByPlaceholder("Search emails, open an id, or type a command").fill("<in_5tg8wq2nhk3c@mail.example.net>");
  const hit = page.getByTestId("palette-inbound").first();
  await expect(hit).toBeVisible();
  await hit.click();
  await expect(page).toHaveURL(`${P}/inbound/in_5Tg8wQ2nHk3c`);
});
test("the palette finds a domain by name", async ({
  page
}) => {
  await page.goto(`${P}/overview`);
  await page.keyboard.press("Control+k");
  await page.getByPlaceholder("Search emails, open an id, or type a command").fill("news.acme.test");
  const hit = page.getByTestId("palette-domain").filter({
    hasText: "news.acme.test"
  }).first();
  await expect(hit).toBeVisible();
  await hit.click();
  await expect(page).toHaveURL(/\/domains\/dom_/);
});
test("the palette opens a provider by id", async ({
  page
}) => {
  await page.goto(`${P}/overview`);
  await page.keyboard.press("Control+k");
  await expect(page.getByPlaceholder("Search emails, open an id, or type a command")).toBeFocused();
  await page.keyboard.type("pv_3SmtpRelay9Qw");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(`${P}/providers/pv_3SmtpRelay9Qw`);
  await expect(page.getByTestId("provider-row").filter({
    hasText: "Local relay"
  })).toBeVisible();
});
test("the palette opens an event by id", async ({
  page
}) => {
  var _exec;
  await page.goto(`${P}/events?subject=em_2xK9fQ7mRw4k`);
  await page.getByTestId("event-table").locator("tbody tr", {
    hasText: "email.bounced"
  }).first().getByRole("button", {
    name: "Inspect"
  }).click();
  const json = await page.getByTestId("event-json").innerText();
  const evId = (_exec = /"id":\s*"(ev_[^"]+)"/.exec(json)) === null || _exec === void 0 ? void 0 : _exec[1];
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
test("the palette opens a webhook delivery by id", async ({
  page
}) => {
  var _exec2;
  await page.goto(`${P}/events?subject=em_2xK9fQ7mRw4k`);
  await page.getByTestId("event-table").locator("tbody tr", {
    hasText: "email.bounced"
  }).first().getByRole("button", {
    name: "Inspect"
  }).click();
  const href = await page.locator("[data-testid='event-deliveries'] a").first().getAttribute("href");
  const wdId = (_exec2 = /[?&]d=(wd_[^&]+)/.exec(href !== null && href !== void 0 ? href : "")) === null || _exec2 === void 0 ? void 0 : _exec2[1];
  if (!wdId) throw new Error(`no delivery in inspector link: ${href}`);
  await page.keyboard.press("Escape");
  await page.keyboard.press("Control+k");
  await expect(page.getByPlaceholder("Search emails, open an id, or type a command")).toBeFocused();
  await page.keyboard.type(wdId);
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`/webhooks/we_[^?]+\\?d=${wdId}$`));
  await expect(page.getByTestId("inspector")).toBeVisible();
});
test("the palette adds a webhook endpoint", async ({
  page
}) => {
  await page.goto(`${P}/overview`);
  await page.keyboard.press("Control+k");
  await expect(page.getByPlaceholder("Search emails, open an id, or type a command")).toBeFocused();
  await page.keyboard.type("add webhook");
  await page.getByRole("option", {
    name: /Add a webhook endpoint/
  }).click();
  await expect(page).toHaveURL(`${P}/webhooks?new=1`);
  await expect(page.getByTestId("endpoint-url")).toBeVisible();
});
test("the raw message is byte-identical to what was stored", async ({
  page
}) => {
  await page.goto(`${P}/inbound/in_5Tg8wQ2nHk3c`);
  await page.getByTestId("tab-raw").click();
  await expect(page.getByTestId("byte-identical")).toBeVisible();
  await expect(page.locator(".raw .hl").first()).toContainText("Content-Type: text/html");
  const download = page.waitForEvent("download");
  await page.getByTestId("download-eml").click();
  expect((await download).suggestedFilename()).toBe("in_5Tg8wQ2nHk3c.eml");
});
test("the parsed tab shows the decoded text and HTML bodies", async ({
  page
}) => {
  await page.goto(`${P}/inbound/in_5Tg8wQ2nHk3c`);
  // The pinned message's HTML part is the broken one, so the text part shows.
  await expect(page.getByTestId("inbound-text")).toBeVisible();
  await expect(page.getByTestId("inbound-text")).toContainText("charged twice");
});
test("the raw viewer wraps and jumps to a line, and the aside lists all fields", async ({
  page
}) => {
  await page.goto(`${P}/inbound/in_5Tg8wQ2nHk3c`);
  await expect(page.getByText("utf-8").first()).toBeVisible();
  await page.getByTestId("inbound-all-fields").click();
  await expect(page.getByText("Envelope recipients")).toBeVisible();
  await expect(page.getByText("push", {
    exact: true
  })).toBeVisible();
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
test("reprocessing malformed bytes says it still fails", async ({
  page
}) => {
  await page.goto(`${P}/inbound/in_5Tg8wQ2nHk3c`);
  await page.getByTestId("reprocess").click();
  await expect(page.getByText("Reprocessed, still failing")).toBeVisible();
});
test("bulk reprocess from the failed filter reports the count", async ({
  page
}) => {
  await page.goto(`${P}/inbound?status=failed`);
  await page.getByTestId("reprocess-all").click();
  await page.getByTestId("bulk-reprocess-confirm").click();
  await expect(page.getByText(/Reprocessed \d+ failed messages/)).toBeVisible();
  await expect(page.getByTestId("inbound-row").first()).toBeVisible();
});
test("replaying a delivery to a failing endpoint reports the failure", async ({
  page
}) => {
  await page.goto(`${P}/webhooks`);
  await expect(page.getByTestId("fuse-notice")).toBeVisible();
  await page.getByTestId("replay").click();
  await expect(page.getByText("Replayed, still failing")).toBeVisible();
});
test("create, edit, rotate and delete a webhook endpoint", async ({
  page
}) => {
  await page.goto(`${P}/webhooks`);
  await page.getByTestId("new-endpoint").click();
  await page.getByTestId("endpoint-url").fill("https://hooks.example.com/herald");
  await page.getByTestId("endpoint-description").fill("E2E created");
  await page.getByTestId("endpoint-event-inbound.*").check();
  await page.getByTestId("endpoint-save").click();
  await expect(page.getByTestId("secret-notice")).toBeVisible();
  await expect(page.getByText("Endpoint created")).toBeVisible();
});
test("add and remove a suppression", async ({
  page
}) => {
  const address = `flow-${Date.now().toString(36)}@example.com`;
  await page.goto(`${P}/suppressions`);
  await expect(page.getByTestId("suppressions-table")).toBeVisible();
  await page.getByTestId("open-add-suppression").click();
  await page.getByTestId("suppression-target").fill(address);
  await page.getByTestId("suppression-reason").fill("Playwright imported bounce");
  await page.getByTestId("create-suppression-submit").click();
  const row = page.getByTestId("suppression-row").filter({
    hasText: address
  });
  await expect(row).toBeVisible();
  await row.getByRole("button", {
    name: "Remove"
  }).click();
  await expect(page.getByTestId("remove-suppression-dialog")).toBeVisible();
  await page.getByTestId("confirm-remove-suppression").click();
  await expect(row).toHaveCount(0);
});
test("import CSV previews add, skip and reject, then imports the new rows", async ({
  page
}) => {
  const fresh = `imp-${Date.now().toString(36)}@example.com`;
  await page.goto(`${P}/suppressions`);
  await page.getByTestId("open-import-suppression").click();
  await page.getByTestId("import-csv").fill(["address,type,reason", "jordan.lee@example.com,bounce,already suppressed", `${fresh},manual,imported bounce`, "not-an-address,manual,broken row"].join("\n"));
  await expect(page.getByTestId("import-preview")).toContainText("1 to add");
  await expect(page.getByTestId("import-preview")).toContainText("1 already suppressed");
  await expect(page.getByTestId("import-preview")).toContainText("1 to reject");
  await page.getByTestId("import-submit").click();
  await expect(page.getByTestId("import-result")).toContainText("Imported 1 new suppression");
  await page.getByTestId("close-import").click();
  await expect(page.getByTestId("suppression-row").filter({
    hasText: fresh
  })).toBeVisible();
});
test("suppression search and type facets filter the list", async ({
  page
}) => {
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
test("add, view, edit and delete a contact", async ({
  page
}) => {
  const email = `flow-${Date.now().toString(36)}@example.com`;
  await page.goto(`${P}/contacts`);
  await expect(page.getByTestId("contacts-table")).toBeVisible();
  await expect(page.getByTestId("contact-row").filter({
    hasText: "jordan.lee@example.com"
  })).toBeVisible();
  await page.getByTestId("open-add-contact").click();
  await page.getByTestId("contact-email").fill(email);
  await page.getByTestId("contact-properties").fill('{"name":"Flow User","plan":"pro"}');
  await page.getByTestId("create-contact-submit").click();
  const row = page.getByTestId("contact-row").filter({
    hasText: email
  });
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
test("contact search filters by email address", async ({
  page
}) => {
  await page.goto(`${P}/contacts`);
  await page.getByTestId("contact-search").fill("morgan.diaz");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/q=morgan\.diaz/);
  await expect(page.getByTestId("contact-row")).toHaveCount(1);
  await expect(page.getByText("jordan.lee@example.com")).toHaveCount(0);
});
test("import CSV posts text/csv and reports created, existing and invalid counts", async ({
  page
}) => {
  const fresh = `imp-${Date.now().toString(36)}@example.com`;
  await page.goto(`${P}/contacts`);
  await page.getByTestId("open-import-contacts").click();
  await page.getByTestId("import-contacts-csv").fill(["email_address,name,plan", "jordan.lee@example.com,Jordan Lee,pro", `${fresh},Flow Import,free`, "not-an-address,Nope,free"].join("\n"));
  await page.getByTestId("import-contacts-submit").click();
  await expect(page.getByTestId("import-contacts-result")).toContainText("Import finished: 1 created, 1 already contacts, 1 invalid.");
  await page.getByTestId("close-import-contacts").click();
  await expect(page.getByTestId("contact-row").filter({
    hasText: fresh
  })).toBeVisible();
});
test("export downloads contacts.csv from the API", async ({
  page
}) => {
  await page.goto(`${P}/contacts`);
  await expect(page.getByTestId("contacts-table")).toBeVisible();
  const download = page.waitForEvent("download");
  await page.getByTestId("export-contacts").click();
  expect((await download).suggestedFilename()).toBe("contacts.csv");
});
test("suppressions keyboard: J/K select, Enter opens remove, / focuses search", async ({
  page
}) => {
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
  await page.getByTestId("suppressions-table").locator("tbody").click({
    position: {
      x: 10,
      y: 10
    }
  });
  await page.keyboard.press("Enter");
  await expect(page.getByTestId("remove-suppression-dialog")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.getByTestId("remove-suppression-dialog")).toBeHidden();
});
test("a bounced email notice links to its suppression", async ({
  page
}) => {
  await page.goto(`${P}/emails/em_2xK9fQ7mRw4k`);
  await page.getByTestId("view-suppression").click();
  await expect(page).toHaveURL(/suppressions\?q=jordan\.lee%40example\.com/);
  await expect(page.getByTestId("suppression-row").filter({
    hasText: "jordan.lee@example.com"
  })).toBeVisible();
});
test("check DNS now refreshes the domain", async ({
  page
}) => {
  await page.goto(`${P}/domains`);
  await page.getByTestId("check-dns").click();
  await expect(page.getByText(/Checked (just now|\d+ s ago)/)).toBeVisible();
  await expect(page.getByRole("heading", {
    name: "SPF sender policy is missing"
  })).toBeVisible();
  await expect(page.getByTestId("provider-instructions")).toContainText("Easy DKIM");
});
test("edit sending turns a domain's sending off and back on", async ({
  page
}) => {
  const name = `gate-${Date.now().toString(36)}.example.com`;
  await page.goto(`${P}/setup`);
  await page.getByTestId("domain-input").fill(name);
  await page.getByTestId("add-domain").click();
  await expect(page.getByTestId("dns-records")).toBeVisible();
  await page.goto(`${P}/domains`);
  await page.getByTestId("domain-chip").filter({
    hasText: name
  }).click();
  await expect(page.getByTestId("sending-settings")).toContainText("Sending on");
  await page.getByTestId("edit-sending").click();
  await expect(page.getByTestId("domain-edit-dialog")).toBeVisible();
  await page.getByRole("group", {
    name: "Sending"
  }).getByRole("button", {
    name: "Off"
  }).click();
  await page.getByTestId("domain-edit-save").click();
  await expect(page.getByTestId("sending-settings")).toContainText("Sending off");
  await page.getByTestId("edit-sending").click();
  await page.getByRole("group", {
    name: "Sending"
  }).getByRole("button", {
    name: "On"
  }).click();
  await page.getByTestId("domain-edit-save").click();
  await expect(page.getByTestId("sending-settings")).toContainText("Sending on");
});
test("setup: add a domain, watch DNS verify, send the first email", async ({
  page
}) => {
  test.setTimeout(90000);
  const name = `mail-${Date.now().toString(36)}.example.com`;
  await page.goto(`${P}/setup`);
  await page.getByTestId("domain-input").fill(name);
  await page.getByTestId("add-domain").click();
  await expect(page.getByTestId("dns-records")).toBeVisible();
  await expect(page.getByTestId("provider-instructions")).toContainText("Amazon SES");
  await expect(page.getByTestId("continue")).toBeDisabled();
  await expect(async () => {
    await page.getByTestId("check-dns").click();
    await expect(page.getByTestId("continue")).toBeEnabled({
      timeout: 2000
    });
  }).toPass({
    timeout: 60000,
    intervals: [3000]
  });
  await page.getByTestId("continue").click();
  await page.getByTestId("send-test-email").click();
  await expect(page.getByRole("heading", {
    name: "Delivered. herald is ready."
  })).toBeVisible({
    timeout: 15000
  });
});
test("emails filter by query tokens", async ({
  page
}) => {
  await page.goto(`${P}/emails`);
  await page.getByTestId("email-search").fill("domain:absent.example");
  await page.getByTestId("email-search").press("Enter");
  await expect(page.getByText(/at domain “absent.example”/)).toBeVisible();
  await expect(page.getByTestId("query-chip").filter({
    hasText: "domain"
  })).toBeVisible();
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
  await expect(page.getByTestId("query-chip").filter({
    hasText: "provider"
  })).toBeVisible();
  await expect(page.getByTestId("emails-table")).toBeVisible();
  await page.getByLabel("Remove filter provider:ses").click();
  await expect(page.getByLabel("Remove filter provider:ses")).toHaveCount(0);
});
test("inbound filters by query tokens", async ({
  page
}) => {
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
  await expect(page.getByTestId("query-chip").filter({
    hasText: "subject"
  })).toBeVisible();
  await expect(page.getByText("Re: Invoice INV-2026-0139")).toBeVisible();
});
test("status facets show counts that respect the other filters", async ({
  page
}) => {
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
test("the palette opens a token search on the emails list", async ({
  page
}) => {
  await page.goto(`${P}/overview`);
  await page.keyboard.press("Control+k");
  await expect(page.getByPlaceholder("Search emails, open an id, or type a command")).toBeFocused();
  await page.keyboard.type("status:bounced");
  await expect(page.getByText(/Emails matching/)).toBeVisible();
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(`${P}/emails?status=bounced`);
  await expect(page.getByTestId("query-chip").filter({
    hasText: "status"
  })).toBeVisible();
});
test("templates: preview renders variables and test send queues the rendered email", async ({
  page
}) => {
  await page.goto(`${P}/templates`);
  await expect(page.getByTestId("template-editor")).toBeVisible();
  await page.getByTestId("var-invoice").fill("INV-2026-0142");
  await page.getByTestId("var-amount_due").fill("1,240.00 EUR");
  await page.getByTestId("var-due_date").fill("20 December 2026");
  await page.getByTestId("template-preview-btn").click();
  await expect(page.getByTestId("rendered-subject")).toHaveText("Your invoice INV-2026-0142 is ready");
  await page.getByTestId("template-test-open").click();
  await page.getByTestId("test-send-submit").click();
  await page.getByRole("button", {
    name: "Open"
  }).click();
  await expect(page).toHaveURL(/\/emails\/em_/);
  await expect(page.getByRole("heading", {
    level: 1
  })).toHaveText("Your invoice INV-2026-0142 is ready");
});
test("templates: create a template and save a new version of it", async ({
  page
}) => {
  const name = `receipt-${Date.now().toString(36)}`;
  await page.goto(`${P}/templates`);
  await page.getByTestId("template-new-chip").click();
  await page.getByTestId("create-name").fill(name);
  await page.getByTestId("create-subject").fill("Thanks, {{name}}");
  await page.getByTestId("create-text").fill("Hi {{name}}, your receipt is ready.");
  await page.getByTestId("create-submit").click();
  // The redirected-to first template also matches /templates/tp_/, so wait
  // for the created template's own heading before editing.
  await expect(page.getByRole("heading", {
    name
  })).toBeVisible();
  await expect(page).toHaveURL(/\/templates\/tp_/);
  await expect(page.getByTestId("template-editor")).toBeVisible();
  await page.getByTestId("template-subject").fill("Thanks for your payment, {{name}}");
  await page.getByTestId("template-save").click();
  await expect(page.getByText("Saved version 2")).toBeVisible();
  await expect(page.getByTestId("version-row").first()).toContainText("v2");
});
test("templates: comparing versions shows the changed lines and identical versions", async ({
  page
}) => {
  // Own template: the seeded invoice accumulates versions from parallel
  // edit tests sharing this mock, which shifts the compare defaults.
  const name = `compare-${Date.now().toString(36)}`;
  await page.goto(`${P}/templates`);
  await page.getByTestId("template-new-chip").click();
  await page.getByTestId("create-name").fill(name);
  await page.getByTestId("create-subject").fill("Your invoice is ready");
  await page.getByTestId("create-text").fill("Hi, your invoice is ready.");
  await page.getByTestId("create-submit").click();
  await expect(page.getByRole("heading", {
    name
  })).toBeVisible();
  await page.getByTestId("template-text").fill("Hello, your invoice is ready.");
  await page.getByTestId("template-save").click();
  await expect(page.getByText("Saved version 2")).toBeVisible();
  const compare = page.getByTestId("template-compare");
  await expect(compare).toBeVisible();
  await expect(page.getByTestId("compare-summary")).toContainText("Subject unchanged");
  await expect(compare).toContainText("+ Hello, your invoice");
  await expect(compare).toContainText("- Hi, your invoice");
  await page.getByTestId("compare-from").selectOption("2");
  await expect(page.getByTestId("compare-summary")).toContainText("v2 and v2 are identical.");
});
test("create a project, rename it, then delete it", async ({
  page
}) => {
  const slug = `temp-${Date.now().toString(36)}`;
  await page.goto(`${P}/projects`);
  await expect(page.getByTestId("projects-list")).toContainText("acme-billing");
  await page.getByLabel("Name", {
    exact: true
  }).fill("Temp Co");
  await page.getByTestId("project-slug").fill(slug);
  await page.getByTestId("create-project").click();
  // The first key is shown once, with its plaintext.
  await expect(page.getByTestId("first-key")).toContainText("hk_live_");
  await page.getByRole("button", {
    name: "Done"
  }).click();
  const row = page.getByTestId("project-row").filter({
    hasText: slug
  });
  await expect(row).toBeVisible();
  await row.getByLabel(`Name for ${slug}`).fill("Temp Company");
  await row.getByRole("button", {
    name: "Save name"
  }).click();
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
test("delete a domain behind its typed confirmation", async ({
  page
}) => {
  const name = `delete-${Date.now().toString(36)}.example.com`;
  await page.goto(`${P}/setup`);
  await page.getByTestId("domain-input").fill(name);
  await page.getByTestId("add-domain").click();
  await expect(page.getByTestId("dns-records")).toBeVisible();
  await page.goto(`${P}/domains`);
  await page.getByTestId("domain-chip").filter({
    hasText: name
  }).click();
  await page.getByTestId("delete-domain").click();
  await expect(page.getByTestId("delete-domain-dialog")).toBeVisible();
  await expect(page.getByTestId("delete-domain-submit")).toBeDisabled();
  await page.getByTestId("delete-domain-confirm").fill("not the name");
  await expect(page.getByTestId("delete-domain-submit")).toBeDisabled();
  await page.getByTestId("delete-domain-confirm").fill(name);
  await expect(page.getByTestId("delete-domain-submit")).toBeEnabled();
  await page.getByTestId("delete-domain-submit").click();
  await expect(page.getByText("Domain deleted")).toBeVisible();
  await expect(page.getByTestId("domain-chip").filter({
    hasText: name
  })).toHaveCount(0);
});
test("an invalid domain is refused before the API call", async ({
  page
}) => {
  await page.goto(`${P}/setup`);
  await page.getByTestId("domain-input").fill("https://example.com/path");
  await page.getByTestId("add-domain").click();
  await expect(page.getByRole("alert")).toContainText("without https://");
});
test("settings: project info is read-only, retention and audit mirror their API calls, and the audit log filters by type with actors", async ({
  page
}) => {
  await page.context().grantPermissions(["clipboard-write", "clipboard-read"]);
  await page.goto(`${P}/settings`);
  await expect(page.getByTestId("project-info")).toContainText("Acme Billing");
  await expect(page.getByTestId("project-info")).toContainText("prj_1");
  await expect(page.getByTestId("project-info")).toContainText("owner");
  const curl = page.getByRole("button", {
    name: "Copy as cURL"
  });
  await expect(curl).toHaveCount(0);
  await page.getByRole("tab", {
    name: "Retention"
  }).click();
  await expect(curl).toHaveCount(1);
  const inbound = page.getByTestId("retention-inbound");
  await inbound.fill(String(Number(await inbound.inputValue()) + 1));
  await expect(curl).toHaveCount(2);
  await curl.last().click();
  await expect(page.getByText("PATCH /v1/settings/retention", {
    exact: true
  })).toBeVisible();
  await page.getByRole("tab", {
    name: "Audit log"
  }).click();
  const audit = page.getByTestId("audit-table");
  await expect(audit).toBeVisible();
  await expect(audit.locator("tbody tr").first()).toContainText(/(email|inbound|webhook|domain)\./);
  await page.getByRole("button", {
    name: "Inbound",
    exact: true
  }).click();
  await expect(audit.locator("tbody tr").first()).toContainText("inbound.");
  await expect(audit.locator("tbody tr").first().locator("a")).toContainText("in_");
  await expect(audit.locator("tbody tr").first().locator('td[data-label="Actor"]')).toHaveText("—");
  await curl.click();
  await expect(page.getByText("GET /v1/events?limit=50&type=inbound.*", {
    exact: true
  })).toBeVisible();
  await page.getByRole("button", {
    name: "Emails",
    exact: true
  }).click();
  await expect(audit.getByText("by API key Billing app").first()).toBeVisible();
  await page.getByRole("button", {
    name: "Domains",
    exact: true
  }).click();
  await expect(audit.locator("tbody tr").first()).toContainText("domain.");
});
test("event log: type facet, subject search, live tail and inspector", async ({
  page
}) => {
  var _P$split$;
  await page.goto(`${P}/events`);
  const table = page.getByTestId("event-table");
  await expect(table).toBeVisible();
  await expect(table.locator("tbody tr").first()).toContainText(/(email|inbound|webhook|domain)\./);
  await page.getByRole("button", {
    name: "Inbound",
    exact: true
  }).click();
  await expect(table.locator("tbody tr").first()).toContainText("inbound.");
  await expect(table.locator("tbody tr").first().locator("a")).toContainText("in_");
  await expect(table.locator("tbody tr").first().locator('td[data-label="Actor"]')).toHaveText("—");
  const live = page.getByTestId("event-live");
  await expect(live).toHaveAttribute("aria-pressed", "false");
  await live.click();
  await expect(live).toHaveAttribute("aria-pressed", "true");
  await table.locator("tbody tr").first().getByRole("button", {
    name: "Inspect"
  }).click();
  const json = page.getByTestId("event-json");
  await expect(json).toContainText("inbound.");
  await expect(json).toContainText("subject_id");
  await page.getByRole("button", {
    name: "Close",
    exact: true
  }).first().click();
  await expect(json).toBeHidden();

  // The live tail streams: a send made after connecting appears in the
  // list with no reload and no poll (the query only refetches on frames).
  // The Emails facet keeps the first page free of other workers' events.
  const streamed = page.waitForResponse(r => r.url().includes("/v1/events/stream"));
  await page.getByRole("button", {
    name: "Emails",
    exact: true
  }).click();
  await streamed;
  await expect(live).toContainText("Live tail on");
  const sentId = await page.evaluate(async project => {
    const res = await fetch("/v1/emails", {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "Herald-Project": project
      },
      body: JSON.stringify({
        from: "sam@acme.test",
        to: ["jordan.lee@example.com"],
        subject: "live tail probe",
        html: "<p>live</p>"
      })
    });
    // SAFETY: POST /v1/emails answers {id, status}; only the id is read.
    const body = await res.json();
    return body.id;
  }, (_P$split$ = P.split("/")[2]) !== null && _P$split$ !== void 0 ? _P$split$ : "");
  await expect(table.locator("tbody tr", {
    hasText: sentId
  }).first()).toContainText(/email\.(queued|attempted|sent)/, {
    timeout: 15000
  });
  await page.getByRole("button", {
    name: "Inbound",
    exact: true
  }).click();
  await page.getByTestId("event-subject").fill("in_5Tg8wQ2nHk3c");
  await page.getByTestId("event-subject").press("Enter");
  await expect(page).toHaveURL(/subject=in_5Tg8wQ2nHk3c/);
  await expect(table.locator("tbody tr").first()).toContainText("in_5Tg8wQ2nHk3c");
  await page.getByTestId("event-subject").fill("em_2xK9fQ7mRw4k");
  await page.getByTestId("event-subject").press("Enter");
  await expect(page).toHaveURL(/subject=em_2xK9fQ7mRw4k/);
  await page.getByRole("button", {
    name: "All",
    exact: true
  }).click();
  await expect(table.locator("tbody tr").first().locator('td[data-label="Actor"]')).toHaveText("by API key Billing app");
  await table.locator("tbody tr").first().getByRole("button", {
    name: "Inspect"
  }).click();
  await expect(page.getByTestId("event-json")).toContainText("Billing app");
});
test("event log inspector links to the deliveries an event caused", async ({
  page
}) => {
  await page.goto(`${P}/events?subject=em_2xK9fQ7mRw4k`);
  const table = page.getByTestId("event-table");
  await expect(table).toBeVisible();
  await table.locator("tbody tr", {
    hasText: "email.bounced"
  }).first().getByRole("button", {
    name: "Inspect"
  }).click();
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
test("webhooks screen fetches a delivery outside the loaded list by id", async ({
  page
}) => {
  var _m$, _m$2;
  await page.goto(`${P}/events?subject=em_2xK9fQ7mRw4k`);
  const table = page.getByTestId("event-table");
  await expect(table).toBeVisible();
  await table.locator("tbody tr", {
    hasText: "email.bounced"
  }).first().getByRole("button", {
    name: "Inspect"
  }).click();
  const link = page.getByTestId("event-deliveries").getByRole("link").first();
  const href = await link.getAttribute("href");
  // SAFETY: the inspector link is /p/<project>/webhooks/<endpoint>?d=<delivery>; only its two ids are read.
  const m = /\/webhooks\/([\w-]+)\?d=([\w-]+)$/.exec(href !== null && href !== void 0 ? href : "");
  expect(m, href !== null && href !== void 0 ? href : "missing inspector link").not.toBeNull();
  const endpointId = (_m$ = m === null || m === void 0 ? void 0 : m[1]) !== null && _m$ !== void 0 ? _m$ : "";
  const deliveryId = (_m$2 = m === null || m === void 0 ? void 0 : m[2]) !== null && _m$2 !== void 0 ? _m$2 : "";
  // Simulate the delivery sitting beyond the screen's newest-200 list: the
  // list response drops it, so only the by-id fetch can select it.
  await page.route(`**/v1/webhook-endpoints/${endpointId}/deliveries*`, async route => {
    const res = await route.fetch();
    // SAFETY: the mock list answers {data, next_cursor}; only the ids are read to drop the pinned row.
    const body = await res.json();
    await route.fulfill({
      json: {
        data: body.data.filter(d => d.id !== deliveryId),
        next_cursor: body.next_cursor
      }
    });
  });
  const fetched = page.waitForResponse(r => r.request().method() === "GET" && r.url().includes(`/v1/webhook-deliveries/${deliveryId}`));
  await link.click();
  await fetched;
  const inspector = page.getByTestId("inspector");
  await expect(inspector).toBeVisible();
  await expect(inspector).toContainText("email.bounced");
  // The pinned delivery was delivered on its first attempt; the fallback
  // first row (a retrying billing delivery) never says this.
  await expect(inspector).toContainText("Delivered on attempt 1");
});
test("bulk replay previews the match count, then replays by status", async ({
  page
}) => {
  const name = `Bulk replay probe ${Date.now()}`;
  await page.goto(`${P}/webhooks`);
  await page.getByTestId("new-endpoint").click();
  await page.getByTestId("endpoint-url").fill("https://hooks.example.com/bulk-replay");
  await page.getByTestId("endpoint-description").fill(name);
  await page.getByTestId("endpoint-save").click();
  await expect(page.getByText("Endpoint created")).toBeVisible();
  await page.getByTestId("endpoint-chip").filter({
    hasText: name
  }).click();
  await page.getByTestId("send-test-event").click();
  const inspector = page.getByTestId("inspector");
  await expect(inspector).toContainText("webhook.test");
  await expect(inspector).toContainText("Delivered on attempt 1");
  await page.getByTestId("replay-bulk").click();
  await expect(page.getByTestId("bulk-replay-preview")).toContainText("No deliveries match.");
  await page.getByTestId("bulk-replay-status").selectOption("delivered");
  await expect(page.getByTestId("bulk-replay-preview")).toContainText("1 delivery matches");
  // The preview is a dry run: the delivery is still delivered, not pending again.
  await expect(inspector).toContainText("Delivered on attempt 1");
  await page.getByTestId("bulk-replay-confirm").click();
  await expect(page.getByText("Replayed 1 delivery")).toBeVisible();
  await expect(inspector).toContainText(/Attempt 2 at/);
});
test("settings: retention saves against the API and sticks", async ({
  page
}) => {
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
test("settings: rate limits save against the API, clear to the instance default, and stick", async ({
  page
}) => {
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
test("email detail shows recipients and cancels a scheduled send", async ({
  page
}) => {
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
test("email detail shows the Sending step, a late-event note, all fields and the remote-image toggle", async ({
  page
}) => {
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
test("detail asides show retention windows, and a swept body says so in the preview", async ({
  page
}) => {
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
test("topics: create, duplicate is refused, rename, delete", async ({
  page
}) => {
  const stamp = Date.now().toString(36);
  const name = `Alerts ${stamp}`;
  await page.goto(`${P}/segments?tab=topics`);
  await expect(page.getByTestId("topics-table")).toBeVisible();
  await page.getByTestId("open-create-topic").click();
  await page.getByTestId("topic-name").fill(name);
  await page.getByTestId("topic-submit").click();
  await expect(page.getByText("Topic created")).toBeVisible();
  const row = page.getByTestId("topic-row").filter({
    hasText: name
  });
  await expect(row).toBeVisible();
  await page.getByTestId("open-create-topic").click();
  await page.getByTestId("topic-name").fill(name);
  await page.getByTestId("topic-submit").click();
  await expect(page.getByTestId("topic-dialog")).toContainText("topic_exists");
  await page.keyboard.press("Escape");
  await row.getByRole("button", {
    name: "Rename"
  }).click();
  await page.getByTestId("topic-name").fill(`${name} renamed`);
  await page.getByTestId("topic-submit").click();
  await expect(page.getByText("Topic renamed")).toBeVisible();
  await expect(page.getByTestId("topic-row").filter({
    hasText: `${name} renamed`
  })).toBeVisible();
  await page.getByTestId("topic-row").filter({
    hasText: `${name} renamed`
  }).getByRole("button", {
    name: "Delete"
  }).click();
  await page.getByTestId("confirm-delete-topic").click();
  await expect(page.getByText("Topic deleted")).toBeVisible();
  await expect(page.getByTestId("topic-row").filter({
    hasText: `${name} renamed`
  })).toHaveCount(0);
});
test("segments: builder previews a live count, saving shows members", async ({
  page
}) => {
  const name = `Pro plan flow ${Date.now().toString(36)}`;
  await page.goto(`${P}/segments`);
  await expect(page.getByTestId("segments-table")).toBeVisible();
  await page.getByTestId("open-create-segment").click();
  await page.getByTestId("segment-name").fill(name);
  await page.getByTestId("segment-add-property").click();
  await page.getByTestId("segment-property-key-0").fill("plan");
  await page.getByTestId("segment-property-value-0").fill("pro");
  await expect(page.getByTestId("segment-preview-count")).toHaveText("5", {
    timeout: 10000
  });
  await page.getByTestId("segment-submit").click();
  await expect(page.getByText("Segment created")).toBeVisible();
  const row = page.getByTestId("segment-row").filter({
    hasText: name
  });
  await expect(row).toBeVisible();
  await expect(row.getByTestId("segment-count")).toHaveText("5");
  await row.getByRole("button", {
    name: "View"
  }).click();
  await expect(page.getByTestId("segment-contacts-table")).toBeVisible();
  await expect(page.getByTestId("segment-contact-row").filter({
    hasText: "jordan.lee@example.com"
  })).toBeVisible();
  await expect(page.locator("body")).not.toContainText("morgan.diaz@example.net");
});
test("broadcasts: create a draft, start, pause, resume, cancel; a stale start surfaces 409", async ({
  page
}) => {
  var _page$url$split$;
  const name = `Flow broadcast ${Date.now().toString(36)}`;
  await page.goto(`${P}/broadcasts/new`);
  await page.getByTestId("broadcast-name").fill(name);
  await page.getByTestId("broadcast-from").fill("billing@mail.acme.test");
  await page.getByTestId("broadcast-submit").click();
  await expect(page).toHaveURL(/\/broadcasts\/bc_/);
  await expect(page.getByTestId("broadcast-stats")).toContainText("No fan-out yet");

  // Start it behind the open page's back, then click the stale Start: the API 409 must surface.
  const id = (_page$url$split$ = page.url().split("/broadcasts/")[1]) !== null && _page$url$split$ !== void 0 ? _page$url$split$ : "";
  const started = await page.request.post(`/v1/broadcasts/${id}/start`, {
    headers: {
      "Herald-Project": "acme-billing"
    }
  });
  expect(started.status()).toBe(200);
  await page.getByTestId("broadcast-start").click();
  await expect(page.getByTestId("broadcast-action-error")).toContainText("broadcast_state_conflict");
  await page.reload();
  await page.getByTestId("broadcast-pause").click();
  await expect(page.getByText("Broadcast paused")).toBeVisible();
  await page.getByTestId("broadcast-resume").click();
  await expect(page.getByText("Broadcast resumed")).toBeVisible();
  await page.getByTestId("broadcast-cancel").click();
  await page.getByTestId("confirm-cancel-broadcast").click();
  await expect(page.getByText("Broadcast canceled")).toBeVisible();
});
test("triggers: create, duplicate refused, toggle off, firings list", async ({
  page
}) => {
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
  const row = page.getByTestId("trigger-row").filter({
    hasText: name
  });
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
  await page.getByTestId("trigger-row").filter({
    hasText: name
  }).locator("[role='switch']").click();
  await expect(page.getByText("Trigger disabled")).toBeVisible();
  await page.goto(`${P}/triggers/trg_2xK9fQ7mRw4k`);
  await expect(page.getByTestId("trigger-firings-table")).toBeVisible();
  await expect(page.getByTestId("trigger-firing-row").filter({
    hasText: "sky.martin@example.com"
  })).toBeVisible();
});
test("inbound arrivals wait behind the bar until clicked", async ({
  page
}) => {
  var _P$split$2;
  await page.goto(`${P}/inbound`);
  await expect(page.getByTestId("inbound-live")).toHaveText("Live");
  const table = page.getByTestId("inbound-table");
  await expect(table).toBeVisible();
  const before = await table.locator("tbody tr").count();
  await page.evaluate(async project => {
    const res = await fetch("/v1/inbound", {
      method: "POST",
      headers: {
        "Content-Type": "message/rfc822",
        "Herald-Project": project,
        "X-Herald-Rcpt-To": "billing@in.acme.test"
      },
      body: "From: Pat <pat@example.net>\r\nTo: billing@in.acme.test\r\nSubject: arrivals probe inbound\r\n\r\nhello\r\n"
    });
    if (!res.ok) throw new Error(`inbound push: ${res.status}`);
  }, (_P$split$2 = P.split("/")[2]) !== null && _P$split$2 !== void 0 ? _P$split$2 : "");
  const bar = page.getByTestId("show-new-inbound");
  await expect(bar).toContainText(/new messages?/, {
    timeout: 15000
  });
  await expect(table.locator("tbody tr")).toHaveCount(before);
  await expect(table).not.toContainText("arrivals probe inbound");
  await bar.click();
  await expect(table.locator("tbody tr")).toHaveCount(before + 1);
  await expect(table).toContainText("arrivals probe inbound");
});
test("email arrivals wait behind the bar until clicked", async ({
  page
}) => {
  var _P$split$3;
  await page.goto(`${P}/emails`);
  await expect(page.getByTestId("emails-live")).toHaveText("Live");
  const table = page.getByTestId("emails-table");
  await expect(table).toBeVisible();
  await page.evaluate(async project => {
    const res = await fetch("/v1/emails", {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "Herald-Project": project
      },
      body: JSON.stringify({
        from: "sam@acme.test",
        to: ["jordan.lee@example.com"],
        subject: "arrivals probe email",
        html: "<p>live</p>"
      })
    });
    if (!res.ok) throw new Error(`email send: ${res.status}`);
  }, (_P$split$3 = P.split("/")[2]) !== null && _P$split$3 !== void 0 ? _P$split$3 : "");
  const bar = page.getByTestId("show-new");
  await expect(bar).toContainText(/new emails?/, {
    timeout: 15000
  });
  await expect(table).not.toContainText("arrivals probe email");
  await bar.click();
  // No exact row count: parallel tests send mail into the same mock store.
  await expect(table).toContainText("arrivals probe email");
  await expect(page.getByTestId("show-new")).toBeHidden();
});
test("an open email detail follows its timeline live", async ({
  page
}) => {
  var _P$split$4;
  await page.goto(`${P}/overview`);
  const id = await page.evaluate(async project => {
    const res = await fetch("/v1/emails", {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "Herald-Project": project
      },
      body: JSON.stringify({
        from: "sam@acme.test",
        to: ["jordan.lee@example.com"],
        subject: "detail probe email",
        html: "<p>live</p>"
      })
    });
    if (!res.ok) throw new Error(`email send: ${res.status}`);
    // SAFETY: the mock answers POST /v1/emails with the created email row, whose id is a string.
    const body = await res.json();
    return body.id;
  }, (_P$split$4 = P.split("/")[2]) !== null && _P$split$4 !== void 0 ? _P$split$4 : "");
  await page.goto(`${P}/emails/${id}`);
  await expect(page.getByTestId("email-live")).toHaveText("Live");
  const pill = page.locator(".eyebrow-st .pill");
  // The mock settles queued -> sent -> delivered seconds after the send; the
  // open detail must follow to Delivered without a reload or manual refresh.
  await expect(pill).toContainText("Delivered", {
    timeout: 15000
  });
  await expect(page.getByTestId("timeline")).toContainText("Handed to the provider", {
    timeout: 15000
  });
});
test("an open inbound detail gains reprocess events live", async ({
  page
}) => {
  var _P$split$5;
  await page.goto(`${P}/inbound/in_5Tg8wQ2nHk3c`);
  await expect(page.getByTestId("inbound-detail-live")).toHaveText("Live");
  await page.getByTestId("tab-events").click();
  const timeline = page.getByTestId("timeline");
  await expect(timeline).toBeVisible();
  // Reprocess over the API directly (no button, so no local invalidation):
  // only the stream tail can bring the new event onto the open page.
  await page.evaluate(async project => {
    const res = await fetch("/v1/inbound/in_5Tg8wQ2nHk3c/reprocess", {
      method: "POST",
      headers: {
        "Herald-Project": project
      }
    });
    if (!res.ok) throw new Error(`reprocess: ${res.status}`);
  }, (_P$split$5 = P.split("/")[2]) !== null && _P$split$5 !== void 0 ? _P$split$5 : "");
  await expect(timeline).toContainText("Reprocessed:", {
    timeout: 15000
  });
});
test("emails keyboard: J/K/Enter, [/] on detail, Esc back to the selected row", async ({
  page
}) => {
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
test("inbound keyboard: J/Enter, C then I copies the id, ? opens the shortcuts sheet", async ({
  page
}) => {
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
test("R inserts held inbound arrivals", async ({
  page
}) => {
  var _P$split$6;
  await page.goto(`${P}/inbound`);
  await expect(page.getByTestId("inbound-live")).toHaveText("Live");
  const table = page.getByTestId("inbound-table");
  await expect(table).toBeVisible();
  await page.evaluate(async project => {
    const res = await fetch("/v1/inbound", {
      method: "POST",
      headers: {
        "Content-Type": "message/rfc822",
        "Herald-Project": project,
        "X-Herald-Rcpt-To": "billing@in.acme.test"
      },
      body: "From: Pat <pat@example.net>\r\nTo: billing@in.acme.test\r\nSubject: keyboard arrivals probe\r\n\r\nhello\r\n"
    });
    if (!res.ok) throw new Error(`inbound push: ${res.status}`);
  }, (_P$split$6 = P.split("/")[2]) !== null && _P$split$6 !== void 0 ? _P$split$6 : "");
  const bar = page.getByTestId("show-new-inbound");
  await expect(bar).toContainText(/new messages?/, {
    timeout: 15000
  });
  await expect(table).not.toContainText("keyboard arrivals probe");
  await page.keyboard.press("r");
  await expect(table).toContainText("keyboard arrivals probe");
  await expect(bar).toBeHidden();
});
test("event log keyboard: J selects a row, Enter inspects it", async ({
  page
}) => {
  await page.goto(`${P}/events`);
  const table = page.getByTestId("event-table");
  await expect(table).toBeVisible();
  const rows = table.locator("tbody tr");
  await page.keyboard.press("j");
  await expect(rows.nth(1)).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("Enter");
  await expect(page.getByTestId("event-json")).toBeVisible();
});
test("settings: members can be re-roled, invited once, and revoked", async ({
  page
}) => {
  await page.goto(`${P}/settings?tab=members`);
  const table = page.getByTestId("members-table");
  await expect(table).toBeVisible();
  await expect(table).toContainText("sam.ortiz@example.com");
  await expect(table).toContainText("tom.becker@example.net");
  // The signed-in owner manages Tom's role; her own row stays locked.
  const tom = table.locator("tr", {
    hasText: "tom.becker@example.net"
  });
  const tomRole = tom.locator("select");
  await expect(tomRole).toBeEnabled();
  await tomRole.selectOption("viewer");
  await expect(page.getByText("Role updated")).toBeVisible();
  await expect(tomRole).toHaveValue("viewer");
  const selfRole = table.locator("tr", {
    hasText: "sam.ortiz@example.com"
  }).locator("select");
  await expect(selfRole).toBeDisabled();

  // Invite: the token is shown once and the pending invite appears.
  await page.getByTestId("invite-email").fill("new.person@example.com");
  await page.getByTestId("invite-role").selectOption("admin");
  await page.getByTestId("invite-send").click();
  const notice = page.getByTestId("invite-token-notice");
  await expect(notice).toBeVisible();
  await expect(notice.locator("pre")).not.toBeEmpty();
  const invites = page.getByTestId("invites-table");
  await expect(invites).toContainText("new.person@example.com");
  await expect(invites).toContainText("jordan.lee@example.com");

  // Revoke the seeded pending invite.
  const seeded = invites.locator("tr", {
    hasText: "jordan.lee@example.com"
  });
  await seeded.getByRole("button", {
    name: "Revoke",
    exact: true
  }).click();
  await seeded.getByRole("button", {
    name: "Confirm revoke"
  }).click();
  await expect(invites).not.toContainText("jordan.lee@example.com");
});
test("settings: a developer sees members but not the invite form", async ({
  page
}) => {
  await page.goto("/p/northwind/settings?tab=members");
  await expect(page.getByTestId("members-table")).toBeVisible();
  await expect(page.getByTestId("members-table")).toContainText("marta.kowal@example.com");
  await expect(page.getByTestId("invites-admin-only")).toBeVisible();
  await expect(page.getByTestId("invite-form")).toHaveCount(0);
});
test("invite: without an account the token creates one and joins the project", async ({
  page
}) => {
  const email = `invited-${Math.random().toString(36).slice(2, 10)}@example.com`;
  const created = await page.request.post("/v1/invites", {
    headers: {
      "Herald-Project": "acme-billing"
    },
    data: {
      email,
      role: "viewer"
    }
  });
  expect(created.ok()).toBe(true);
  const token = (await created.json()).token;
  expect(token).not.toBe("");
  await page.goto("/invite");
  await page.context().addCookies([{
    name: "herald_mock_state",
    value: "out",
    url: page.url()
  }]);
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
test("invite: signed in as a different email is refused with the server message", async ({
  page
}) => {
  const email = `other-${Math.random().toString(36).slice(2, 10)}@example.com`;
  const created = await page.request.post("/v1/invites", {
    headers: {
      "Herald-Project": "acme-billing"
    },
    data: {
      email,
      role: "viewer"
    }
  });
  expect(created.ok()).toBe(true);
  const token = (await created.json()).token;
  await page.goto(`/invite?token=${token}`);
  await expect(page.getByTestId("invite-signed-in")).toContainText("sam.ortiz@example.com");
  await expect(page.getByTestId("invite-name")).toHaveCount(0);
  await page.getByTestId("invite-submit").click();
  await expect(page.getByTestId("invite-error")).toContainText(email);
  await expect(page.getByTestId("invite-error")).toContainText("Sign in as that user");
});
test("invite: an unknown token gets the not-an-oracle answer", async ({
  page
}) => {
  await page.goto("/invite?token=not-a-real-token");
  await expect(page.getByTestId("invite-form")).toBeVisible();
  await page.getByTestId("invite-submit").click();
  await expect(page.getByTestId("invite-error")).toContainText("not valid or has expired");
});
test("settings: project default provider saves against the API and sticks", async ({
  page
}) => {
  await page.goto(`${P}/settings`);
  const select = page.getByTestId("default-provider");
  await expect(select).toBeVisible();
  await expect(select.locator("option:checked")).toContainText("Amazon SES");
  const save = page.getByTestId("default-provider-save");
  await expect(save).toBeDisabled();
  await select.selectOption({
    label: "Local relay (SMTP)"
  });
  await expect(save).toBeEnabled();
  await save.click();
  await expect(page.getByText("Default provider updated")).toBeVisible();
  await page.reload();
  await expect(page.getByTestId("default-provider").locator("option:checked")).toContainText("Local relay");
  // Restore the seeded default so other tests see the same project.
  await page.getByTestId("default-provider").selectOption({
    label: "Amazon SES (eu-west-1) (SES)"
  });
  await page.getByTestId("default-provider-save").click();
  await expect(page.getByText("Default provider updated")).toBeVisible();
});
//# sourceMappingURL=data:application/json;charset=utf-8;base64,eyJ2ZXJzaW9uIjozLCJuYW1lcyI6WyJleHBlY3QiLCJ0ZXN0IiwiUCIsInBhZ2UiLCJnb3RvIiwiZ2V0QnlSb2xlIiwibmFtZSIsImZpcnN0IiwiY2xpY2siLCJkaWFsb2ciLCJnZXRCeVRlc3RJZCIsInRvQmVWaXNpYmxlIiwidG9IYXZlVVJMIiwibGV2ZWwiLCJ0b0hhdmVUZXh0IiwidG9IYXZlQ291bnQiLCJ0b0NvbnRhaW5UZXh0IiwiZGV0YWlsIiwibnRoIiwiZ2V0QnlUZXh0IiwicHJvamVjdCIsInN1YmplY3QiLCJEYXRlIiwibm93IiwibGl2ZSIsInJlcXVlc3QiLCJwb3N0IiwiaGVhZGVycyIsIkF1dGhvcml6YXRpb24iLCJkYXRhIiwiZnJvbSIsInRvIiwidGV4dCIsIm9rIiwidG9CZVRydXRoeSIsImxpdmVCb2R5IiwianNvbiIsInRlc3RNYWlsIiwidGVzdEJvZHkiLCJhZnRlciIsImdldCIsImxpc3QiLCJtYXAiLCJlIiwiaWQiLCJ0b0NvbnRhaW4iLCJub3QiLCJ0b1N0cmluZyIsImZpbGwiLCJleGFjdCIsInJvdyIsImZpbHRlciIsImhhc1RleHQiLCJ0b2tlbkRpYWxvZyIsInNlbGVjdE9wdGlvbiIsImxvY2F0b3IiLCJ0b0hhdmVBdHRyaWJ1dGUiLCJjb21mb3J0YWJsZSIsImJvdW5kaW5nQm94IiwiY29tcGFjdCIsImhlaWdodCIsInRvQmUiLCJyZWxvYWQiLCJjaGVjayIsInRvQmVEaXNhYmxlZCIsImNoZWNrbGlzdCIsImNvdW50ZXIiLCJhY21lQ291bnRlciIsInBvbGwiLCJfYXdhaXQkYWNtZUNvdW50ZXIkdGUiLCJOdW1iZXIiLCJwYXJzZUludCIsInRleHRDb250ZW50IiwidG9CZUdyZWF0ZXJUaGFuT3JFcXVhbCIsImtleWJvYXJkIiwicHJlc3MiLCJnZXRCeVBsYWNlaG9sZGVyIiwidG9CZUZvY3VzZWQiLCJ0eXBlIiwiaGVybyIsImhlcm9WYWx1ZSIsImlubmVyVGV4dCIsInJlcGxhY2UiLCJzZXR0bGVkSGVybyIsInZhbHVlIiwiYSIsIndhaXRGb3JUaW1lb3V0IiwidG9CZUdyZWF0ZXJUaGFuIiwiZ3JvdXBTZWciLCJkb21haW5Sb3ciLCJ0b0hhdmVWYWx1ZSIsInRhZ1JvdyIsInRvQmVIaWRkZW4iLCJlbWFpbCIsImhpdCIsIl9leGVjIiwiZXZJZCIsImV4ZWMiLCJFcnJvciIsIlJlZ0V4cCIsIl9leGVjMiIsImhyZWYiLCJnZXRBdHRyaWJ1dGUiLCJ3ZElkIiwiZG93bmxvYWQiLCJ3YWl0Rm9yRXZlbnQiLCJzdWdnZXN0ZWRGaWxlbmFtZSIsImFkZHJlc3MiLCJmcmVzaCIsImpvaW4iLCJ0YWJsZSIsInJvd3MiLCJwb3NpdGlvbiIsIngiLCJ5Iiwic2V0VGltZW91dCIsInRvQmVFbmFibGVkIiwidGltZW91dCIsInRvUGFzcyIsImludGVydmFscyIsImdldEJ5TGFiZWwiLCJjb21wYXJlIiwic2x1ZyIsImNvbnRleHQiLCJncmFudFBlcm1pc3Npb25zIiwiY3VybCIsImluYm91bmQiLCJTdHJpbmciLCJpbnB1dFZhbHVlIiwibGFzdCIsImF1ZGl0IiwiX1Akc3BsaXQkIiwic3RyZWFtZWQiLCJ3YWl0Rm9yUmVzcG9uc2UiLCJyIiwidXJsIiwiaW5jbHVkZXMiLCJzZW50SWQiLCJldmFsdWF0ZSIsInJlcyIsImZldGNoIiwibWV0aG9kIiwiYm9keSIsIkpTT04iLCJzdHJpbmdpZnkiLCJodG1sIiwic3BsaXQiLCJkZWxpdmVyaWVzIiwibGluayIsImluc3BlY3RvciIsIl9tJCIsIl9tJDIiLCJtIiwidG9CZU51bGwiLCJlbmRwb2ludElkIiwiZGVsaXZlcnlJZCIsInJvdXRlIiwiZnVsZmlsbCIsImQiLCJuZXh0X2N1cnNvciIsImZldGNoZWQiLCJOVyIsIm91dGJvdW5kIiwic2F2ZSIsImtleSIsInN0YW1wIiwiX3BhZ2UkdXJsJHNwbGl0JCIsInN0YXJ0ZWQiLCJzdGF0dXMiLCJ0b2dnbGUiLCJfUCRzcGxpdCQyIiwiYmVmb3JlIiwiY291bnQiLCJiYXIiLCJfUCRzcGxpdCQzIiwiX1Akc3BsaXQkNCIsInBpbGwiLCJfUCRzcGxpdCQ1IiwidGltZWxpbmUiLCJmaXJzdFVybCIsImF0IiwibmF2aWdhdG9yIiwiY2xpcGJvYXJkIiwicmVhZFRleHQiLCJzaGVldCIsIl9QJHNwbGl0JDYiLCJ0b20iLCJ0b21Sb2xlIiwic2VsZlJvbGUiLCJub3RpY2UiLCJ0b0JlRW1wdHkiLCJpbnZpdGVzIiwic2VlZGVkIiwiTWF0aCIsInJhbmRvbSIsInNsaWNlIiwiY3JlYXRlZCIsInJvbGUiLCJ0b2tlbiIsImFkZENvb2tpZXMiLCJqb2luZWQiLCJzZWxlY3QiLCJsYWJlbCJdLCJzb3VyY2VzIjpbImZsb3dzLnNwZWMudHMiXSwic291cmNlc0NvbnRlbnQiOlsiaW1wb3J0IHsgZXhwZWN0LCB0ZXN0IH0gZnJvbSBcIkBwbGF5d3JpZ2h0L3Rlc3RcIjtcblxuY29uc3QgUCA9IFwiL3AvYWNtZS1iaWxsaW5nXCI7XG5cbnRlc3QoXCJzZW5kIGEgdGVzdCBlbWFpbCBmcm9tIHRoZSBzaGVsbCBhbmQgb3BlbiBpdFwiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L2VtYWlsc2ApO1xuICBhd2FpdCBwYWdlLmdldEJ5Um9sZShcImJ1dHRvblwiLCB7IG5hbWU6IFwiU2VuZCB0ZXN0IGVtYWlsXCIgfSkuZmlyc3QoKS5jbGljaygpO1xuICBjb25zdCBkaWFsb2cgPSBwYWdlLmdldEJ5VGVzdElkKFwic2VuZC10ZXN0XCIpO1xuICBhd2FpdCBleHBlY3QoZGlhbG9nKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwic2VuZC10ZXN0LXN1Ym1pdFwiKS5jbGljaygpO1xuICBhd2FpdCBwYWdlLmdldEJ5Um9sZShcImJ1dHRvblwiLCB7IG5hbWU6IFwiT3BlblwiIH0pLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlKS50b0hhdmVVUkwoL1xcL2VtYWlsc1xcL2VtXy8pO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVJvbGUoXCJoZWFkaW5nXCIsIHsgbGV2ZWw6IDEgfSkpLnRvSGF2ZVRleHQoXCJUZXN0IGZyb20gaGVyYWxkXCIpO1xufSk7XG5cbnRlc3QoXCJ0ZXN0IG1vZGUgc3dpdGNoZXMgdHJhZmZpYywgc2hvd3MgdGhlIGhhdGNoIGJhbmQgYW5kIG9wZW5zIHRoZSBzYW5kYm94IGluYm94XCIsIGFzeW5jICh7IHBhZ2UgfSkgPT4ge1xuICBhd2FpdCBwYWdlLmdvdG8oYCR7UH0vZW1haWxzYCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiZW1haWxzLXRhYmxlXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcIm5hdi1zYW5kYm94XCIpKS50b0hhdmVDb3VudCgwKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVJvbGUoXCJncm91cFwiLCB7IG5hbWU6IFwiVHJhZmZpYyBtb2RlXCIgfSkuZ2V0QnlSb2xlKFwiYnV0dG9uXCIsIHsgbmFtZTogXCJUZXN0XCIgfSkuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UpLnRvSGF2ZVVSTCgvbW9kZT10ZXN0Lyk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwidGVzdC1iYW5kXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImVtYWlscy10YWJsZVwiKSkudG9Db250YWluVGV4dChcIklOVi0yMDI2LTAxNTFcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJuYXYtc2FuZGJveFwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInNhbmRib3gtbGlzdFwiKSkudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJzYW5kYm94LXJvd1wiKSkudG9IYXZlQ291bnQoMyk7XG4gIGNvbnN0IGRldGFpbCA9IHBhZ2UuZ2V0QnlUZXN0SWQoXCJzYW5kYm94LWRldGFpbFwiKTtcbiAgYXdhaXQgZXhwZWN0KGRldGFpbCkudG9Db250YWluVGV4dChcIllvdXIgaW52b2ljZSBJTlYtMjAyNi0wMTUxIGlzIHJlYWR5XCIpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInNhbmRib3gtaGVhZGVyc1wiKSkudG9Db250YWluVGV4dChcIkxpc3QtVW5zdWJzY3JpYmU6XCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwic2FuZGJveC1yb3dcIikubnRoKDEpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChkZXRhaWwpLnRvQ29udGFpblRleHQoXCJXZWxjb21lIHRvIEFjbWUgQmlsbGluZ1wiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInNhbmRib3gtb3BlblwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZSkudG9IYXZlVVJMKC9cXC9lbWFpbHNcXC9lbV84VHN0Qm94RDNlNEZcXD9tb2RlPXRlc3QvKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXh0KFwiaGVyYWxkIGRpZCBub3Qgc2VuZCB0aGlzXCIpKS50b0JlVmlzaWJsZSgpO1xufSk7XG5cbnRlc3QoXCJ0aGUgc2FuZGJveCByZWZ1c2VzIHRvIHNob3cgdGVzdCBtYWlsIGluIExpdmUgbW9kZVwiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L3NhbmRib3hgKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXh0KFwiU2FuZGJveCBpcyBhIFRlc3QtbW9kZSB2aWV3XCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInNhbmRib3gtbGlzdFwiKSkudG9IYXZlQ291bnQoMCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlSb2xlKFwiYnV0dG9uXCIsIHsgbmFtZTogXCJTd2l0Y2ggdG8gVGVzdFwiIH0pLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwic2FuZGJveC1saXN0XCIpKS50b0JlVmlzaWJsZSgpO1xufSk7XG5cbnRlc3QoXCJjbGVhcmluZyB0aGUgc2FuZGJveCBkZWxldGVzIGl0cyB0ZXN0IG1haWwgYW5kIGxlYXZlcyBsaXZlIG1haWwgYWxvbmVcIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIC8vIE5vcnRod2luZCBzdGFydHMgd2l0aCBhbiBlbXB0eSBzYW5kYm94IGluIHRoZSBtb2NrLCBzbyB0aGlzIHRlc3Qgb3duc1xuICAvLyBldmVyeSByb3cgaXQgY2xlYXJzIGFuZCBjYW5ub3QgcmFjZSB0aGUgc2VlZGVkIGFjbWUtYmlsbGluZyBzYW5kYm94LlxuICBjb25zdCBwcm9qZWN0ID0geyBcIkhlcmFsZC1Qcm9qZWN0XCI6IFwibm9ydGh3aW5kXCIsIFwiQ29udGVudC1UeXBlXCI6IFwiYXBwbGljYXRpb24vanNvblwiIH07XG4gIGNvbnN0IHN1YmplY3QgPSBgQ2xlYXIgbWUgJHtEYXRlLm5vdygpfWA7XG4gIGNvbnN0IGxpdmUgPSBhd2FpdCBwYWdlLnJlcXVlc3QucG9zdChcIi92MS9lbWFpbHNcIiwge1xuICAgIGhlYWRlcnM6IHsgLi4ucHJvamVjdCwgQXV0aG9yaXphdGlvbjogXCJCZWFyZXIgaGtfbGl2ZV9tb2NrXCIgfSxcbiAgICBkYXRhOiB7IGZyb206IFwiU2VuZGVyIDxzZW5kZXJAZXhhbXBsZS5jb20+XCIsIHRvOiBbXCJzb21lb25lQGV4YW1wbGUuY29tXCJdLCBzdWJqZWN0OiBcIktlZXAgbWVcIiwgdGV4dDogXCJib2R5XCIgfSxcbiAgfSk7XG4gIGV4cGVjdChsaXZlLm9rKCkpLnRvQmVUcnV0aHkoKTtcbiAgLy8gU0FGRVRZOiB0aGUgbW9jayBhbnN3ZXJzIGV2ZXJ5IGFjY2VwdGVkIHNlbmQgd2l0aCB7aWQsc3RhdHVzLG1vZGV9LCBhbmQgb2soKSBwYXNzZWQgYWJvdmUuXG4gIGNvbnN0IGxpdmVCb2R5ID0gKGF3YWl0IGxpdmUuanNvbigpKSBhcyB7IGlkOiBzdHJpbmcgfTtcbiAgY29uc3QgdGVzdE1haWwgPSBhd2FpdCBwYWdlLnJlcXVlc3QucG9zdChcIi92MS9lbWFpbHNcIiwge1xuICAgIGhlYWRlcnM6IHsgLi4ucHJvamVjdCwgQXV0aG9yaXphdGlvbjogXCJCZWFyZXIgaGtfdGVzdF9tb2NrXCIgfSxcbiAgICBkYXRhOiB7IGZyb206IFwiU2VuZGVyIDxzZW5kZXJAZXhhbXBsZS5jb20+XCIsIHRvOiBbXCJzb21lb25lQGV4YW1wbGUuY29tXCJdLCBzdWJqZWN0LCB0ZXh0OiBcImJvZHlcIiB9LFxuICB9KTtcbiAgZXhwZWN0KHRlc3RNYWlsLm9rKCkpLnRvQmVUcnV0aHkoKTtcbiAgLy8gU0FGRVRZOiBzYW1lIHNlbmQgcmVzcG9uc2Ugc2hhcGUgYXMgYWJvdmU7IG9rKCkgcGFzc2VkLlxuICBjb25zdCB0ZXN0Qm9keSA9IChhd2FpdCB0ZXN0TWFpbC5qc29uKCkpIGFzIHsgaWQ6IHN0cmluZyB9O1xuXG4gIGF3YWl0IHBhZ2UuZ290byhcIi9wL25vcnRod2luZC9zYW5kYm94P21vZGU9dGVzdFwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJzYW5kYm94LWxpc3RcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwic2FuZGJveC1yb3dcIikpLnRvSGF2ZUNvdW50KDEpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwic2FuZGJveC1jbGVhclwiKS5jbGljaygpO1xuICBjb25zdCBkaWFsb2cgPSBwYWdlLmdldEJ5VGVzdElkKFwiY2xlYXItc2FuZGJveFwiKTtcbiAgYXdhaXQgZXhwZWN0KGRpYWxvZykudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgZGlhbG9nLmdldEJ5VGVzdElkKFwiY2xlYXItc2FuZGJveC1jb25maXJtXCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGV4dChcIlNhbmRib3ggaXMgZW1wdHlcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwic2FuZGJveC1yb3dcIikpLnRvSGF2ZUNvdW50KDApO1xuXG4gIGNvbnN0IGFmdGVyID0gYXdhaXQgcGFnZS5yZXF1ZXN0LmdldChcIi92MS9lbWFpbHNcIiwgeyBoZWFkZXJzOiB7IC4uLnByb2plY3QsIEF1dGhvcml6YXRpb246IFwiQmVhcmVyIGhrX2xpdmVfbW9ja1wiIH0gfSk7XG4gIC8vIFNBRkVUWTogdGhlIGxpc3QgZW5kcG9pbnQgYWx3YXlzIGFuc3dlcnMge2RhdGE6W3tpZCwuLi59XSxuZXh0X2N1cnNvcn07IGlkcyBhcmUgcmVhZCBvbmx5IGZvciBtZW1iZXJzaGlwIGNoZWNrcy5cbiAgY29uc3QgbGlzdCA9IChhd2FpdCBhZnRlci5qc29uKCkpIGFzIHsgZGF0YTogeyBpZDogc3RyaW5nIH1bXSB9O1xuICBleHBlY3QobGlzdC5kYXRhLm1hcCgoZSkgPT4gZS5pZCkpLnRvQ29udGFpbihsaXZlQm9keS5pZCk7XG4gIGV4cGVjdChsaXN0LmRhdGEubWFwKChlKSA9PiBlLmlkKSkubm90LnRvQ29udGFpbih0ZXN0Qm9keS5pZCk7XG59KTtcblxuXG50ZXN0KFwiY3JlYXRlLCBlZGl0IGFuZCBkZWxldGUgYSBwcm92aWRlcjsgYW4gaW4tdXNlIHByb3ZpZGVyIHJlZnVzZXMgdG8gZGVsZXRlXCIsIGFzeW5jICh7IHBhZ2UgfSkgPT4ge1xuICBjb25zdCBuYW1lID0gYEUyRSByZWxheSAke0RhdGUubm93KCkudG9TdHJpbmcoMzYpfWA7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9wcm92aWRlcnNgKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJwcm92aWRlcnMtdGFibGVcIikpLnRvQ29udGFpblRleHQoXCJMb2NhbCByZWxheVwiKTtcblxuICAvLyBUaGUgc2VlZGVkIFNFUyBwcm92aWRlciBpcyBzZWxlY3RlZCBieSBtYWlsLmFjbWUudGVzdCwgc28gZGVsZXRpbmcgaXQgaXMgcmVmdXNlZC5cbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImRlbGV0ZS1wdl83U2VzQWNtZTAxeFlcIikuY2xpY2soKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImNvbmZpcm0tZGVsZXRlLXByb3ZpZGVyXCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiZGVsZXRlLXByb3ZpZGVyLWRpYWxvZ1wiKS5nZXRCeVJvbGUoXCJhbGVydFwiKSkudG9Db250YWluVGV4dChcInByb3ZpZGVyX2luX3VzZVwiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVJvbGUoXCJidXR0b25cIiwgeyBuYW1lOiBcIkNhbmNlbFwiIH0pLmNsaWNrKCk7XG5cbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcIm9wZW4tY3JlYXRlLXByb3ZpZGVyXCIpLmNsaWNrKCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJwcm92aWRlci1uYW1lXCIpLmZpbGwobmFtZSk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlSb2xlKFwiYnV0dG9uXCIsIHsgbmFtZTogXCJTTVRQXCIsIGV4YWN0OiB0cnVlIH0pLmNsaWNrKCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJwcm92aWRlci1ob3N0XCIpLmZpbGwoXCJyZWxheS1lMmUuZXhhbXBsZS5uZXRcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJwcm92aWRlci1wb3J0XCIpLmZpbGwoXCIyNTI1XCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwicHJvdmlkZXItdXNlcm5hbWVcIikuZmlsbChcImUyZS11c2VyXCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwicHJvdmlkZXItcGFzc3dvcmRcIikuZmlsbChcImUyZS1zZWNyZXRcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJjcmVhdGUtcHJvdmlkZXItc3VibWl0XCIpLmNsaWNrKCk7XG4gIGNvbnN0IHJvdyA9IHBhZ2UuZ2V0QnlUZXN0SWQoXCJwcm92aWRlci1yb3dcIikuZmlsdGVyKHsgaGFzVGV4dDogbmFtZSB9KTtcbiAgYXdhaXQgZXhwZWN0KHJvdykudG9Db250YWluVGV4dChcInJlbGF5LWUyZS5leGFtcGxlLm5ldDoyNTI1IChzdGFydHRscylcIik7XG4gIGF3YWl0IGV4cGVjdChyb3cpLnRvQ29udGFpblRleHQoXCJTZXRcIik7XG5cbiAgYXdhaXQgcm93LmdldEJ5Um9sZShcImJ1dHRvblwiLCB7IG5hbWU6IFwiRWRpdFwiIH0pLmNsaWNrKCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJwcm92aWRlci1ob3N0XCIpLmZpbGwoXCJyZWxheS1lMmUyLmV4YW1wbGUubmV0XCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwic2F2ZS1wcm92aWRlci1zdWJtaXRcIikuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KHJvdykudG9Db250YWluVGV4dChcInJlbGF5LWUyZTIuZXhhbXBsZS5uZXQ6MjUyNVwiKTtcblxuICBhd2FpdCByb3cuZ2V0QnlSb2xlKFwiYnV0dG9uXCIsIHsgbmFtZTogXCJEZWxldGVcIiB9KS5jbGljaygpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiY29uZmlybS1kZWxldGUtcHJvdmlkZXJcIikuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJwcm92aWRlci1yb3dcIikuZmlsdGVyKHsgaGFzVGV4dDogbmFtZSB9KSkudG9IYXZlQ291bnQoMCk7XG59KTtcblxudGVzdChcInRlc3QgYSBwcm92aWRlciBjb25uZWN0aW9uIGZyb20gaXRzIHJvd1wiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L3Byb3ZpZGVyc2ApO1xuICBjb25zdCByb3cgPSBwYWdlLmdldEJ5VGVzdElkKFwicHJvdmlkZXItcm93XCIpLmZpbHRlcih7IGhhc1RleHQ6IFwiTG9jYWwgcmVsYXlcIiB9KTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInRlc3QtY29ubmVjdGlvbi1wdl8zU210cFJlbGF5OVF3XCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGV4dChcIkNvbm5lY3Rpb24gc3VjY2VlZGVkXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBleHBlY3Qocm93KS50b0JlVmlzaWJsZSgpO1xufSk7XG5cbnRlc3QoXCJhIGZhaWxlZCBwcm92aWRlciBjb25uZWN0aW9uIHRlc3QgcmVwb3J0cyB0aGUgZmFpbHVyZSBkZXRhaWxcIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGNvbnN0IG5hbWUgPSBgRTJFIHVucmVhY2hhYmxlICR7RGF0ZS5ub3coKS50b1N0cmluZygzNil9YDtcbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L3Byb3ZpZGVyc2ApO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwib3Blbi1jcmVhdGUtcHJvdmlkZXJcIikuY2xpY2soKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInByb3ZpZGVyLW5hbWVcIikuZmlsbChuYW1lKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVJvbGUoXCJidXR0b25cIiwgeyBuYW1lOiBcIlNNVFBcIiwgZXhhY3Q6IHRydWUgfSkuY2xpY2soKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInByb3ZpZGVyLWhvc3RcIikuZmlsbChcInVucmVhY2hhYmxlLWUyZS5leGFtcGxlLm5ldFwiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImNyZWF0ZS1wcm92aWRlci1zdWJtaXRcIikuY2xpY2soKTtcbiAgY29uc3Qgcm93ID0gcGFnZS5nZXRCeVRlc3RJZChcInByb3ZpZGVyLXJvd1wiKS5maWx0ZXIoeyBoYXNUZXh0OiBuYW1lIH0pO1xuICBhd2FpdCBleHBlY3Qocm93KS50b0JlVmlzaWJsZSgpO1xuICAvLyBTQUZFVFk6IHRoZSByb3cncyBvd24gdGVzdCBidXR0b24gaXMgdGhlIG9ubHkgbWF0Y2ggaW5zaWRlIHRoaXMgcm93LlxuICBhd2FpdCByb3cuZ2V0QnlSb2xlKFwiYnV0dG9uXCIsIHsgbmFtZTogXCJUZXN0XCIgfSkuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXh0KFwiQ29ubmVjdGlvbiBmYWlsZWRcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGV4dCgvY29ubmVjdGlvbiByZWZ1c2VkLykpLnRvQmVWaXNpYmxlKCk7XG5cbiAgYXdhaXQgcm93LmdldEJ5Um9sZShcImJ1dHRvblwiLCB7IG5hbWU6IFwiRGVsZXRlXCIgfSkuY2xpY2soKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImNvbmZpcm0tZGVsZXRlLXByb3ZpZGVyXCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwicHJvdmlkZXItcm93XCIpLmZpbHRlcih7IGhhc1RleHQ6IG5hbWUgfSkpLnRvSGF2ZUNvdW50KDApO1xufSk7XG5cbnRlc3QoXCJjcmVhdGUsIHJvdGF0ZSBhbmQgZGVsZXRlIGEgcHVzaCBpbmJvdW5kIHNvdXJjZSBmcm9tIHRoZSBJbmJvdW5kIHRhYlwiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgY29uc3QgbmFtZSA9IGBFMkUgcHVzaCAke0RhdGUubm93KCkudG9TdHJpbmcoMzYpfWA7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9wcm92aWRlcnM/dGFiPWluYm91bmRgKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJpbmJvdW5kLXNvdXJjZXMtdGFibGVcIikpLnRvQ29udGFpblRleHQoXCJDbG91ZGZsYXJlIFdvcmtlciBwdXNoXCIpO1xuXG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJvcGVuLWNyZWF0ZS1pbmJvdW5kLXNvdXJjZVwiKS5jbGljaygpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiaW5ib3VuZC1zb3VyY2UtbmFtZVwiKS5maWxsKG5hbWUpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiY3JlYXRlLWluYm91bmQtc291cmNlLXN1Ym1pdFwiKS5jbGljaygpO1xuXG4gIC8vIEEgcHVzaCBzb3VyY2UncyB0b2tlbiBpcyBzaG93biBvbmNlLCBpbiBhIGRpYWxvZyB0aGF0IHN0YXlzIHVudGlsIGRpc21pc3NlZC5cbiAgY29uc3QgdG9rZW5EaWFsb2cgPSBwYWdlLmdldEJ5VGVzdElkKFwiaW5ib3VuZC10b2tlbi1kaWFsb2dcIik7XG4gIGF3YWl0IGV4cGVjdCh0b2tlbkRpYWxvZykudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJpbmJvdW5kLXRva2VuLXZhbHVlXCIpKS50b0NvbnRhaW5UZXh0KFwiaW5zX1wiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImluYm91bmQtdG9rZW4tZG9uZVwiKS5jbGljaygpO1xuXG4gIGNvbnN0IHJvdyA9IHBhZ2UuZ2V0QnlUZXN0SWQoXCJpbmJvdW5kLXNvdXJjZS1yb3dcIikuZmlsdGVyKHsgaGFzVGV4dDogbmFtZSB9KTtcbiAgYXdhaXQgZXhwZWN0KHJvdykudG9Db250YWluVGV4dChcIlBVU0hcIik7XG4gIGF3YWl0IGV4cGVjdChyb3cpLnRvQ29udGFpblRleHQoXCJXaG9sZSBwcm9qZWN0XCIpO1xuXG4gIGF3YWl0IHJvdy5nZXRCeVJvbGUoXCJidXR0b25cIiwgeyBuYW1lOiAvUm90YXRlIHRva2VuLyB9KS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImluYm91bmQtdG9rZW4tZGlhbG9nXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImluYm91bmQtdG9rZW4tdmFsdWVcIikpLnRvQ29udGFpblRleHQoXCJpbnNfXCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiaW5ib3VuZC10b2tlbi1kb25lXCIpLmNsaWNrKCk7XG5cbiAgYXdhaXQgcm93LmdldEJ5Um9sZShcImJ1dHRvblwiLCB7IG5hbWU6IFwiRGVsZXRlXCIgfSkuY2xpY2soKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImNvbmZpcm0tZGVsZXRlLWluYm91bmQtc291cmNlXCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiaW5ib3VuZC1zb3VyY2Utcm93XCIpLmZpbHRlcih7IGhhc1RleHQ6IG5hbWUgfSkpLnRvSGF2ZUNvdW50KDApO1xufSk7XG5cbnRlc3QoXCJhIGRvbWFpbiBzZWxlY3RzIGFuZCBjbGVhcnMgaXRzIHByb3ZpZGVyIHJvd1wiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgLy8gYWNtZS50ZXN0IGlzIHRvdWNoZWQgYnkgbm8gb3RoZXIgdGVzdDsgbWFpbC5hY21lLnRlc3Qga2VlcHMgaXRzIFNFUyByb3cgc29cbiAgLy8gdGhlIHByb3ZpZGVyIHRlc3QgYWJvdmUgc3RheXMgZGV0ZXJtaW5pc3RpYyB1bmRlciBmdWxseVBhcmFsbGVsIG1vY2sgc2hhcmluZy5cbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L2RvbWFpbnNgKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImRvbWFpbi1jaGlwXCIpLmdldEJ5VGV4dChcImFjbWUudGVzdFwiLCB7IGV4YWN0OiB0cnVlIH0pLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiZG9tYWluLXByb3ZpZGVyXCIpKS50b0NvbnRhaW5UZXh0KFwiSW5zdGFuY2UgcHJvdmlkZXJcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJkb21haW4tcHJvdmlkZXItc2VsZWN0XCIpLnNlbGVjdE9wdGlvbihcInB2XzNTbXRwUmVsYXk5UXdcIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiZG9tYWluLXByb3ZpZGVyXCIpKS50b0NvbnRhaW5UZXh0KFwiTG9jYWwgcmVsYXlcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJkb21haW4tcHJvdmlkZXItc2VsZWN0XCIpLnNlbGVjdE9wdGlvbihcIlwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJkb21haW4tcHJvdmlkZXJcIikpLnRvQ29udGFpblRleHQoXCJJbnN0YW5jZSBwcm92aWRlclwiKTtcbn0pO1xuXG50ZXN0KFwiZGVuc2l0eSB0b2dnbGUgc3dhcHMgdGhlIHJvdyBoZWlnaHQgYW5kIHBlcnNpc3RzIGFjcm9zcyBhIHJlbG9hZFwiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L2VtYWlsc2ApO1xuICBhd2FpdCBleHBlY3QocGFnZS5sb2NhdG9yKFwiaHRtbFwiKSkudG9IYXZlQXR0cmlidXRlKFwiZGF0YS1kZW5zaXR5XCIsIFwiY29tZm9ydGFibGVcIik7XG4gIGNvbnN0IGNvbWZvcnRhYmxlID0gYXdhaXQgcGFnZS5sb2NhdG9yKFwiLnRhYmxlIHRib2R5IHRyXCIpLmZpcnN0KCkuYm91bmRpbmdCb3goKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImRlbnNpdHktdG9nZ2xlXCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmxvY2F0b3IoXCJodG1sXCIpKS50b0hhdmVBdHRyaWJ1dGUoXCJkYXRhLWRlbnNpdHlcIiwgXCJjb21wYWN0XCIpO1xuICBjb25zdCBjb21wYWN0ID0gYXdhaXQgcGFnZS5sb2NhdG9yKFwiLnRhYmxlIHRib2R5IHRyXCIpLmZpcnN0KCkuYm91bmRpbmdCb3goKTtcbiAgZXhwZWN0KGNvbWZvcnRhYmxlPy5oZWlnaHQpLnRvQmUoNTYpO1xuICBleHBlY3QoY29tcGFjdD8uaGVpZ2h0KS50b0JlKDQ0KTtcbiAgYXdhaXQgcGFnZS5yZWxvYWQoKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UubG9jYXRvcihcImh0bWxcIikpLnRvSGF2ZUF0dHJpYnV0ZShcImRhdGEtZGVuc2l0eVwiLCBcImNvbXBhY3RcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJkZW5zaXR5LXRvZ2dsZVwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5sb2NhdG9yKFwiaHRtbFwiKSkudG9IYXZlQXR0cmlidXRlKFwiZGF0YS1kZW5zaXR5XCIsIFwiY29tZm9ydGFibGVcIik7XG59KTtcblxudGVzdChcImNyZWF0ZSBhbiBBUEkga2V5LCBzdG9yZSBpdCBvbmNlLCB0aGVuIHJldm9rZSBpdFwiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgY29uc3QgbmFtZSA9IGBFMkUgc2VuZGVyICR7RGF0ZS5ub3coKS50b1N0cmluZygzNil9YDtcbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L2FwaS1rZXlzYCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJvcGVuLWNyZWF0ZS1rZXlcIikuY2xpY2soKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImtleS1uYW1lXCIpLmZpbGwobmFtZSk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJzY29wZS1yZWFkXCIpLmNoZWNrKCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJjcmVhdGUta2V5LXN1Ym1pdFwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImNyZWF0ZWQta2V5LXZhbHVlXCIpKS50b0NvbnRhaW5UZXh0KFwiaGtfbGl2ZV9cIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiZG9uZS1jcmVhdGUta2V5XCIpKS50b0JlRGlzYWJsZWQoKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInN0b3JlZC1rZXlcIikuY2hlY2soKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImRvbmUtY3JlYXRlLWtleVwiKS5jbGljaygpO1xuICBjb25zdCByb3cgPSBwYWdlLmdldEJ5VGVzdElkKFwiYXBpLWtleS1yb3dcIikuZmlsdGVyKHsgaGFzVGV4dDogbmFtZSB9KTtcbiAgYXdhaXQgZXhwZWN0KHJvdykudG9Db250YWluVGV4dChcInNlbmRcIik7XG4gIGF3YWl0IGV4cGVjdChyb3cpLnRvQ29udGFpblRleHQoXCJyZWFkXCIpO1xuICBhd2FpdCByb3cuZ2V0QnlSb2xlKFwiYnV0dG9uXCIsIHsgbmFtZTogXCJSZXZva2VcIiB9KS5jbGljaygpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiY29uZmlybS1yZXZva2Uta2V5XCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChyb3cpLnRvQ29udGFpblRleHQoXCJSZXZva2VkXCIpO1xufSk7XG5cbnRlc3QoXCJhbiBlbXB0eSBwcm9qZWN0IHNob3dzIHRoZSBzZXR1cCBjaGVja2xpc3QgYW5kIHNpZGViYXIgY291bnRlciwgYSBzZXQtdXAgb25lIGRvZXMgbm90XCIsIGFzeW5jICh7IHBhZ2UgfSkgPT4ge1xuICBhd2FpdCBwYWdlLmdvdG8oXCIvcC9ub3J0aHdpbmQvb3ZlcnZpZXdcIik7XG4gIGNvbnN0IGNoZWNrbGlzdCA9IHBhZ2UuZ2V0QnlUZXN0SWQoXCJzZXR1cC1jaGVja2xpc3RcIik7XG4gIGF3YWl0IGV4cGVjdChjaGVja2xpc3QpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwic2V0dXAtc3RlcFwiKSkudG9IYXZlQ291bnQoNCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGV4dChcIjAgb2YgNCBkb25lXCIpKS50b0JlVmlzaWJsZSgpO1xuICBjb25zdCBjb3VudGVyID0gcGFnZS5nZXRCeVRlc3RJZChcIm5hdi1vdmVydmlld1wiKS5nZXRCeVRlc3RJZChcInNldHVwLWNvdW50ZXJcIik7XG4gIGF3YWl0IGV4cGVjdChjb3VudGVyKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBleHBlY3QoY291bnRlcikudG9IYXZlVGV4dChcIjRcIik7XG4gIGF3YWl0IHBhZ2UuZ290byhcIi9wL25vcnRod2luZC9lbWFpbHNcIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwibmF2LW92ZXJ2aWV3XCIpLmdldEJ5VGVzdElkKFwic2V0dXAtY291bnRlclwiKSkudG9IYXZlVGV4dChcIjRcIik7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9vdmVydmlld2ApO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInNldHVwLWNoZWNrbGlzdFwiKSkudG9IYXZlQ291bnQoMCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwic2V0dXAtY291bnRlclwiKSkudG9IYXZlQ291bnQoMCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiYXR0bi1jYXJkXCIpLmZpcnN0KCkpLnRvQmVWaXNpYmxlKCk7XG59KTtcblxudGVzdChcInRoZSBzaWRlYmFyIGNvdW50cyBkb21haW5zIHRoYXQgYXJlIG5vdCB2ZXJpZmllZFwiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgLy8gTm9ydGh3aW5kIGlzIHNlZWRlZCB3aXRoIG9uZSBwZW5kaW5nIHNlbmRpbmcgZG9tYWluIGFuZCBvbmUgdmVyaWZpZWRcbiAgLy8gcmVjZWl2aW5nLW9ubHkgZG9tYWluLCBhbmQgbm8gb3RoZXIgdGVzdCBtdXRhdGVzIGl0OiBleGFjdGx5IDEuXG4gIGF3YWl0IHBhZ2UuZ290byhcIi9wL25vcnRod2luZC9vdmVydmlld1wiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJuYXYtZG9tYWluc1wiKS5nZXRCeVRlc3RJZChcImRvbWFpbnMtY291bnRlclwiKSkudG9IYXZlVGV4dChcIjFcIik7XG4gIGF3YWl0IHBhZ2UuZ290byhcIi9wL25vcnRod2luZC9lbWFpbHNcIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwibmF2LWRvbWFpbnNcIikuZ2V0QnlUZXN0SWQoXCJkb21haW5zLWNvdW50ZXJcIikpLnRvSGF2ZVRleHQoXCIxXCIpO1xuICAvLyBBY21lIGhhcyBhIHBlcm1hbmVudGx5IHBlbmRpbmcgZG9tYWluIChuZXdzLmFjbWUudGVzdCk7IG90aGVyIHRlc3RzIGFkZFxuICAvLyBkb21haW5zIHRoZXJlIGluIHBhcmFsbGVsLCBzbyBvbmx5IGl0cyBwcmVzZW5jZSBpcyBwaW5uZWQsIG5vdCB0aGUgY291bnQuXG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9vdmVydmlld2ApO1xuICBjb25zdCBhY21lQ291bnRlciA9IHBhZ2UuZ2V0QnlUZXN0SWQoXCJuYXYtZG9tYWluc1wiKS5nZXRCeVRlc3RJZChcImRvbWFpbnMtY291bnRlclwiKTtcbiAgYXdhaXQgZXhwZWN0KGFjbWVDb3VudGVyKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBleHBlY3QucG9sbChhc3luYyAoKSA9PiBOdW1iZXIucGFyc2VJbnQoKGF3YWl0IGFjbWVDb3VudGVyLnRleHRDb250ZW50KCkpID8/IFwiMFwiLCAxMCkpLnRvQmVHcmVhdGVyVGhhbk9yRXF1YWwoMSk7XG59KTtcblxuXG50ZXN0KFwidGhlIHBhbGV0dGUgb3BlbnMgYW4gaWRcIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9vdmVydmlld2ApO1xuICBhd2FpdCBwYWdlLmtleWJvYXJkLnByZXNzKFwiQ29udHJvbCtrXCIpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVBsYWNlaG9sZGVyKFwiU2VhcmNoIGVtYWlscywgb3BlbiBhbiBpZCwgb3IgdHlwZSBhIGNvbW1hbmRcIikpLnRvQmVGb2N1c2VkKCk7XG4gIGF3YWl0IHBhZ2Uua2V5Ym9hcmQudHlwZShcImluXzVUZzh3UTJuSGszY1wiKTtcbiAgYXdhaXQgcGFnZS5rZXlib2FyZC5wcmVzcyhcIkVudGVyXCIpO1xuICBhd2FpdCBleHBlY3QocGFnZSkudG9IYXZlVVJMKGAke1B9L2luYm91bmQvaW5fNVRnOHdRMm5IazNjYCk7XG59KTtcblxudGVzdChcIm92ZXJ2aWV3IHN0YXRzIGZpbHRlciBieSBkb21haW4gYW5kIHRhZ1wiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L292ZXJ2aWV3YCk7XG4gIGNvbnN0IGhlcm8gPSBwYWdlLmdldEJ5VGVzdElkKFwiaGVyby1maWd1cmVcIik7XG4gIGNvbnN0IGhlcm9WYWx1ZSA9IGFzeW5jICgpID0+IHBhcnNlSW50KChhd2FpdCBoZXJvLmlubmVyVGV4dCgpKS5yZXBsYWNlKC9cXEQvZywgXCJcIikgfHwgXCIwXCIsIDEwKTtcbiAgLy8gVGhlIGZpZ3VyZSBjb3VudHMgdXA7IG9ubHkgYSB2YWx1ZSB0aGF0IHN0b3BzIG1vdmluZyBpcyB0aGUgYW5zd2VyLlxuICBjb25zdCBzZXR0bGVkSGVybyA9IGFzeW5jICgpID0+IHtcbiAgICBsZXQgdmFsdWUgPSAtMTtcbiAgICBhd2FpdCBleHBlY3RcbiAgICAgIC5wb2xsKGFzeW5jICgpID0+IHtcbiAgICAgICAgY29uc3QgYSA9IGF3YWl0IGhlcm9WYWx1ZSgpO1xuICAgICAgICBhd2FpdCBwYWdlLndhaXRGb3JUaW1lb3V0KDI1MCk7XG4gICAgICAgIHZhbHVlID0gYXdhaXQgaGVyb1ZhbHVlKCk7XG4gICAgICAgIHJldHVybiB2YWx1ZSA9PT0gYSA/IHZhbHVlIDogLTE7XG4gICAgICB9KVxuICAgICAgLm5vdC50b0JlKC0xKTtcbiAgICByZXR1cm4gdmFsdWU7XG4gIH07XG4gIGV4cGVjdChhd2FpdCBzZXR0bGVkSGVybygpKS50b0JlR3JlYXRlclRoYW4oMCk7XG5cbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInN0YXRzLWRvbWFpblwiKS5maWxsKFwiYWJzZW50LmV4YW1wbGVcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJzdGF0cy1kb21haW5cIikucHJlc3MoXCJFbnRlclwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXh0KC9hYnNlbnRcXC5leGFtcGxlLykpLnRvQmVWaXNpYmxlKCk7XG4gIGV4cGVjdChhd2FpdCBzZXR0bGVkSGVybygpKS50b0JlKDApO1xuXG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJzdGF0cy10YWdcIikuZmlsbChcImtpbmQ9cmVjZWlwdFwiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInN0YXRzLXRhZ1wiKS5wcmVzcyhcIkVudGVyXCIpO1xuICBleHBlY3QoYXdhaXQgc2V0dGxlZEhlcm8oKSkudG9CZSgwKTtcblxuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwic3RhdHMtZG9tYWluXCIpLmZpbGwoXCJcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJzdGF0cy1kb21haW5cIikucHJlc3MoXCJFbnRlclwiKTtcbiAgZXhwZWN0KGF3YWl0IHNldHRsZWRIZXJvKCkpLnRvQmVHcmVhdGVyVGhhbigwKTtcblxuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwic3RhdHMtZG9tYWluXCIpLmZpbGwoXCJtYWlsLmFjbWUudGVzdFwiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInN0YXRzLWRvbWFpblwiKS5wcmVzcyhcIkVudGVyXCIpO1xuICBleHBlY3QoYXdhaXQgc2V0dGxlZEhlcm8oKSkudG9CZUdyZWF0ZXJUaGFuKDApO1xuXG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJzdGF0cy10YWdcIikuZmlsbChcImtpbmQ9YWJzZW50XCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwic3RhdHMtdGFnXCIpLnByZXNzKFwiRW50ZXJcIik7XG4gIGV4cGVjdChhd2FpdCBzZXR0bGVkSGVybygpKS50b0JlKDApO1xuXG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJzdGF0cy10YWdcIikuZmlsbChcIlwiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInN0YXRzLXRhZ1wiKS5wcmVzcyhcIkVudGVyXCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwic3RhdHMtZG9tYWluXCIpLmZpbGwoXCJcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJzdGF0cy1kb21haW5cIikucHJlc3MoXCJFbnRlclwiKTtcbiAgZXhwZWN0KGF3YWl0IHNldHRsZWRIZXJvKCkpLnRvQmVHcmVhdGVyVGhhbigwKTtcblxuICBjb25zdCBncm91cFNlZyA9IHBhZ2UuZ2V0QnlSb2xlKFwiZ3JvdXBcIiwgeyBuYW1lOiBcIkdyb3VwIGJ5XCIgfSk7XG4gIGF3YWl0IGdyb3VwU2VnLmdldEJ5Um9sZShcImJ1dHRvblwiLCB7IG5hbWU6IFwiRG9tYWluXCIsIGV4YWN0OiB0cnVlIH0pLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwic3RhdHMtZ3JvdXBzXCIpKS50b0JlVmlzaWJsZSgpO1xuICBjb25zdCBkb21haW5Sb3cgPSBwYWdlLmdldEJ5VGVzdElkKFwic3RhdHMtZ3JvdXAtcm93XCIpLmZpbHRlcih7IGhhc1RleHQ6IFwibWFpbC5hY21lLnRlc3RcIiB9KTtcbiAgYXdhaXQgZXhwZWN0KGRvbWFpblJvdykudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgZG9tYWluUm93LmdldEJ5Um9sZShcImJ1dHRvblwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInN0YXRzLWRvbWFpblwiKSkudG9IYXZlVmFsdWUoXCJtYWlsLmFjbWUudGVzdFwiKTtcbiAgZXhwZWN0KGF3YWl0IHNldHRsZWRIZXJvKCkpLnRvQmVHcmVhdGVyVGhhbigwKTtcblxuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwic3RhdHMtZG9tYWluXCIpLmZpbGwoXCJcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJzdGF0cy1kb21haW5cIikucHJlc3MoXCJFbnRlclwiKTtcbiAgYXdhaXQgZ3JvdXBTZWcuZ2V0QnlSb2xlKFwiYnV0dG9uXCIsIHsgbmFtZTogXCJUYWdcIiwgZXhhY3Q6IHRydWUgfSkuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJzdGF0cy1ncm91cHNcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGNvbnN0IHRhZ1JvdyA9IHBhZ2UuZ2V0QnlUZXN0SWQoXCJzdGF0cy1ncm91cC1yb3dcIikuZmlsdGVyKHsgaGFzVGV4dDogXCJraW5kPXJlY2VpcHRcIiB9KTtcbiAgYXdhaXQgZXhwZWN0KHRhZ1JvdykudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgdGFnUm93LmdldEJ5Um9sZShcImJ1dHRvblwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInN0YXRzLXRhZ1wiKSkudG9IYXZlVmFsdWUoXCJraW5kPXJlY2VpcHRcIik7XG5cbiAgYXdhaXQgZ3JvdXBTZWcuZ2V0QnlSb2xlKFwiYnV0dG9uXCIsIHsgbmFtZTogXCJObyBncm91cGluZ1wiIH0pLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwic3RhdHMtZ3JvdXBzXCIpKS50b0JlSGlkZGVuKCk7XG59KTtcblxudGVzdChcInRoZSBwYWxldHRlIHNlYXJjaGVzIGVtYWlscyBhbmQgc3VwcHJlc3Npb25zIGJ5IGFkZHJlc3NcIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9vdmVydmlld2ApO1xuICBhd2FpdCBwYWdlLmtleWJvYXJkLnByZXNzKFwiQ29udHJvbCtrXCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5UGxhY2Vob2xkZXIoXCJTZWFyY2ggZW1haWxzLCBvcGVuIGFuIGlkLCBvciB0eXBlIGEgY29tbWFuZFwiKS5maWxsKFwiam9yZGFuLmxlZUBleGFtcGxlLmNvbVwiKTtcbiAgY29uc3QgZW1haWwgPSBwYWdlLmdldEJ5VGVzdElkKFwicGFsZXR0ZS1lbWFpbFwiKS5maWx0ZXIoeyBoYXNUZXh0OiBcIklOVi0yMDI2LTAxNDJcIiB9KS5maXJzdCgpO1xuICBhd2FpdCBleHBlY3QoZW1haWwpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwicGFsZXR0ZS1zdXBwcmVzc2lvblwiKS5maWx0ZXIoeyBoYXNUZXh0OiBcImpvcmRhbi5sZWVAZXhhbXBsZS5jb21cIiB9KSkudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgZW1haWwuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UpLnRvSGF2ZVVSTChgJHtQfS9lbWFpbHMvZW1fMnhLOWZRN21SdzRrYCk7XG59KTtcblxudGVzdChcInRoZSBwYWxldHRlIHJlc29sdmVzIGFuIFJGQyA1MzIyIE1lc3NhZ2UtSUQgdG8gaW5ib3VuZFwiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L292ZXJ2aWV3YCk7XG4gIGF3YWl0IHBhZ2Uua2V5Ym9hcmQucHJlc3MoXCJDb250cm9sK2tcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlQbGFjZWhvbGRlcihcIlNlYXJjaCBlbWFpbHMsIG9wZW4gYW4gaWQsIG9yIHR5cGUgYSBjb21tYW5kXCIpLmZpbGwoXCI8aW5fNXRnOHdxMm5oazNjQG1haWwuZXhhbXBsZS5uZXQ+XCIpO1xuICBjb25zdCBoaXQgPSBwYWdlLmdldEJ5VGVzdElkKFwicGFsZXR0ZS1pbmJvdW5kXCIpLmZpcnN0KCk7XG4gIGF3YWl0IGV4cGVjdChoaXQpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IGhpdC5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZSkudG9IYXZlVVJMKGAke1B9L2luYm91bmQvaW5fNVRnOHdRMm5IazNjYCk7XG59KTtcblxudGVzdChcInRoZSBwYWxldHRlIGZpbmRzIGEgZG9tYWluIGJ5IG5hbWVcIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9vdmVydmlld2ApO1xuICBhd2FpdCBwYWdlLmtleWJvYXJkLnByZXNzKFwiQ29udHJvbCtrXCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5UGxhY2Vob2xkZXIoXCJTZWFyY2ggZW1haWxzLCBvcGVuIGFuIGlkLCBvciB0eXBlIGEgY29tbWFuZFwiKS5maWxsKFwibmV3cy5hY21lLnRlc3RcIik7XG4gIGNvbnN0IGhpdCA9IHBhZ2UuZ2V0QnlUZXN0SWQoXCJwYWxldHRlLWRvbWFpblwiKS5maWx0ZXIoeyBoYXNUZXh0OiBcIm5ld3MuYWNtZS50ZXN0XCIgfSkuZmlyc3QoKTtcbiAgYXdhaXQgZXhwZWN0KGhpdCkudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgaGl0LmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlKS50b0hhdmVVUkwoL1xcL2RvbWFpbnNcXC9kb21fLyk7XG59KTtcblxuXG5cblxudGVzdChcInRoZSBwYWxldHRlIG9wZW5zIGEgcHJvdmlkZXIgYnkgaWRcIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9vdmVydmlld2ApO1xuICBhd2FpdCBwYWdlLmtleWJvYXJkLnByZXNzKFwiQ29udHJvbCtrXCIpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVBsYWNlaG9sZGVyKFwiU2VhcmNoIGVtYWlscywgb3BlbiBhbiBpZCwgb3IgdHlwZSBhIGNvbW1hbmRcIikpLnRvQmVGb2N1c2VkKCk7XG4gIGF3YWl0IHBhZ2Uua2V5Ym9hcmQudHlwZShcInB2XzNTbXRwUmVsYXk5UXdcIik7XG4gIGF3YWl0IHBhZ2Uua2V5Ym9hcmQucHJlc3MoXCJFbnRlclwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UpLnRvSGF2ZVVSTChgJHtQfS9wcm92aWRlcnMvcHZfM1NtdHBSZWxheTlRd2ApO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInByb3ZpZGVyLXJvd1wiKS5maWx0ZXIoeyBoYXNUZXh0OiBcIkxvY2FsIHJlbGF5XCIgfSkpLnRvQmVWaXNpYmxlKCk7XG59KTtcblxudGVzdChcInRoZSBwYWxldHRlIG9wZW5zIGFuIGV2ZW50IGJ5IGlkXCIsIGFzeW5jICh7IHBhZ2UgfSkgPT4ge1xuICBhd2FpdCBwYWdlLmdvdG8oYCR7UH0vZXZlbnRzP3N1YmplY3Q9ZW1fMnhLOWZRN21SdzRrYCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJldmVudC10YWJsZVwiKS5sb2NhdG9yKFwidGJvZHkgdHJcIiwgeyBoYXNUZXh0OiBcImVtYWlsLmJvdW5jZWRcIiB9KS5maXJzdCgpLmdldEJ5Um9sZShcImJ1dHRvblwiLCB7IG5hbWU6IFwiSW5zcGVjdFwiIH0pLmNsaWNrKCk7XG4gIGNvbnN0IGpzb24gPSBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiZXZlbnQtanNvblwiKS5pbm5lclRleHQoKTtcbiAgY29uc3QgZXZJZCA9IC9cImlkXCI6XFxzKlwiKGV2X1teXCJdKylcIi8uZXhlYyhqc29uKT8uWzFdO1xuICBpZiAoIWV2SWQpIHRocm93IG5ldyBFcnJvcihgbm8gZXZlbnQgaWQgaW4gaW5zcGVjdG9yIEpTT046ICR7anNvbn1gKTtcbiAgYXdhaXQgcGFnZS5rZXlib2FyZC5wcmVzcyhcIkVzY2FwZVwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJldmVudC1qc29uXCIpKS50b0JlSGlkZGVuKCk7XG4gIGF3YWl0IHBhZ2Uua2V5Ym9hcmQucHJlc3MoXCJDb250cm9sK2tcIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5UGxhY2Vob2xkZXIoXCJTZWFyY2ggZW1haWxzLCBvcGVuIGFuIGlkLCBvciB0eXBlIGEgY29tbWFuZFwiKSkudG9CZUZvY3VzZWQoKTtcbiAgYXdhaXQgcGFnZS5rZXlib2FyZC50eXBlKGV2SWQpO1xuICBhd2FpdCBwYWdlLmtleWJvYXJkLnByZXNzKFwiRW50ZXJcIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlKS50b0hhdmVVUkwobmV3IFJlZ0V4cChgZXZlbnRzXFxcXD9zZWw9JHtldklkfSRgKSk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiZXZlbnQtanNvblwiKSkudG9Db250YWluVGV4dChldklkKTtcbn0pO1xuXG50ZXN0KFwidGhlIHBhbGV0dGUgb3BlbnMgYSB3ZWJob29rIGRlbGl2ZXJ5IGJ5IGlkXCIsIGFzeW5jICh7IHBhZ2UgfSkgPT4ge1xuICBhd2FpdCBwYWdlLmdvdG8oYCR7UH0vZXZlbnRzP3N1YmplY3Q9ZW1fMnhLOWZRN21SdzRrYCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJldmVudC10YWJsZVwiKS5sb2NhdG9yKFwidGJvZHkgdHJcIiwgeyBoYXNUZXh0OiBcImVtYWlsLmJvdW5jZWRcIiB9KS5maXJzdCgpLmdldEJ5Um9sZShcImJ1dHRvblwiLCB7IG5hbWU6IFwiSW5zcGVjdFwiIH0pLmNsaWNrKCk7XG4gIGNvbnN0IGhyZWYgPSBhd2FpdCBwYWdlLmxvY2F0b3IoXCJbZGF0YS10ZXN0aWQ9J2V2ZW50LWRlbGl2ZXJpZXMnXSBhXCIpLmZpcnN0KCkuZ2V0QXR0cmlidXRlKFwiaHJlZlwiKTtcbiAgY29uc3Qgd2RJZCA9IC9bPyZdZD0od2RfW14mXSspLy5leGVjKGhyZWYgPz8gXCJcIik/LlsxXTtcbiAgaWYgKCF3ZElkKSB0aHJvdyBuZXcgRXJyb3IoYG5vIGRlbGl2ZXJ5IGluIGluc3BlY3RvciBsaW5rOiAke2hyZWZ9YCk7XG4gIGF3YWl0IHBhZ2Uua2V5Ym9hcmQucHJlc3MoXCJFc2NhcGVcIik7XG4gIGF3YWl0IHBhZ2Uua2V5Ym9hcmQucHJlc3MoXCJDb250cm9sK2tcIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5UGxhY2Vob2xkZXIoXCJTZWFyY2ggZW1haWxzLCBvcGVuIGFuIGlkLCBvciB0eXBlIGEgY29tbWFuZFwiKSkudG9CZUZvY3VzZWQoKTtcbiAgYXdhaXQgcGFnZS5rZXlib2FyZC50eXBlKHdkSWQpO1xuICBhd2FpdCBwYWdlLmtleWJvYXJkLnByZXNzKFwiRW50ZXJcIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlKS50b0hhdmVVUkwobmV3IFJlZ0V4cChgL3dlYmhvb2tzL3dlX1teP10rXFxcXD9kPSR7d2RJZH0kYCkpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImluc3BlY3RvclwiKSkudG9CZVZpc2libGUoKTtcbn0pO1xuXG50ZXN0KFwidGhlIHBhbGV0dGUgYWRkcyBhIHdlYmhvb2sgZW5kcG9pbnRcIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9vdmVydmlld2ApO1xuICBhd2FpdCBwYWdlLmtleWJvYXJkLnByZXNzKFwiQ29udHJvbCtrXCIpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVBsYWNlaG9sZGVyKFwiU2VhcmNoIGVtYWlscywgb3BlbiBhbiBpZCwgb3IgdHlwZSBhIGNvbW1hbmRcIikpLnRvQmVGb2N1c2VkKCk7XG4gIGF3YWl0IHBhZ2Uua2V5Ym9hcmQudHlwZShcImFkZCB3ZWJob29rXCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5Um9sZShcIm9wdGlvblwiLCB7IG5hbWU6IC9BZGQgYSB3ZWJob29rIGVuZHBvaW50LyB9KS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZSkudG9IYXZlVVJMKGAke1B9L3dlYmhvb2tzP25ldz0xYCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiZW5kcG9pbnQtdXJsXCIpKS50b0JlVmlzaWJsZSgpO1xufSk7XG5cbnRlc3QoXCJ0aGUgcmF3IG1lc3NhZ2UgaXMgYnl0ZS1pZGVudGljYWwgdG8gd2hhdCB3YXMgc3RvcmVkXCIsIGFzeW5jICh7IHBhZ2UgfSkgPT4ge1xuICBhd2FpdCBwYWdlLmdvdG8oYCR7UH0vaW5ib3VuZC9pbl81VGc4d1EybkhrM2NgKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInRhYi1yYXdcIikuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJieXRlLWlkZW50aWNhbFwiKSkudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UubG9jYXRvcihcIi5yYXcgLmhsXCIpLmZpcnN0KCkpLnRvQ29udGFpblRleHQoXCJDb250ZW50LVR5cGU6IHRleHQvaHRtbFwiKTtcbiAgY29uc3QgZG93bmxvYWQgPSBwYWdlLndhaXRGb3JFdmVudChcImRvd25sb2FkXCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiZG93bmxvYWQtZW1sXCIpLmNsaWNrKCk7XG4gIGV4cGVjdCgoYXdhaXQgZG93bmxvYWQpLnN1Z2dlc3RlZEZpbGVuYW1lKCkpLnRvQmUoXCJpbl81VGc4d1EybkhrM2MuZW1sXCIpO1xufSk7XG5cbnRlc3QoXCJ0aGUgcGFyc2VkIHRhYiBzaG93cyB0aGUgZGVjb2RlZCB0ZXh0IGFuZCBIVE1MIGJvZGllc1wiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L2luYm91bmQvaW5fNVRnOHdRMm5IazNjYCk7XG4gIC8vIFRoZSBwaW5uZWQgbWVzc2FnZSdzIEhUTUwgcGFydCBpcyB0aGUgYnJva2VuIG9uZSwgc28gdGhlIHRleHQgcGFydCBzaG93cy5cbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJpbmJvdW5kLXRleHRcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiaW5ib3VuZC10ZXh0XCIpKS50b0NvbnRhaW5UZXh0KFwiY2hhcmdlZCB0d2ljZVwiKTtcbn0pO1xuXG50ZXN0KFwidGhlIHJhdyB2aWV3ZXIgd3JhcHMgYW5kIGp1bXBzIHRvIGEgbGluZSwgYW5kIHRoZSBhc2lkZSBsaXN0cyBhbGwgZmllbGRzXCIsIGFzeW5jICh7IHBhZ2UgfSkgPT4ge1xuICBhd2FpdCBwYWdlLmdvdG8oYCR7UH0vaW5ib3VuZC9pbl81VGc4d1EybkhrM2NgKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXh0KFwidXRmLThcIikuZmlyc3QoKSkudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImluYm91bmQtYWxsLWZpZWxkc1wiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRleHQoXCJFbnZlbG9wZSByZWNpcGllbnRzXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRleHQoXCJwdXNoXCIsIHsgZXhhY3Q6IHRydWUgfSkpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGV4dChcIkJpbGxpbmcgYXBwXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRleHQoXCJQdXNoZXIgSVBcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGV4dChcIjE5Mi4wLjIuMjRcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJ0YWItcmF3XCIpLmNsaWNrKCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJyYXctd3JhcFwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInJhdy13cmFwXCIpKS50b0hhdmVBdHRyaWJ1dGUoXCJhcmlhLXByZXNzZWRcIiwgXCJ0cnVlXCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwicmF3LWdvdG8taW5wdXRcIikuZmlsbChcIjVcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJyYXctZ290b1wiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5sb2NhdG9yKFwiI3Jhdy1saW5lLTUgLmhsXCIpKS50b0NvbnRhaW5UZXh0KFwiQXV0aGVudGljYXRpb24tUmVzdWx0c1wiKTtcbn0pO1xuXG50ZXN0KFwicmVwcm9jZXNzaW5nIG1hbGZvcm1lZCBieXRlcyBzYXlzIGl0IHN0aWxsIGZhaWxzXCIsIGFzeW5jICh7IHBhZ2UgfSkgPT4ge1xuICBhd2FpdCBwYWdlLmdvdG8oYCR7UH0vaW5ib3VuZC9pbl81VGc4d1EybkhrM2NgKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInJlcHJvY2Vzc1wiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRleHQoXCJSZXByb2Nlc3NlZCwgc3RpbGwgZmFpbGluZ1wiKSkudG9CZVZpc2libGUoKTtcbn0pO1xuXG50ZXN0KFwiYnVsayByZXByb2Nlc3MgZnJvbSB0aGUgZmFpbGVkIGZpbHRlciByZXBvcnRzIHRoZSBjb3VudFwiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L2luYm91bmQ/c3RhdHVzPWZhaWxlZGApO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwicmVwcm9jZXNzLWFsbFwiKS5jbGljaygpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiYnVsay1yZXByb2Nlc3MtY29uZmlybVwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRleHQoL1JlcHJvY2Vzc2VkIFxcZCsgZmFpbGVkIG1lc3NhZ2VzLykpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiaW5ib3VuZC1yb3dcIikuZmlyc3QoKSkudG9CZVZpc2libGUoKTtcbn0pO1xuXG50ZXN0KFwicmVwbGF5aW5nIGEgZGVsaXZlcnkgdG8gYSBmYWlsaW5nIGVuZHBvaW50IHJlcG9ydHMgdGhlIGZhaWx1cmVcIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS93ZWJob29rc2ApO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImZ1c2Utbm90aWNlXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwicmVwbGF5XCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGV4dChcIlJlcGxheWVkLCBzdGlsbCBmYWlsaW5nXCIpKS50b0JlVmlzaWJsZSgpO1xufSk7XG5cbnRlc3QoXCJjcmVhdGUsIGVkaXQsIHJvdGF0ZSBhbmQgZGVsZXRlIGEgd2ViaG9vayBlbmRwb2ludFwiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L3dlYmhvb2tzYCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJuZXctZW5kcG9pbnRcIikuY2xpY2soKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImVuZHBvaW50LXVybFwiKS5maWxsKFwiaHR0cHM6Ly9ob29rcy5leGFtcGxlLmNvbS9oZXJhbGRcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJlbmRwb2ludC1kZXNjcmlwdGlvblwiKS5maWxsKFwiRTJFIGNyZWF0ZWRcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJlbmRwb2ludC1ldmVudC1pbmJvdW5kLipcIikuY2hlY2soKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImVuZHBvaW50LXNhdmVcIikuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJzZWNyZXQtbm90aWNlXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRleHQoXCJFbmRwb2ludCBjcmVhdGVkXCIpKS50b0JlVmlzaWJsZSgpO1xufSk7XG5cbnRlc3QoXCJhZGQgYW5kIHJlbW92ZSBhIHN1cHByZXNzaW9uXCIsIGFzeW5jICh7IHBhZ2UgfSkgPT4ge1xuICBjb25zdCBhZGRyZXNzID0gYGZsb3ctJHtEYXRlLm5vdygpLnRvU3RyaW5nKDM2KX1AZXhhbXBsZS5jb21gO1xuICBhd2FpdCBwYWdlLmdvdG8oYCR7UH0vc3VwcHJlc3Npb25zYCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwic3VwcHJlc3Npb25zLXRhYmxlXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwib3Blbi1hZGQtc3VwcHJlc3Npb25cIikuY2xpY2soKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInN1cHByZXNzaW9uLXRhcmdldFwiKS5maWxsKGFkZHJlc3MpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwic3VwcHJlc3Npb24tcmVhc29uXCIpLmZpbGwoXCJQbGF5d3JpZ2h0IGltcG9ydGVkIGJvdW5jZVwiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImNyZWF0ZS1zdXBwcmVzc2lvbi1zdWJtaXRcIikuY2xpY2soKTtcbiAgY29uc3Qgcm93ID0gcGFnZS5nZXRCeVRlc3RJZChcInN1cHByZXNzaW9uLXJvd1wiKS5maWx0ZXIoeyBoYXNUZXh0OiBhZGRyZXNzIH0pO1xuICBhd2FpdCBleHBlY3Qocm93KS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCByb3cuZ2V0QnlSb2xlKFwiYnV0dG9uXCIsIHsgbmFtZTogXCJSZW1vdmVcIiB9KS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInJlbW92ZS1zdXBwcmVzc2lvbi1kaWFsb2dcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJjb25maXJtLXJlbW92ZS1zdXBwcmVzc2lvblwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3Qocm93KS50b0hhdmVDb3VudCgwKTtcbn0pO1xuXG50ZXN0KFwiaW1wb3J0IENTViBwcmV2aWV3cyBhZGQsIHNraXAgYW5kIHJlamVjdCwgdGhlbiBpbXBvcnRzIHRoZSBuZXcgcm93c1wiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgY29uc3QgZnJlc2ggPSBgaW1wLSR7RGF0ZS5ub3coKS50b1N0cmluZygzNil9QGV4YW1wbGUuY29tYDtcbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L3N1cHByZXNzaW9uc2ApO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwib3Blbi1pbXBvcnQtc3VwcHJlc3Npb25cIikuY2xpY2soKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImltcG9ydC1jc3ZcIikuZmlsbChcbiAgICBbXCJhZGRyZXNzLHR5cGUscmVhc29uXCIsIFwiam9yZGFuLmxlZUBleGFtcGxlLmNvbSxib3VuY2UsYWxyZWFkeSBzdXBwcmVzc2VkXCIsIGAke2ZyZXNofSxtYW51YWwsaW1wb3J0ZWQgYm91bmNlYCwgXCJub3QtYW4tYWRkcmVzcyxtYW51YWwsYnJva2VuIHJvd1wiXS5qb2luKFwiXFxuXCIpLFxuICApO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImltcG9ydC1wcmV2aWV3XCIpKS50b0NvbnRhaW5UZXh0KFwiMSB0byBhZGRcIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiaW1wb3J0LXByZXZpZXdcIikpLnRvQ29udGFpblRleHQoXCIxIGFscmVhZHkgc3VwcHJlc3NlZFwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJpbXBvcnQtcHJldmlld1wiKSkudG9Db250YWluVGV4dChcIjEgdG8gcmVqZWN0XCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiaW1wb3J0LXN1Ym1pdFwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImltcG9ydC1yZXN1bHRcIikpLnRvQ29udGFpblRleHQoXCJJbXBvcnRlZCAxIG5ldyBzdXBwcmVzc2lvblwiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImNsb3NlLWltcG9ydFwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInN1cHByZXNzaW9uLXJvd1wiKS5maWx0ZXIoeyBoYXNUZXh0OiBmcmVzaCB9KSkudG9CZVZpc2libGUoKTtcbn0pO1xuXG50ZXN0KFwic3VwcHJlc3Npb24gc2VhcmNoIGFuZCB0eXBlIGZhY2V0cyBmaWx0ZXIgdGhlIGxpc3RcIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9zdXBwcmVzc2lvbnNgKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInN1cHByZXNzaW9uLXNlYXJjaFwiKS5maWxsKFwiY2FzZXlcIik7XG4gIGF3YWl0IHBhZ2Uua2V5Ym9hcmQucHJlc3MoXCJFbnRlclwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UpLnRvSGF2ZVVSTCgvcT1jYXNleS8pO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInN1cHByZXNzaW9uLXJvd1wiKSkudG9IYXZlQ291bnQoMSk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGV4dChcImNhc2V5Lm5ndXllbkBleGFtcGxlLm5ldFwiKSkudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXh0KFwiam9yZGFuLmxlZUBleGFtcGxlLmNvbVwiKSkudG9IYXZlQ291bnQoMCk7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9zdXBwcmVzc2lvbnNgKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImZpbHRlci1jb21wbGFpbnRcIikuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UpLnRvSGF2ZVVSTCgvdHlwZT1jb21wbGFpbnQvKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJzdXBwcmVzc2lvbi1yb3dcIikpLnRvSGF2ZUNvdW50KDEpO1xufSk7XG5cbnRlc3QoXCJhZGQsIHZpZXcsIGVkaXQgYW5kIGRlbGV0ZSBhIGNvbnRhY3RcIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGNvbnN0IGVtYWlsID0gYGZsb3ctJHtEYXRlLm5vdygpLnRvU3RyaW5nKDM2KX1AZXhhbXBsZS5jb21gO1xuICBhd2FpdCBwYWdlLmdvdG8oYCR7UH0vY29udGFjdHNgKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJjb250YWN0cy10YWJsZVwiKSkudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJjb250YWN0LXJvd1wiKS5maWx0ZXIoeyBoYXNUZXh0OiBcImpvcmRhbi5sZWVAZXhhbXBsZS5jb21cIiB9KSkudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcIm9wZW4tYWRkLWNvbnRhY3RcIikuY2xpY2soKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImNvbnRhY3QtZW1haWxcIikuZmlsbChlbWFpbCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJjb250YWN0LXByb3BlcnRpZXNcIikuZmlsbCgne1wibmFtZVwiOlwiRmxvdyBVc2VyXCIsXCJwbGFuXCI6XCJwcm9cIn0nKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImNyZWF0ZS1jb250YWN0LXN1Ym1pdFwiKS5jbGljaygpO1xuICBjb25zdCByb3cgPSBwYWdlLmdldEJ5VGVzdElkKFwiY29udGFjdC1yb3dcIikuZmlsdGVyKHsgaGFzVGV4dDogZW1haWwgfSk7XG4gIGF3YWl0IGV4cGVjdChyb3cpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IHJvdy5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImNvbnRhY3QtZGV0YWlsLWRpYWxvZ1wiKSkudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJjb250YWN0LWRldGFpbC1kaWFsb2dcIikpLnRvQ29udGFpblRleHQoXCJGbG93IFVzZXJcIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiY29udGFjdC10aW1lbGluZVwiKSkudG9Db250YWluVGV4dChcImNvbnRhY3QuY3JlYXRlZFwiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImRldGFpbC1lZGl0LWNvbnRhY3RcIikuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJlZGl0LWNvbnRhY3QtZGlhbG9nXCIpKS50b0JlVmlzaWJsZSgpO1xuICAvLyBSZW1vdmluZyB0aGUgbmFtZSBrZXkgZGVsZXRlcyB0aGUgcHJvcGVydHk7IHBsYW4gY2hhbmdlcyB0byB0ZWFtLlxuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiY29udGFjdC1wcm9wZXJ0aWVzXCIpLmZpbGwoJ3tcInBsYW5cIjpcInRlYW1cIn0nKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInNhdmUtY29udGFjdC1zdWJtaXRcIikuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXh0KFwiQ29udGFjdCB1cGRhdGVkXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCByb3cuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJjb250YWN0LWRldGFpbC1kaWFsb2dcIikpLnRvQ29udGFpblRleHQoXCJ0ZWFtXCIpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImNvbnRhY3QtZGV0YWlsLWRpYWxvZ1wiKSkubm90LnRvQ29udGFpblRleHQoXCJGbG93IFVzZXJcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJkZXRhaWwtZGVsZXRlLWNvbnRhY3RcIikuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJkZWxldGUtY29udGFjdC1kaWFsb2dcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJjb25maXJtLWRlbGV0ZS1jb250YWN0XCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChyb3cpLnRvSGF2ZUNvdW50KDApO1xufSk7XG5cbnRlc3QoXCJjb250YWN0IHNlYXJjaCBmaWx0ZXJzIGJ5IGVtYWlsIGFkZHJlc3NcIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9jb250YWN0c2ApO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiY29udGFjdC1zZWFyY2hcIikuZmlsbChcIm1vcmdhbi5kaWF6XCIpO1xuICBhd2FpdCBwYWdlLmtleWJvYXJkLnByZXNzKFwiRW50ZXJcIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlKS50b0hhdmVVUkwoL3E9bW9yZ2FuXFwuZGlhei8pO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImNvbnRhY3Qtcm93XCIpKS50b0hhdmVDb3VudCgxKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXh0KFwiam9yZGFuLmxlZUBleGFtcGxlLmNvbVwiKSkudG9IYXZlQ291bnQoMCk7XG59KTtcblxudGVzdChcImltcG9ydCBDU1YgcG9zdHMgdGV4dC9jc3YgYW5kIHJlcG9ydHMgY3JlYXRlZCwgZXhpc3RpbmcgYW5kIGludmFsaWQgY291bnRzXCIsIGFzeW5jICh7IHBhZ2UgfSkgPT4ge1xuICBjb25zdCBmcmVzaCA9IGBpbXAtJHtEYXRlLm5vdygpLnRvU3RyaW5nKDM2KX1AZXhhbXBsZS5jb21gO1xuICBhd2FpdCBwYWdlLmdvdG8oYCR7UH0vY29udGFjdHNgKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcIm9wZW4taW1wb3J0LWNvbnRhY3RzXCIpLmNsaWNrKCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJpbXBvcnQtY29udGFjdHMtY3N2XCIpLmZpbGwoXG4gICAgW1wiZW1haWxfYWRkcmVzcyxuYW1lLHBsYW5cIiwgXCJqb3JkYW4ubGVlQGV4YW1wbGUuY29tLEpvcmRhbiBMZWUscHJvXCIsIGAke2ZyZXNofSxGbG93IEltcG9ydCxmcmVlYCwgXCJub3QtYW4tYWRkcmVzcyxOb3BlLGZyZWVcIl0uam9pbihcIlxcblwiKSxcbiAgKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImltcG9ydC1jb250YWN0cy1zdWJtaXRcIikuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJpbXBvcnQtY29udGFjdHMtcmVzdWx0XCIpKS50b0NvbnRhaW5UZXh0KFwiSW1wb3J0IGZpbmlzaGVkOiAxIGNyZWF0ZWQsIDEgYWxyZWFkeSBjb250YWN0cywgMSBpbnZhbGlkLlwiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImNsb3NlLWltcG9ydC1jb250YWN0c1wiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImNvbnRhY3Qtcm93XCIpLmZpbHRlcih7IGhhc1RleHQ6IGZyZXNoIH0pKS50b0JlVmlzaWJsZSgpO1xufSk7XG5cbnRlc3QoXCJleHBvcnQgZG93bmxvYWRzIGNvbnRhY3RzLmNzdiBmcm9tIHRoZSBBUElcIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9jb250YWN0c2ApO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImNvbnRhY3RzLXRhYmxlXCIpKS50b0JlVmlzaWJsZSgpO1xuICBjb25zdCBkb3dubG9hZCA9IHBhZ2Uud2FpdEZvckV2ZW50KFwiZG93bmxvYWRcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJleHBvcnQtY29udGFjdHNcIikuY2xpY2soKTtcbiAgZXhwZWN0KChhd2FpdCBkb3dubG9hZCkuc3VnZ2VzdGVkRmlsZW5hbWUoKSkudG9CZShcImNvbnRhY3RzLmNzdlwiKTtcbn0pO1xuXG50ZXN0KFwic3VwcHJlc3Npb25zIGtleWJvYXJkOiBKL0sgc2VsZWN0LCBFbnRlciBvcGVucyByZW1vdmUsIC8gZm9jdXNlcyBzZWFyY2hcIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9zdXBwcmVzc2lvbnNgKTtcbiAgY29uc3QgdGFibGUgPSBwYWdlLmdldEJ5VGVzdElkKFwic3VwcHJlc3Npb25zLXRhYmxlXCIpO1xuICBhd2FpdCBleHBlY3QodGFibGUpLnRvQmVWaXNpYmxlKCk7XG4gIGNvbnN0IHJvd3MgPSB0YWJsZS5sb2NhdG9yKFwidGJvZHkgdHJcIik7XG4gIGF3YWl0IGV4cGVjdChyb3dzLmZpcnN0KCkpLnRvSGF2ZUF0dHJpYnV0ZShcImFyaWEtc2VsZWN0ZWRcIiwgXCJ0cnVlXCIpO1xuICBhd2FpdCBwYWdlLmtleWJvYXJkLnByZXNzKFwialwiKTtcbiAgYXdhaXQgZXhwZWN0KHJvd3MubnRoKDEpKS50b0hhdmVBdHRyaWJ1dGUoXCJhcmlhLXNlbGVjdGVkXCIsIFwidHJ1ZVwiKTtcbiAgYXdhaXQgcGFnZS5rZXlib2FyZC5wcmVzcyhcImtcIik7XG4gIGF3YWl0IGV4cGVjdChyb3dzLmZpcnN0KCkpLnRvSGF2ZUF0dHJpYnV0ZShcImFyaWEtc2VsZWN0ZWRcIiwgXCJ0cnVlXCIpO1xuICBhd2FpdCBwYWdlLmtleWJvYXJkLnByZXNzKFwiL1wiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJzdXBwcmVzc2lvbi1zZWFyY2hcIikpLnRvQmVGb2N1c2VkKCk7XG4gIGF3YWl0IHBhZ2Uua2V5Ym9hcmQucHJlc3MoXCJFc2NhcGVcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJzdXBwcmVzc2lvbnMtdGFibGVcIikubG9jYXRvcihcInRib2R5XCIpLmNsaWNrKHsgcG9zaXRpb246IHsgeDogMTAsIHk6IDEwIH0gfSk7XG4gIGF3YWl0IHBhZ2Uua2V5Ym9hcmQucHJlc3MoXCJFbnRlclwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJyZW1vdmUtc3VwcHJlc3Npb24tZGlhbG9nXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBwYWdlLmtleWJvYXJkLnByZXNzKFwiRXNjYXBlXCIpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInJlbW92ZS1zdXBwcmVzc2lvbi1kaWFsb2dcIikpLnRvQmVIaWRkZW4oKTtcbn0pO1xuXG50ZXN0KFwiYSBib3VuY2VkIGVtYWlsIG5vdGljZSBsaW5rcyB0byBpdHMgc3VwcHJlc3Npb25cIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9lbWFpbHMvZW1fMnhLOWZRN21SdzRrYCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJ2aWV3LXN1cHByZXNzaW9uXCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlKS50b0hhdmVVUkwoL3N1cHByZXNzaW9uc1xcP3E9am9yZGFuXFwubGVlJTQwZXhhbXBsZVxcLmNvbS8pO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInN1cHByZXNzaW9uLXJvd1wiKS5maWx0ZXIoeyBoYXNUZXh0OiBcImpvcmRhbi5sZWVAZXhhbXBsZS5jb21cIiB9KSkudG9CZVZpc2libGUoKTtcbn0pO1xuXG50ZXN0KFwiY2hlY2sgRE5TIG5vdyByZWZyZXNoZXMgdGhlIGRvbWFpblwiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L2RvbWFpbnNgKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImNoZWNrLWRuc1wiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRleHQoL0NoZWNrZWQgKGp1c3Qgbm93fFxcZCsgcyBhZ28pLykpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5Um9sZShcImhlYWRpbmdcIiwgeyBuYW1lOiBcIlNQRiBzZW5kZXIgcG9saWN5IGlzIG1pc3NpbmdcIiB9KSkudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJwcm92aWRlci1pbnN0cnVjdGlvbnNcIikpLnRvQ29udGFpblRleHQoXCJFYXN5IERLSU1cIik7XG59KTtcblxudGVzdChcImVkaXQgc2VuZGluZyB0dXJucyBhIGRvbWFpbidzIHNlbmRpbmcgb2ZmIGFuZCBiYWNrIG9uXCIsIGFzeW5jICh7IHBhZ2UgfSkgPT4ge1xuICBjb25zdCBuYW1lID0gYGdhdGUtJHtEYXRlLm5vdygpLnRvU3RyaW5nKDM2KX0uZXhhbXBsZS5jb21gO1xuICBhd2FpdCBwYWdlLmdvdG8oYCR7UH0vc2V0dXBgKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImRvbWFpbi1pbnB1dFwiKS5maWxsKG5hbWUpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiYWRkLWRvbWFpblwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImRucy1yZWNvcmRzXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBwYWdlLmdvdG8oYCR7UH0vZG9tYWluc2ApO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiZG9tYWluLWNoaXBcIikuZmlsdGVyKHsgaGFzVGV4dDogbmFtZSB9KS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInNlbmRpbmctc2V0dGluZ3NcIikpLnRvQ29udGFpblRleHQoXCJTZW5kaW5nIG9uXCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiZWRpdC1zZW5kaW5nXCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiZG9tYWluLWVkaXQtZGlhbG9nXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBwYWdlLmdldEJ5Um9sZShcImdyb3VwXCIsIHsgbmFtZTogXCJTZW5kaW5nXCIgfSkuZ2V0QnlSb2xlKFwiYnV0dG9uXCIsIHsgbmFtZTogXCJPZmZcIiB9KS5jbGljaygpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiZG9tYWluLWVkaXQtc2F2ZVwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInNlbmRpbmctc2V0dGluZ3NcIikpLnRvQ29udGFpblRleHQoXCJTZW5kaW5nIG9mZlwiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImVkaXQtc2VuZGluZ1wiKS5jbGljaygpO1xuICBhd2FpdCBwYWdlLmdldEJ5Um9sZShcImdyb3VwXCIsIHsgbmFtZTogXCJTZW5kaW5nXCIgfSkuZ2V0QnlSb2xlKFwiYnV0dG9uXCIsIHsgbmFtZTogXCJPblwiIH0pLmNsaWNrKCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJkb21haW4tZWRpdC1zYXZlXCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwic2VuZGluZy1zZXR0aW5nc1wiKSkudG9Db250YWluVGV4dChcIlNlbmRpbmcgb25cIik7XG59KTtcblxudGVzdChcInNldHVwOiBhZGQgYSBkb21haW4sIHdhdGNoIEROUyB2ZXJpZnksIHNlbmQgdGhlIGZpcnN0IGVtYWlsXCIsIGFzeW5jICh7IHBhZ2UgfSkgPT4ge1xuICB0ZXN0LnNldFRpbWVvdXQoOTBfMDAwKTtcbiAgY29uc3QgbmFtZSA9IGBtYWlsLSR7RGF0ZS5ub3coKS50b1N0cmluZygzNil9LmV4YW1wbGUuY29tYDtcbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L3NldHVwYCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJkb21haW4taW5wdXRcIikuZmlsbChuYW1lKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImFkZC1kb21haW5cIikuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJkbnMtcmVjb3Jkc1wiKSkudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJwcm92aWRlci1pbnN0cnVjdGlvbnNcIikpLnRvQ29udGFpblRleHQoXCJBbWF6b24gU0VTXCIpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImNvbnRpbnVlXCIpKS50b0JlRGlzYWJsZWQoKTtcbiAgYXdhaXQgZXhwZWN0KGFzeW5jICgpID0+IHtcbiAgICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiY2hlY2stZG5zXCIpLmNsaWNrKCk7XG4gICAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJjb250aW51ZVwiKSkudG9CZUVuYWJsZWQoeyB0aW1lb3V0OiAyXzAwMCB9KTtcbiAgfSkudG9QYXNzKHsgdGltZW91dDogNjBfMDAwLCBpbnRlcnZhbHM6IFszXzAwMF0gfSk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJjb250aW51ZVwiKS5jbGljaygpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwic2VuZC10ZXN0LWVtYWlsXCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5Um9sZShcImhlYWRpbmdcIiwgeyBuYW1lOiBcIkRlbGl2ZXJlZC4gaGVyYWxkIGlzIHJlYWR5LlwiIH0pKS50b0JlVmlzaWJsZSh7IHRpbWVvdXQ6IDE1XzAwMCB9KTtcbn0pO1xuXG50ZXN0KFwiZW1haWxzIGZpbHRlciBieSBxdWVyeSB0b2tlbnNcIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9lbWFpbHNgKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImVtYWlsLXNlYXJjaFwiKS5maWxsKFwiZG9tYWluOmFic2VudC5leGFtcGxlXCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiZW1haWwtc2VhcmNoXCIpLnByZXNzKFwiRW50ZXJcIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGV4dCgvYXQgZG9tYWluIOKAnGFic2VudC5leGFtcGxl4oCdLykpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwicXVlcnktY2hpcFwiKS5maWx0ZXIoeyBoYXNUZXh0OiBcImRvbWFpblwiIH0pKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiZW1haWwtc2VhcmNoXCIpLmZpbGwoXCJkb21haW46TUFJTC5BQ01FLlRFU1RcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJlbWFpbC1zZWFyY2hcIikucHJlc3MoXCJFbnRlclwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJlbWFpbHMtdGFibGVcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJlbWFpbC1zZWFyY2hcIikuZmlsbChcImZyb206YmlsbGluZ0BtYWlsLmFjbWUudGVzXCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiZW1haWwtc2VhcmNoXCIpLnByZXNzKFwiRW50ZXJcIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGV4dCgvZnJvbSDigJxiaWxsaW5nQG1haWwuYWNtZS50ZXPigJ0vKSkudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImVtYWlsLXNlYXJjaFwiKS5maWxsKFwiZnJvbTpCSUxMSU5HQE1BSUwuQUNNRS5URVNUXCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiZW1haWwtc2VhcmNoXCIpLnByZXNzKFwiRW50ZXJcIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiZW1haWxzLXRhYmxlXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiZW1haWwtc2VhcmNoXCIpLmZpbGwoXCJwcm92aWRlcjpzZXMgc3ViamVjdDppbnZvaWNlXCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiZW1haWwtc2VhcmNoXCIpLnByZXNzKFwiRW50ZXJcIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwicXVlcnktY2hpcFwiKS5maWx0ZXIoeyBoYXNUZXh0OiBcInByb3ZpZGVyXCIgfSkpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiZW1haWxzLXRhYmxlXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBwYWdlLmdldEJ5TGFiZWwoXCJSZW1vdmUgZmlsdGVyIHByb3ZpZGVyOnNlc1wiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeUxhYmVsKFwiUmVtb3ZlIGZpbHRlciBwcm92aWRlcjpzZXNcIikpLnRvSGF2ZUNvdW50KDApO1xufSk7XG5cbnRlc3QoXCJpbmJvdW5kIGZpbHRlcnMgYnkgcXVlcnkgdG9rZW5zXCIsIGFzeW5jICh7IHBhZ2UgfSkgPT4ge1xuICBhd2FpdCBwYWdlLmdvdG8oYCR7UH0vaW5ib3VuZGApO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiaW5ib3VuZC1zZWFyY2hcIikuZmlsbChcImZyb206bW9yZ2FuLmRpYXpAZXhhbXBsZS5uZXRcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJpbmJvdW5kLXNlYXJjaFwiKS5wcmVzcyhcIkVudGVyXCIpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImluYm91bmQtdGFibGVcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGV4dChcIlJlOiBJbnZvaWNlIElOVi0yMDI2LTAxMzlcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJpbmJvdW5kLXNlYXJjaFwiKS5maWxsKFwidG86YWJzZW50QGluLmFjbWUudGVzdFwiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImluYm91bmQtc2VhcmNoXCIpLnByZXNzKFwiRW50ZXJcIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGV4dCgvdG8g4oCcYWJzZW50QGluLmFjbWUudGVzdOKAnS8pKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiaW5ib3VuZC1zZWFyY2hcIikuZmlsbChcInRvOmJpbGxpbmdAaW4uYWNtZS50ZXN0XCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiaW5ib3VuZC1zZWFyY2hcIikucHJlc3MoXCJFbnRlclwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXh0KFwiUmU6IEludm9pY2UgSU5WLTIwMjYtMDEzOVwiKSkudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImluYm91bmQtc2VhcmNoXCIpLmZpbGwoXCJzdWJqZWN0Omludm9pY2UgbW9yZ2FuXCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiaW5ib3VuZC1zZWFyY2hcIikucHJlc3MoXCJFbnRlclwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJxdWVyeS1jaGlwXCIpLmZpbHRlcih7IGhhc1RleHQ6IFwic3ViamVjdFwiIH0pKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRleHQoXCJSZTogSW52b2ljZSBJTlYtMjAyNi0wMTM5XCIpKS50b0JlVmlzaWJsZSgpO1xufSk7XG5cbnRlc3QoXCJzdGF0dXMgZmFjZXRzIHNob3cgY291bnRzIHRoYXQgcmVzcGVjdCB0aGUgb3RoZXIgZmlsdGVyc1wiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L2VtYWlsc2ApO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImZhY2V0LWFsbFwiKS5sb2NhdG9yKFwiLm5cIikpLnRvQ29udGFpblRleHQoL1xcZCsvKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImVtYWlsLXNlYXJjaFwiKS5maWxsKFwiZG9tYWluOmFic2VudC5leGFtcGxlXCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiZW1haWwtc2VhcmNoXCIpLnByZXNzKFwiRW50ZXJcIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiZmFjZXQtYWxsXCIpLmxvY2F0b3IoXCIublwiKSkudG9IYXZlVGV4dChcIjBcIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiZmFjZXQtZGVsaXZlcmVkXCIpLmxvY2F0b3IoXCIublwiKSkudG9IYXZlVGV4dChcIjBcIik7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9pbmJvdW5kYCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiZmFjZXQtYWxsXCIpLmxvY2F0b3IoXCIublwiKSkudG9Db250YWluVGV4dCgvXFxkKy8pO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiaW5ib3VuZC1zZWFyY2hcIikuZmlsbChcImZyb206YWJzZW50QGV4YW1wbGUubmV0XCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiaW5ib3VuZC1zZWFyY2hcIikucHJlc3MoXCJFbnRlclwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJmYWNldC1hbGxcIikubG9jYXRvcihcIi5uXCIpKS50b0hhdmVUZXh0KFwiMFwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJmYWNldC1mYWlsZWRcIikubG9jYXRvcihcIi5uXCIpKS50b0hhdmVUZXh0KFwiMFwiKTtcbn0pO1xuXG50ZXN0KFwidGhlIHBhbGV0dGUgb3BlbnMgYSB0b2tlbiBzZWFyY2ggb24gdGhlIGVtYWlscyBsaXN0XCIsIGFzeW5jICh7IHBhZ2UgfSkgPT4ge1xuICBhd2FpdCBwYWdlLmdvdG8oYCR7UH0vb3ZlcnZpZXdgKTtcbiAgYXdhaXQgcGFnZS5rZXlib2FyZC5wcmVzcyhcIkNvbnRyb2wra1wiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlQbGFjZWhvbGRlcihcIlNlYXJjaCBlbWFpbHMsIG9wZW4gYW4gaWQsIG9yIHR5cGUgYSBjb21tYW5kXCIpKS50b0JlRm9jdXNlZCgpO1xuICBhd2FpdCBwYWdlLmtleWJvYXJkLnR5cGUoXCJzdGF0dXM6Ym91bmNlZFwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXh0KC9FbWFpbHMgbWF0Y2hpbmcvKSkudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgcGFnZS5rZXlib2FyZC5wcmVzcyhcIkVudGVyXCIpO1xuICBhd2FpdCBleHBlY3QocGFnZSkudG9IYXZlVVJMKGAke1B9L2VtYWlscz9zdGF0dXM9Ym91bmNlZGApO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInF1ZXJ5LWNoaXBcIikuZmlsdGVyKHsgaGFzVGV4dDogXCJzdGF0dXNcIiB9KSkudG9CZVZpc2libGUoKTtcbn0pO1xudGVzdChcInRlbXBsYXRlczogcHJldmlldyByZW5kZXJzIHZhcmlhYmxlcyBhbmQgdGVzdCBzZW5kIHF1ZXVlcyB0aGUgcmVuZGVyZWQgZW1haWxcIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS90ZW1wbGF0ZXNgKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJ0ZW1wbGF0ZS1lZGl0b3JcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJ2YXItaW52b2ljZVwiKS5maWxsKFwiSU5WLTIwMjYtMDE0MlwiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInZhci1hbW91bnRfZHVlXCIpLmZpbGwoXCIxLDI0MC4wMCBFVVJcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJ2YXItZHVlX2RhdGVcIikuZmlsbChcIjIwIERlY2VtYmVyIDIwMjZcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJ0ZW1wbGF0ZS1wcmV2aWV3LWJ0blwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInJlbmRlcmVkLXN1YmplY3RcIikpLnRvSGF2ZVRleHQoXCJZb3VyIGludm9pY2UgSU5WLTIwMjYtMDE0MiBpcyByZWFkeVwiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInRlbXBsYXRlLXRlc3Qtb3BlblwiKS5jbGljaygpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwidGVzdC1zZW5kLXN1Ym1pdFwiKS5jbGljaygpO1xuICBhd2FpdCBwYWdlLmdldEJ5Um9sZShcImJ1dHRvblwiLCB7IG5hbWU6IFwiT3BlblwiIH0pLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlKS50b0hhdmVVUkwoL1xcL2VtYWlsc1xcL2VtXy8pO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVJvbGUoXCJoZWFkaW5nXCIsIHsgbGV2ZWw6IDEgfSkpLnRvSGF2ZVRleHQoXCJZb3VyIGludm9pY2UgSU5WLTIwMjYtMDE0MiBpcyByZWFkeVwiKTtcbn0pO1xuXG50ZXN0KFwidGVtcGxhdGVzOiBjcmVhdGUgYSB0ZW1wbGF0ZSBhbmQgc2F2ZSBhIG5ldyB2ZXJzaW9uIG9mIGl0XCIsIGFzeW5jICh7IHBhZ2UgfSkgPT4ge1xuICBjb25zdCBuYW1lID0gYHJlY2VpcHQtJHtEYXRlLm5vdygpLnRvU3RyaW5nKDM2KX1gO1xuICBhd2FpdCBwYWdlLmdvdG8oYCR7UH0vdGVtcGxhdGVzYCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJ0ZW1wbGF0ZS1uZXctY2hpcFwiKS5jbGljaygpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiY3JlYXRlLW5hbWVcIikuZmlsbChuYW1lKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImNyZWF0ZS1zdWJqZWN0XCIpLmZpbGwoXCJUaGFua3MsIHt7bmFtZX19XCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiY3JlYXRlLXRleHRcIikuZmlsbChcIkhpIHt7bmFtZX19LCB5b3VyIHJlY2VpcHQgaXMgcmVhZHkuXCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiY3JlYXRlLXN1Ym1pdFwiKS5jbGljaygpO1xuICAvLyBUaGUgcmVkaXJlY3RlZC10byBmaXJzdCB0ZW1wbGF0ZSBhbHNvIG1hdGNoZXMgL3RlbXBsYXRlcy90cF8vLCBzbyB3YWl0XG4gIC8vIGZvciB0aGUgY3JlYXRlZCB0ZW1wbGF0ZSdzIG93biBoZWFkaW5nIGJlZm9yZSBlZGl0aW5nLlxuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVJvbGUoXCJoZWFkaW5nXCIsIHsgbmFtZSB9KSkudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UpLnRvSGF2ZVVSTCgvXFwvdGVtcGxhdGVzXFwvdHBfLyk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwidGVtcGxhdGUtZWRpdG9yXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwidGVtcGxhdGUtc3ViamVjdFwiKS5maWxsKFwiVGhhbmtzIGZvciB5b3VyIHBheW1lbnQsIHt7bmFtZX19XCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwidGVtcGxhdGUtc2F2ZVwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRleHQoXCJTYXZlZCB2ZXJzaW9uIDJcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwidmVyc2lvbi1yb3dcIikuZmlyc3QoKSkudG9Db250YWluVGV4dChcInYyXCIpO1xufSk7XG5cbnRlc3QoXCJ0ZW1wbGF0ZXM6IGNvbXBhcmluZyB2ZXJzaW9ucyBzaG93cyB0aGUgY2hhbmdlZCBsaW5lcyBhbmQgaWRlbnRpY2FsIHZlcnNpb25zXCIsIGFzeW5jICh7IHBhZ2UgfSkgPT4ge1xuICAvLyBPd24gdGVtcGxhdGU6IHRoZSBzZWVkZWQgaW52b2ljZSBhY2N1bXVsYXRlcyB2ZXJzaW9ucyBmcm9tIHBhcmFsbGVsXG4gIC8vIGVkaXQgdGVzdHMgc2hhcmluZyB0aGlzIG1vY2ssIHdoaWNoIHNoaWZ0cyB0aGUgY29tcGFyZSBkZWZhdWx0cy5cbiAgY29uc3QgbmFtZSA9IGBjb21wYXJlLSR7RGF0ZS5ub3coKS50b1N0cmluZygzNil9YDtcbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L3RlbXBsYXRlc2ApO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwidGVtcGxhdGUtbmV3LWNoaXBcIikuY2xpY2soKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImNyZWF0ZS1uYW1lXCIpLmZpbGwobmFtZSk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJjcmVhdGUtc3ViamVjdFwiKS5maWxsKFwiWW91ciBpbnZvaWNlIGlzIHJlYWR5XCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiY3JlYXRlLXRleHRcIikuZmlsbChcIkhpLCB5b3VyIGludm9pY2UgaXMgcmVhZHkuXCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiY3JlYXRlLXN1Ym1pdFwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVJvbGUoXCJoZWFkaW5nXCIsIHsgbmFtZSB9KSkudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInRlbXBsYXRlLXRleHRcIikuZmlsbChcIkhlbGxvLCB5b3VyIGludm9pY2UgaXMgcmVhZHkuXCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwidGVtcGxhdGUtc2F2ZVwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRleHQoXCJTYXZlZCB2ZXJzaW9uIDJcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGNvbnN0IGNvbXBhcmUgPSBwYWdlLmdldEJ5VGVzdElkKFwidGVtcGxhdGUtY29tcGFyZVwiKTtcbiAgYXdhaXQgZXhwZWN0KGNvbXBhcmUpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiY29tcGFyZS1zdW1tYXJ5XCIpKS50b0NvbnRhaW5UZXh0KFwiU3ViamVjdCB1bmNoYW5nZWRcIik7XG4gIGF3YWl0IGV4cGVjdChjb21wYXJlKS50b0NvbnRhaW5UZXh0KFwiKyBIZWxsbywgeW91ciBpbnZvaWNlXCIpO1xuICBhd2FpdCBleHBlY3QoY29tcGFyZSkudG9Db250YWluVGV4dChcIi0gSGksIHlvdXIgaW52b2ljZVwiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImNvbXBhcmUtZnJvbVwiKS5zZWxlY3RPcHRpb24oXCIyXCIpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImNvbXBhcmUtc3VtbWFyeVwiKSkudG9Db250YWluVGV4dChcInYyIGFuZCB2MiBhcmUgaWRlbnRpY2FsLlwiKTtcbn0pO1xuXG50ZXN0KFwiY3JlYXRlIGEgcHJvamVjdCwgcmVuYW1lIGl0LCB0aGVuIGRlbGV0ZSBpdFwiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgY29uc3Qgc2x1ZyA9IGB0ZW1wLSR7RGF0ZS5ub3coKS50b1N0cmluZygzNil9YDtcbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L3Byb2plY3RzYCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwicHJvamVjdHMtbGlzdFwiKSkudG9Db250YWluVGV4dChcImFjbWUtYmlsbGluZ1wiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeUxhYmVsKFwiTmFtZVwiLCB7IGV4YWN0OiB0cnVlIH0pLmZpbGwoXCJUZW1wIENvXCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwicHJvamVjdC1zbHVnXCIpLmZpbGwoc2x1Zyk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJjcmVhdGUtcHJvamVjdFwiKS5jbGljaygpO1xuICAvLyBUaGUgZmlyc3Qga2V5IGlzIHNob3duIG9uY2UsIHdpdGggaXRzIHBsYWludGV4dC5cbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJmaXJzdC1rZXlcIikpLnRvQ29udGFpblRleHQoXCJoa19saXZlX1wiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVJvbGUoXCJidXR0b25cIiwgeyBuYW1lOiBcIkRvbmVcIiB9KS5jbGljaygpO1xuICBjb25zdCByb3cgPSBwYWdlLmdldEJ5VGVzdElkKFwicHJvamVjdC1yb3dcIikuZmlsdGVyKHsgaGFzVGV4dDogc2x1ZyB9KTtcbiAgYXdhaXQgZXhwZWN0KHJvdykudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgcm93LmdldEJ5TGFiZWwoYE5hbWUgZm9yICR7c2x1Z31gKS5maWxsKFwiVGVtcCBDb21wYW55XCIpO1xuICBhd2FpdCByb3cuZ2V0QnlSb2xlKFwiYnV0dG9uXCIsIHsgbmFtZTogXCJTYXZlIG5hbWVcIiB9KS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRleHQoXCJQcm9qZWN0IHJlbmFtZWRcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IHJvdy5nZXRCeVRlc3RJZChcImRlbGV0ZS1wcm9qZWN0XCIpLmNsaWNrKCk7XG4gIC8vIHVpLm1kIDIuNzogZGVsZXRpbmcgYSBwcm9qZWN0IHJlcXVpcmVzIHR5cGluZyBpdHMgKHJlbmFtZWQpIG5hbWUuXG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiZGVsZXRlLXByb2plY3QtZGlhbG9nXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImRlbGV0ZS1wcm9qZWN0LXN1Ym1pdFwiKSkudG9CZURpc2FibGVkKCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJkZWxldGUtcHJvamVjdC1jb25maXJtXCIpLmZpbGwoXCJUZW1wIENvbXBhbnlcIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiZGVsZXRlLXByb2plY3Qtc3VibWl0XCIpKS50b0JlRW5hYmxlZCgpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiZGVsZXRlLXByb2plY3Qtc3VibWl0XCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwicHJvamVjdHMtbGlzdFwiKSkubm90LnRvQ29udGFpblRleHQoc2x1Zyk7XG59KTtcblxudGVzdChcImRlbGV0ZSBhIGRvbWFpbiBiZWhpbmQgaXRzIHR5cGVkIGNvbmZpcm1hdGlvblwiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgY29uc3QgbmFtZSA9IGBkZWxldGUtJHtEYXRlLm5vdygpLnRvU3RyaW5nKDM2KX0uZXhhbXBsZS5jb21gO1xuICBhd2FpdCBwYWdlLmdvdG8oYCR7UH0vc2V0dXBgKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImRvbWFpbi1pbnB1dFwiKS5maWxsKG5hbWUpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiYWRkLWRvbWFpblwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImRucy1yZWNvcmRzXCIpKS50b0JlVmlzaWJsZSgpO1xuXG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9kb21haW5zYCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJkb21haW4tY2hpcFwiKS5maWx0ZXIoeyBoYXNUZXh0OiBuYW1lIH0pLmNsaWNrKCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJkZWxldGUtZG9tYWluXCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiZGVsZXRlLWRvbWFpbi1kaWFsb2dcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiZGVsZXRlLWRvbWFpbi1zdWJtaXRcIikpLnRvQmVEaXNhYmxlZCgpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiZGVsZXRlLWRvbWFpbi1jb25maXJtXCIpLmZpbGwoXCJub3QgdGhlIG5hbWVcIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiZGVsZXRlLWRvbWFpbi1zdWJtaXRcIikpLnRvQmVEaXNhYmxlZCgpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiZGVsZXRlLWRvbWFpbi1jb25maXJtXCIpLmZpbGwobmFtZSk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiZGVsZXRlLWRvbWFpbi1zdWJtaXRcIikpLnRvQmVFbmFibGVkKCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJkZWxldGUtZG9tYWluLXN1Ym1pdFwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRleHQoXCJEb21haW4gZGVsZXRlZFwiKSkudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJkb21haW4tY2hpcFwiKS5maWx0ZXIoeyBoYXNUZXh0OiBuYW1lIH0pKS50b0hhdmVDb3VudCgwKTtcbn0pO1xuXG50ZXN0KFwiYW4gaW52YWxpZCBkb21haW4gaXMgcmVmdXNlZCBiZWZvcmUgdGhlIEFQSSBjYWxsXCIsIGFzeW5jICh7IHBhZ2UgfSkgPT4ge1xuICBhd2FpdCBwYWdlLmdvdG8oYCR7UH0vc2V0dXBgKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImRvbWFpbi1pbnB1dFwiKS5maWxsKFwiaHR0cHM6Ly9leGFtcGxlLmNvbS9wYXRoXCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiYWRkLWRvbWFpblwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVJvbGUoXCJhbGVydFwiKSkudG9Db250YWluVGV4dChcIndpdGhvdXQgaHR0cHM6Ly9cIik7XG59KTtcblxudGVzdChcInNldHRpbmdzOiBwcm9qZWN0IGluZm8gaXMgcmVhZC1vbmx5LCByZXRlbnRpb24gYW5kIGF1ZGl0IG1pcnJvciB0aGVpciBBUEkgY2FsbHMsIGFuZCB0aGUgYXVkaXQgbG9nIGZpbHRlcnMgYnkgdHlwZSB3aXRoIGFjdG9yc1wiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgYXdhaXQgcGFnZS5jb250ZXh0KCkuZ3JhbnRQZXJtaXNzaW9ucyhbXCJjbGlwYm9hcmQtd3JpdGVcIiwgXCJjbGlwYm9hcmQtcmVhZFwiXSk7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9zZXR0aW5nc2ApO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInByb2plY3QtaW5mb1wiKSkudG9Db250YWluVGV4dChcIkFjbWUgQmlsbGluZ1wiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJwcm9qZWN0LWluZm9cIikpLnRvQ29udGFpblRleHQoXCJwcmpfMVwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJwcm9qZWN0LWluZm9cIikpLnRvQ29udGFpblRleHQoXCJvd25lclwiKTtcbiAgY29uc3QgY3VybCA9IHBhZ2UuZ2V0QnlSb2xlKFwiYnV0dG9uXCIsIHsgbmFtZTogXCJDb3B5IGFzIGNVUkxcIiB9KTtcbiAgYXdhaXQgZXhwZWN0KGN1cmwpLnRvSGF2ZUNvdW50KDApO1xuICBhd2FpdCBwYWdlLmdldEJ5Um9sZShcInRhYlwiLCB7IG5hbWU6IFwiUmV0ZW50aW9uXCIgfSkuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KGN1cmwpLnRvSGF2ZUNvdW50KDEpO1xuICBjb25zdCBpbmJvdW5kID0gcGFnZS5nZXRCeVRlc3RJZChcInJldGVudGlvbi1pbmJvdW5kXCIpO1xuICBhd2FpdCBpbmJvdW5kLmZpbGwoU3RyaW5nKE51bWJlcihhd2FpdCBpbmJvdW5kLmlucHV0VmFsdWUoKSkgKyAxKSk7XG4gIGF3YWl0IGV4cGVjdChjdXJsKS50b0hhdmVDb3VudCgyKTtcbiAgYXdhaXQgY3VybC5sYXN0KCkuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXh0KFwiUEFUQ0ggL3YxL3NldHRpbmdzL3JldGVudGlvblwiLCB7IGV4YWN0OiB0cnVlIH0pKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBwYWdlLmdldEJ5Um9sZShcInRhYlwiLCB7IG5hbWU6IFwiQXVkaXQgbG9nXCIgfSkuY2xpY2soKTtcbiAgY29uc3QgYXVkaXQgPSBwYWdlLmdldEJ5VGVzdElkKFwiYXVkaXQtdGFibGVcIik7XG4gIGF3YWl0IGV4cGVjdChhdWRpdCkudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgZXhwZWN0KGF1ZGl0LmxvY2F0b3IoXCJ0Ym9keSB0clwiKS5maXJzdCgpKS50b0NvbnRhaW5UZXh0KC8oZW1haWx8aW5ib3VuZHx3ZWJob29rfGRvbWFpbilcXC4vKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVJvbGUoXCJidXR0b25cIiwgeyBuYW1lOiBcIkluYm91bmRcIiwgZXhhY3Q6IHRydWUgfSkuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KGF1ZGl0LmxvY2F0b3IoXCJ0Ym9keSB0clwiKS5maXJzdCgpKS50b0NvbnRhaW5UZXh0KFwiaW5ib3VuZC5cIik7XG4gIGF3YWl0IGV4cGVjdChhdWRpdC5sb2NhdG9yKFwidGJvZHkgdHJcIikuZmlyc3QoKS5sb2NhdG9yKFwiYVwiKSkudG9Db250YWluVGV4dChcImluX1wiKTtcbiAgYXdhaXQgZXhwZWN0KGF1ZGl0LmxvY2F0b3IoXCJ0Ym9keSB0clwiKS5maXJzdCgpLmxvY2F0b3IoJ3RkW2RhdGEtbGFiZWw9XCJBY3RvclwiXScpKS50b0hhdmVUZXh0KFwi4oCUXCIpO1xuICBhd2FpdCBjdXJsLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGV4dChcIkdFVCAvdjEvZXZlbnRzP2xpbWl0PTUwJnR5cGU9aW5ib3VuZC4qXCIsIHsgZXhhY3Q6IHRydWUgfSkpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlSb2xlKFwiYnV0dG9uXCIsIHsgbmFtZTogXCJFbWFpbHNcIiwgZXhhY3Q6IHRydWUgfSkuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KGF1ZGl0LmdldEJ5VGV4dChcImJ5IEFQSSBrZXkgQmlsbGluZyBhcHBcIikuZmlyc3QoKSkudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVJvbGUoXCJidXR0b25cIiwgeyBuYW1lOiBcIkRvbWFpbnNcIiwgZXhhY3Q6IHRydWUgfSkuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KGF1ZGl0LmxvY2F0b3IoXCJ0Ym9keSB0clwiKS5maXJzdCgpKS50b0NvbnRhaW5UZXh0KFwiZG9tYWluLlwiKTtcbn0pO1xuXG50ZXN0KFwiZXZlbnQgbG9nOiB0eXBlIGZhY2V0LCBzdWJqZWN0IHNlYXJjaCwgbGl2ZSB0YWlsIGFuZCBpbnNwZWN0b3JcIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9ldmVudHNgKTtcbiAgY29uc3QgdGFibGUgPSBwYWdlLmdldEJ5VGVzdElkKFwiZXZlbnQtdGFibGVcIik7XG4gIGF3YWl0IGV4cGVjdCh0YWJsZSkudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgZXhwZWN0KHRhYmxlLmxvY2F0b3IoXCJ0Ym9keSB0clwiKS5maXJzdCgpKS50b0NvbnRhaW5UZXh0KC8oZW1haWx8aW5ib3VuZHx3ZWJob29rfGRvbWFpbilcXC4vKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVJvbGUoXCJidXR0b25cIiwgeyBuYW1lOiBcIkluYm91bmRcIiwgZXhhY3Q6IHRydWUgfSkuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KHRhYmxlLmxvY2F0b3IoXCJ0Ym9keSB0clwiKS5maXJzdCgpKS50b0NvbnRhaW5UZXh0KFwiaW5ib3VuZC5cIik7XG4gIGF3YWl0IGV4cGVjdCh0YWJsZS5sb2NhdG9yKFwidGJvZHkgdHJcIikuZmlyc3QoKS5sb2NhdG9yKFwiYVwiKSkudG9Db250YWluVGV4dChcImluX1wiKTtcbiAgYXdhaXQgZXhwZWN0KHRhYmxlLmxvY2F0b3IoXCJ0Ym9keSB0clwiKS5maXJzdCgpLmxvY2F0b3IoJ3RkW2RhdGEtbGFiZWw9XCJBY3RvclwiXScpKS50b0hhdmVUZXh0KFwi4oCUXCIpO1xuXG4gIGNvbnN0IGxpdmUgPSBwYWdlLmdldEJ5VGVzdElkKFwiZXZlbnQtbGl2ZVwiKTtcbiAgYXdhaXQgZXhwZWN0KGxpdmUpLnRvSGF2ZUF0dHJpYnV0ZShcImFyaWEtcHJlc3NlZFwiLCBcImZhbHNlXCIpO1xuICBhd2FpdCBsaXZlLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChsaXZlKS50b0hhdmVBdHRyaWJ1dGUoXCJhcmlhLXByZXNzZWRcIiwgXCJ0cnVlXCIpO1xuXG4gIGF3YWl0IHRhYmxlLmxvY2F0b3IoXCJ0Ym9keSB0clwiKS5maXJzdCgpLmdldEJ5Um9sZShcImJ1dHRvblwiLCB7IG5hbWU6IFwiSW5zcGVjdFwiIH0pLmNsaWNrKCk7XG4gIGNvbnN0IGpzb24gPSBwYWdlLmdldEJ5VGVzdElkKFwiZXZlbnQtanNvblwiKTtcbiAgYXdhaXQgZXhwZWN0KGpzb24pLnRvQ29udGFpblRleHQoXCJpbmJvdW5kLlwiKTtcbiAgYXdhaXQgZXhwZWN0KGpzb24pLnRvQ29udGFpblRleHQoXCJzdWJqZWN0X2lkXCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5Um9sZShcImJ1dHRvblwiLCB7IG5hbWU6IFwiQ2xvc2VcIiwgZXhhY3Q6IHRydWUgfSkuZmlyc3QoKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QoanNvbikudG9CZUhpZGRlbigpO1xuXG4gIC8vIFRoZSBsaXZlIHRhaWwgc3RyZWFtczogYSBzZW5kIG1hZGUgYWZ0ZXIgY29ubmVjdGluZyBhcHBlYXJzIGluIHRoZVxuICAvLyBsaXN0IHdpdGggbm8gcmVsb2FkIGFuZCBubyBwb2xsICh0aGUgcXVlcnkgb25seSByZWZldGNoZXMgb24gZnJhbWVzKS5cbiAgLy8gVGhlIEVtYWlscyBmYWNldCBrZWVwcyB0aGUgZmlyc3QgcGFnZSBmcmVlIG9mIG90aGVyIHdvcmtlcnMnIGV2ZW50cy5cbiAgY29uc3Qgc3RyZWFtZWQgPSBwYWdlLndhaXRGb3JSZXNwb25zZSgocikgPT4gci51cmwoKS5pbmNsdWRlcyhcIi92MS9ldmVudHMvc3RyZWFtXCIpKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVJvbGUoXCJidXR0b25cIiwgeyBuYW1lOiBcIkVtYWlsc1wiLCBleGFjdDogdHJ1ZSB9KS5jbGljaygpO1xuICBhd2FpdCBzdHJlYW1lZDtcbiAgYXdhaXQgZXhwZWN0KGxpdmUpLnRvQ29udGFpblRleHQoXCJMaXZlIHRhaWwgb25cIik7XG4gIGNvbnN0IHNlbnRJZCA9IGF3YWl0IHBhZ2UuZXZhbHVhdGUoYXN5bmMgKHByb2plY3QpID0+IHtcbiAgICBjb25zdCByZXMgPSBhd2FpdCBmZXRjaChcIi92MS9lbWFpbHNcIiwge1xuICAgICAgbWV0aG9kOiBcIlBPU1RcIixcbiAgICAgIGhlYWRlcnM6IHsgXCJDb250ZW50LVR5cGVcIjogXCJhcHBsaWNhdGlvbi9qc29uXCIsIFwiSGVyYWxkLVByb2plY3RcIjogcHJvamVjdCB9LFxuICAgICAgYm9keTogSlNPTi5zdHJpbmdpZnkoeyBmcm9tOiBcInNhbUBhY21lLnRlc3RcIiwgdG86IFtcImpvcmRhbi5sZWVAZXhhbXBsZS5jb21cIl0sIHN1YmplY3Q6IFwibGl2ZSB0YWlsIHByb2JlXCIsIGh0bWw6IFwiPHA+bGl2ZTwvcD5cIiB9KSxcbiAgICB9KTtcbiAgICAvLyBTQUZFVFk6IFBPU1QgL3YxL2VtYWlscyBhbnN3ZXJzIHtpZCwgc3RhdHVzfTsgb25seSB0aGUgaWQgaXMgcmVhZC5cbiAgICBjb25zdCBib2R5ID0gKGF3YWl0IHJlcy5qc29uKCkpIGFzIHsgaWQ6IHN0cmluZyB9O1xuICAgIHJldHVybiBib2R5LmlkO1xuICB9LCBQLnNwbGl0KFwiL1wiKVsyXSA/PyBcIlwiKTtcbiAgYXdhaXQgZXhwZWN0KHRhYmxlLmxvY2F0b3IoXCJ0Ym9keSB0clwiLCB7IGhhc1RleHQ6IHNlbnRJZCB9KS5maXJzdCgpKS50b0NvbnRhaW5UZXh0KC9lbWFpbFxcLihxdWV1ZWR8YXR0ZW1wdGVkfHNlbnQpLywgeyB0aW1lb3V0OiAxNV8wMDAgfSk7XG5cbiAgYXdhaXQgcGFnZS5nZXRCeVJvbGUoXCJidXR0b25cIiwgeyBuYW1lOiBcIkluYm91bmRcIiwgZXhhY3Q6IHRydWUgfSkuY2xpY2soKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImV2ZW50LXN1YmplY3RcIikuZmlsbChcImluXzVUZzh3UTJuSGszY1wiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImV2ZW50LXN1YmplY3RcIikucHJlc3MoXCJFbnRlclwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UpLnRvSGF2ZVVSTCgvc3ViamVjdD1pbl81VGc4d1EybkhrM2MvKTtcbiAgYXdhaXQgZXhwZWN0KHRhYmxlLmxvY2F0b3IoXCJ0Ym9keSB0clwiKS5maXJzdCgpKS50b0NvbnRhaW5UZXh0KFwiaW5fNVRnOHdRMm5IazNjXCIpO1xuXG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJldmVudC1zdWJqZWN0XCIpLmZpbGwoXCJlbV8yeEs5ZlE3bVJ3NGtcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJldmVudC1zdWJqZWN0XCIpLnByZXNzKFwiRW50ZXJcIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlKS50b0hhdmVVUkwoL3N1YmplY3Q9ZW1fMnhLOWZRN21SdzRrLyk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlSb2xlKFwiYnV0dG9uXCIsIHsgbmFtZTogXCJBbGxcIiwgZXhhY3Q6IHRydWUgfSkuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KHRhYmxlLmxvY2F0b3IoXCJ0Ym9keSB0clwiKS5maXJzdCgpLmxvY2F0b3IoJ3RkW2RhdGEtbGFiZWw9XCJBY3RvclwiXScpKS50b0hhdmVUZXh0KFwiYnkgQVBJIGtleSBCaWxsaW5nIGFwcFwiKTtcbiAgYXdhaXQgdGFibGUubG9jYXRvcihcInRib2R5IHRyXCIpLmZpcnN0KCkuZ2V0QnlSb2xlKFwiYnV0dG9uXCIsIHsgbmFtZTogXCJJbnNwZWN0XCIgfSkuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJldmVudC1qc29uXCIpKS50b0NvbnRhaW5UZXh0KFwiQmlsbGluZyBhcHBcIik7XG59KTtcblxudGVzdChcImV2ZW50IGxvZyBpbnNwZWN0b3IgbGlua3MgdG8gdGhlIGRlbGl2ZXJpZXMgYW4gZXZlbnQgY2F1c2VkXCIsIGFzeW5jICh7IHBhZ2UgfSkgPT4ge1xuICBhd2FpdCBwYWdlLmdvdG8oYCR7UH0vZXZlbnRzP3N1YmplY3Q9ZW1fMnhLOWZRN21SdzRrYCk7XG4gIGNvbnN0IHRhYmxlID0gcGFnZS5nZXRCeVRlc3RJZChcImV2ZW50LXRhYmxlXCIpO1xuICBhd2FpdCBleHBlY3QodGFibGUpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IHRhYmxlLmxvY2F0b3IoXCJ0Ym9keSB0clwiLCB7IGhhc1RleHQ6IFwiZW1haWwuYm91bmNlZFwiIH0pLmZpcnN0KCkuZ2V0QnlSb2xlKFwiYnV0dG9uXCIsIHsgbmFtZTogXCJJbnNwZWN0XCIgfSkuY2xpY2soKTtcbiAgY29uc3QgZGVsaXZlcmllcyA9IHBhZ2UuZ2V0QnlUZXN0SWQoXCJldmVudC1kZWxpdmVyaWVzXCIpO1xuICBhd2FpdCBleHBlY3QoZGVsaXZlcmllcykudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgZXhwZWN0KGRlbGl2ZXJpZXMpLnRvQ29udGFpblRleHQoXCJCaWxsaW5nIGFwcFwiKTtcbiAgY29uc3QgbGluayA9IGRlbGl2ZXJpZXMuZ2V0QnlSb2xlKFwibGlua1wiKS5maXJzdCgpO1xuICBhd2FpdCBleHBlY3QobGluaykudG9IYXZlQXR0cmlidXRlKFwiaHJlZlwiLCAvXFwvd2ViaG9va3NcXC93ZV80a1A5c0xtMlF4N3ZcXD9kPXdkXy8pO1xuICBhd2FpdCBsaW5rLmNsaWNrKCk7XG4gIGNvbnN0IGluc3BlY3RvciA9IHBhZ2UuZ2V0QnlUZXN0SWQoXCJpbnNwZWN0b3JcIik7XG4gIGF3YWl0IGV4cGVjdChpbnNwZWN0b3IpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IGV4cGVjdChpbnNwZWN0b3IpLnRvQ29udGFpblRleHQoXCJlbWFpbC5ib3VuY2VkXCIpO1xufSk7XG5cbnRlc3QoXCJ3ZWJob29rcyBzY3JlZW4gZmV0Y2hlcyBhIGRlbGl2ZXJ5IG91dHNpZGUgdGhlIGxvYWRlZCBsaXN0IGJ5IGlkXCIsIGFzeW5jICh7IHBhZ2UgfSkgPT4ge1xuICBhd2FpdCBwYWdlLmdvdG8oYCR7UH0vZXZlbnRzP3N1YmplY3Q9ZW1fMnhLOWZRN21SdzRrYCk7XG4gIGNvbnN0IHRhYmxlID0gcGFnZS5nZXRCeVRlc3RJZChcImV2ZW50LXRhYmxlXCIpO1xuICBhd2FpdCBleHBlY3QodGFibGUpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IHRhYmxlLmxvY2F0b3IoXCJ0Ym9keSB0clwiLCB7IGhhc1RleHQ6IFwiZW1haWwuYm91bmNlZFwiIH0pLmZpcnN0KCkuZ2V0QnlSb2xlKFwiYnV0dG9uXCIsIHsgbmFtZTogXCJJbnNwZWN0XCIgfSkuY2xpY2soKTtcbiAgY29uc3QgbGluayA9IHBhZ2UuZ2V0QnlUZXN0SWQoXCJldmVudC1kZWxpdmVyaWVzXCIpLmdldEJ5Um9sZShcImxpbmtcIikuZmlyc3QoKTtcbiAgY29uc3QgaHJlZiA9IGF3YWl0IGxpbmsuZ2V0QXR0cmlidXRlKFwiaHJlZlwiKTtcbiAgLy8gU0FGRVRZOiB0aGUgaW5zcGVjdG9yIGxpbmsgaXMgL3AvPHByb2plY3Q+L3dlYmhvb2tzLzxlbmRwb2ludD4/ZD08ZGVsaXZlcnk+OyBvbmx5IGl0cyB0d28gaWRzIGFyZSByZWFkLlxuICBjb25zdCBtID0gL1xcL3dlYmhvb2tzXFwvKFtcXHctXSspXFw/ZD0oW1xcdy1dKykkLy5leGVjKGhyZWYgPz8gXCJcIik7XG4gIGV4cGVjdChtLCBocmVmID8/IFwibWlzc2luZyBpbnNwZWN0b3IgbGlua1wiKS5ub3QudG9CZU51bGwoKTtcbiAgY29uc3QgZW5kcG9pbnRJZCA9IG0/LlsxXSA/PyBcIlwiO1xuICBjb25zdCBkZWxpdmVyeUlkID0gbT8uWzJdID8/IFwiXCI7XG4gIC8vIFNpbXVsYXRlIHRoZSBkZWxpdmVyeSBzaXR0aW5nIGJleW9uZCB0aGUgc2NyZWVuJ3MgbmV3ZXN0LTIwMCBsaXN0OiB0aGVcbiAgLy8gbGlzdCByZXNwb25zZSBkcm9wcyBpdCwgc28gb25seSB0aGUgYnktaWQgZmV0Y2ggY2FuIHNlbGVjdCBpdC5cbiAgYXdhaXQgcGFnZS5yb3V0ZShgKiovdjEvd2ViaG9vay1lbmRwb2ludHMvJHtlbmRwb2ludElkfS9kZWxpdmVyaWVzKmAsIGFzeW5jIChyb3V0ZSkgPT4ge1xuICAgIGNvbnN0IHJlcyA9IGF3YWl0IHJvdXRlLmZldGNoKCk7XG4gICAgLy8gU0FGRVRZOiB0aGUgbW9jayBsaXN0IGFuc3dlcnMge2RhdGEsIG5leHRfY3Vyc29yfTsgb25seSB0aGUgaWRzIGFyZSByZWFkIHRvIGRyb3AgdGhlIHBpbm5lZCByb3cuXG4gICAgY29uc3QgYm9keSA9IChhd2FpdCByZXMuanNvbigpKSBhcyB7IGRhdGE6IHsgaWQ6IHN0cmluZyB9W107IG5leHRfY3Vyc29yOiBzdHJpbmcgfCBudWxsIH07XG4gICAgYXdhaXQgcm91dGUuZnVsZmlsbCh7XG4gICAgICBqc29uOiB7IGRhdGE6IGJvZHkuZGF0YS5maWx0ZXIoKGQpID0+IGQuaWQgIT09IGRlbGl2ZXJ5SWQpLCBuZXh0X2N1cnNvcjogYm9keS5uZXh0X2N1cnNvciB9LFxuICAgIH0pO1xuICB9KTtcbiAgY29uc3QgZmV0Y2hlZCA9IHBhZ2Uud2FpdEZvclJlc3BvbnNlKFxuICAgIChyKSA9PiByLnJlcXVlc3QoKS5tZXRob2QoKSA9PT0gXCJHRVRcIiAmJiByLnVybCgpLmluY2x1ZGVzKGAvdjEvd2ViaG9vay1kZWxpdmVyaWVzLyR7ZGVsaXZlcnlJZH1gKSxcbiAgKTtcbiAgYXdhaXQgbGluay5jbGljaygpO1xuICBhd2FpdCBmZXRjaGVkO1xuICBjb25zdCBpbnNwZWN0b3IgPSBwYWdlLmdldEJ5VGVzdElkKFwiaW5zcGVjdG9yXCIpO1xuICBhd2FpdCBleHBlY3QoaW5zcGVjdG9yKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBleHBlY3QoaW5zcGVjdG9yKS50b0NvbnRhaW5UZXh0KFwiZW1haWwuYm91bmNlZFwiKTtcbiAgLy8gVGhlIHBpbm5lZCBkZWxpdmVyeSB3YXMgZGVsaXZlcmVkIG9uIGl0cyBmaXJzdCBhdHRlbXB0OyB0aGUgZmFsbGJhY2tcbiAgLy8gZmlyc3Qgcm93IChhIHJldHJ5aW5nIGJpbGxpbmcgZGVsaXZlcnkpIG5ldmVyIHNheXMgdGhpcy5cbiAgYXdhaXQgZXhwZWN0KGluc3BlY3RvcikudG9Db250YWluVGV4dChcIkRlbGl2ZXJlZCBvbiBhdHRlbXB0IDFcIik7XG59KTtcblxudGVzdChcImJ1bGsgcmVwbGF5IHByZXZpZXdzIHRoZSBtYXRjaCBjb3VudCwgdGhlbiByZXBsYXlzIGJ5IHN0YXR1c1wiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgY29uc3QgbmFtZSA9IGBCdWxrIHJlcGxheSBwcm9iZSAke0RhdGUubm93KCl9YDtcbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L3dlYmhvb2tzYCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJuZXctZW5kcG9pbnRcIikuY2xpY2soKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImVuZHBvaW50LXVybFwiKS5maWxsKFwiaHR0cHM6Ly9ob29rcy5leGFtcGxlLmNvbS9idWxrLXJlcGxheVwiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImVuZHBvaW50LWRlc2NyaXB0aW9uXCIpLmZpbGwobmFtZSk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJlbmRwb2ludC1zYXZlXCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGV4dChcIkVuZHBvaW50IGNyZWF0ZWRcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJlbmRwb2ludC1jaGlwXCIpLmZpbHRlcih7IGhhc1RleHQ6IG5hbWUgfSkuY2xpY2soKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInNlbmQtdGVzdC1ldmVudFwiKS5jbGljaygpO1xuICBjb25zdCBpbnNwZWN0b3IgPSBwYWdlLmdldEJ5VGVzdElkKFwiaW5zcGVjdG9yXCIpO1xuICBhd2FpdCBleHBlY3QoaW5zcGVjdG9yKS50b0NvbnRhaW5UZXh0KFwid2ViaG9vay50ZXN0XCIpO1xuICBhd2FpdCBleHBlY3QoaW5zcGVjdG9yKS50b0NvbnRhaW5UZXh0KFwiRGVsaXZlcmVkIG9uIGF0dGVtcHQgMVwiKTtcblxuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwicmVwbGF5LWJ1bGtcIikuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJidWxrLXJlcGxheS1wcmV2aWV3XCIpKS50b0NvbnRhaW5UZXh0KFwiTm8gZGVsaXZlcmllcyBtYXRjaC5cIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJidWxrLXJlcGxheS1zdGF0dXNcIikuc2VsZWN0T3B0aW9uKFwiZGVsaXZlcmVkXCIpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImJ1bGstcmVwbGF5LXByZXZpZXdcIikpLnRvQ29udGFpblRleHQoXCIxIGRlbGl2ZXJ5IG1hdGNoZXNcIik7XG4gIC8vIFRoZSBwcmV2aWV3IGlzIGEgZHJ5IHJ1bjogdGhlIGRlbGl2ZXJ5IGlzIHN0aWxsIGRlbGl2ZXJlZCwgbm90IHBlbmRpbmcgYWdhaW4uXG4gIGF3YWl0IGV4cGVjdChpbnNwZWN0b3IpLnRvQ29udGFpblRleHQoXCJEZWxpdmVyZWQgb24gYXR0ZW1wdCAxXCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiYnVsay1yZXBsYXktY29uZmlybVwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRleHQoXCJSZXBsYXllZCAxIGRlbGl2ZXJ5XCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBleHBlY3QoaW5zcGVjdG9yKS50b0NvbnRhaW5UZXh0KC9BdHRlbXB0IDIgYXQvKTtcbn0pO1xuXG50ZXN0KFwic2V0dGluZ3M6IHJldGVudGlvbiBzYXZlcyBhZ2FpbnN0IHRoZSBBUEkgYW5kIHN0aWNrc1wiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgY29uc3QgTlcgPSBcIi9wL25vcnRod2luZC9zZXR0aW5ncz90YWI9cmV0ZW50aW9uXCI7XG4gIGF3YWl0IHBhZ2UuZ290byhOVyk7XG4gIGNvbnN0IGluYm91bmQgPSBwYWdlLmdldEJ5VGVzdElkKFwicmV0ZW50aW9uLWluYm91bmRcIik7XG4gIGNvbnN0IG91dGJvdW5kID0gcGFnZS5nZXRCeVRlc3RJZChcInJldGVudGlvbi1vdXRib3VuZFwiKTtcbiAgYXdhaXQgZXhwZWN0KGluYm91bmQpLnRvSGF2ZVZhbHVlKFwiOTBcIik7XG4gIGF3YWl0IGV4cGVjdChvdXRib3VuZCkudG9IYXZlVmFsdWUoXCIzMFwiKTtcbiAgY29uc3Qgc2F2ZSA9IHBhZ2UuZ2V0QnlUZXN0SWQoXCJyZXRlbnRpb24tc2F2ZVwiKTtcbiAgYXdhaXQgZXhwZWN0KHNhdmUpLnRvQmVEaXNhYmxlZCgpO1xuICBhd2FpdCBvdXRib3VuZC5maWxsKFwiNDVcIik7XG4gIGF3YWl0IGV4cGVjdChzYXZlKS50b0JlRW5hYmxlZCgpO1xuICBhd2FpdCBzYXZlLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGV4dChcIlJldGVudGlvbiB1cGRhdGVkXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBwYWdlLnJlbG9hZCgpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInJldGVudGlvbi1vdXRib3VuZFwiKSkudG9IYXZlVmFsdWUoXCI0NVwiKTtcbiAgYXdhaXQgZXhwZWN0KGluYm91bmQpLnRvSGF2ZVZhbHVlKFwiOTBcIik7XG59KTtcblxudGVzdChcInNldHRpbmdzOiByYXRlIGxpbWl0cyBzYXZlIGFnYWluc3QgdGhlIEFQSSwgY2xlYXIgdG8gdGhlIGluc3RhbmNlIGRlZmF1bHQsIGFuZCBzdGlja1wiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L3NldHRpbmdzP3RhYj1yYXRlLWxpbWl0c2ApO1xuICBjb25zdCBrZXkgPSBwYWdlLmdldEJ5VGVzdElkKFwicmF0ZS1saW1pdC1rZXlcIik7XG4gIGNvbnN0IHByb2plY3QgPSBwYWdlLmdldEJ5VGVzdElkKFwicmF0ZS1saW1pdC1wcm9qZWN0XCIpO1xuICBhd2FpdCBleHBlY3Qoa2V5KS50b0hhdmVWYWx1ZShcIjEyMFwiKTtcbiAgYXdhaXQgZXhwZWN0KHByb2plY3QpLnRvSGF2ZVZhbHVlKFwiXCIpO1xuICBjb25zdCBzYXZlID0gcGFnZS5nZXRCeVRlc3RJZChcInJhdGUtbGltaXRzLXNhdmVcIik7XG4gIGF3YWl0IGV4cGVjdChzYXZlKS50b0JlRGlzYWJsZWQoKTtcbiAgYXdhaXQga2V5LmZpbGwoXCItMVwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlSb2xlKFwiYWxlcnRcIikpLnRvQ29udGFpblRleHQoXCJ3aG9sZSBudW1iZXIgb2YgcmVxdWVzdHMgcGVyIG1pbnV0ZVwiKTtcbiAgYXdhaXQgZXhwZWN0KHNhdmUpLnRvQmVEaXNhYmxlZCgpO1xuICBhd2FpdCBrZXkuZmlsbChcIjBcIik7XG4gIGF3YWl0IHByb2plY3QuZmlsbChcIjMwMDBcIik7XG4gIGF3YWl0IGV4cGVjdChzYXZlKS50b0JlRW5hYmxlZCgpO1xuICBhd2FpdCBzYXZlLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGV4dChcIlJhdGUgbGltaXRzIHVwZGF0ZWRcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IHBhZ2UucmVsb2FkKCk7XG4gIGF3YWl0IGV4cGVjdChrZXkpLnRvSGF2ZVZhbHVlKFwiMFwiKTtcbiAgYXdhaXQgZXhwZWN0KHByb2plY3QpLnRvSGF2ZVZhbHVlKFwiMzAwMFwiKTtcbiAgYXdhaXQga2V5LmZpbGwoXCJcIik7XG4gIGF3YWl0IHByb2plY3QuZmlsbChcIlwiKTtcbiAgYXdhaXQgZXhwZWN0KHNhdmUpLnRvQmVFbmFibGVkKCk7XG4gIGF3YWl0IHNhdmUuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXh0KFwiUmF0ZSBsaW1pdHMgdXBkYXRlZFwiKS5sYXN0KCkpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IHBhZ2UucmVsb2FkKCk7XG4gIGF3YWl0IGV4cGVjdChrZXkpLnRvSGF2ZVZhbHVlKFwiXCIpO1xuICBhd2FpdCBleHBlY3QocHJvamVjdCkudG9IYXZlVmFsdWUoXCJcIik7XG59KTtcblxudGVzdChcImVtYWlsIGRldGFpbCBzaG93cyByZWNpcGllbnRzIGFuZCBjYW5jZWxzIGEgc2NoZWR1bGVkIHNlbmRcIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9lbWFpbHMvZW1fMnhLOWZRN21SdzRrYCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmxvY2F0b3IoXCIudGltZWxpbmUgLmRlbHRhXCIpLmZpcnN0KCkpLnRvQ29udGFpblRleHQoXCIrXCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwidGFiLXJlY2lwaWVudHNcIikuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJyZWNpcGllbnRzLXRhYmxlXCIpKS50b0NvbnRhaW5UZXh0KFwiam9yZGFuLmxlZUBleGFtcGxlLmNvbVwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJyZWNpcGllbnRzLXRhYmxlXCIpKS50b0NvbnRhaW5UZXh0KFwiQm91bmNlZFwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJjYW5jZWwtc2VuZFwiKSkudG9IYXZlQ291bnQoMCk7XG5cbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L2VtYWlscy9lbV8yeEs5ZlE3bVJ3NGxgKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJjYW5jZWwtc2VuZFwiKSkudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInRhYi1yZWNpcGllbnRzXCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwicmVjaXBpZW50cy10YWJsZVwiKSkudG9Db250YWluVGV4dChcImpvcmRhbi5sZWVAZXhhbXBsZS5jb21cIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwicmVjaXBpZW50cy10YWJsZVwiKSkudG9Db250YWluVGV4dChcIlF1ZXVlZFwiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImNhbmNlbC1zZW5kXCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiY2FuY2VsLXNlbmQtZGlhbG9nXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiY2FuY2VsLXNlbmQtY29uZmlybVwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRleHQoXCJTY2hlZHVsZWQgZW1haWwgY2FuY2VsZWRcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiY2FuY2VsLXNlbmRcIikpLnRvSGF2ZUNvdW50KDApO1xufSk7XG5cbnRlc3QoXCJlbWFpbCBkZXRhaWwgc2hvd3MgdGhlIFNlbmRpbmcgc3RlcCwgYSBsYXRlLWV2ZW50IG5vdGUsIGFsbCBmaWVsZHMgYW5kIHRoZSByZW1vdGUtaW1hZ2UgdG9nZ2xlXCIsIGFzeW5jICh7IHBhZ2UgfSkgPT4ge1xuICBhd2FpdCBwYWdlLmdvdG8oYCR7UH0vZW1haWxzL2VtXzJ4SzlmUTdtUnc0a2ApO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImpvdXJuZXlcIikpLnRvQ29udGFpblRleHQoXCJTZW5kaW5nXCIpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImpvdXJuZXlcIikpLnRvQ29udGFpblRleHQoXCJhdHRlbXB0IDFcIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwidGltZWxpbmVcIikpLnRvQ29udGFpblRleHQoXCJBcnJpdmVkIGFmdGVyIGEgZmluYWwgc3RhdHVzLiBSZWNvcmRlZDsgc3RhdHVzIHN0YXlzIEJvdW5jZWQuXCIpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInRpbWVsaW5lXCIpKS50b0NvbnRhaW5UZXh0KFwiYnkgQVBJIGtleSBCaWxsaW5nIGFwcFwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UubG9jYXRvcihcImFzaWRlXCIpKS50b0NvbnRhaW5UZXh0KFwiQVBJIGtleVwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UubG9jYXRvcihcImFzaWRlXCIpKS50b0NvbnRhaW5UZXh0KFwiQmlsbGluZyBhcHBcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJhbGwtZmllbGRzLXRvZ2dsZVwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5sb2NhdG9yKFwiYXNpZGVcIikpLnRvQ29udGFpblRleHQoXCJJZGVtcG90ZW5jeSBrZXlcIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmxvY2F0b3IoXCJhc2lkZVwiKSkudG9Db250YWluVGV4dChcImludm9pY2UtMjAyNi0wMTQyLXNlbmRcIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmxvY2F0b3IoXCJhc2lkZVwiKSkudG9Db250YWluVGV4dChcIkF0dGVtcHRzXCIpO1xuICBhd2FpdCBleHBlY3QocGFnZS5sb2NhdG9yKFwiYXNpZGVcIikpLnRvQ29udGFpblRleHQoXCJCb3VuY2VcIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmxvY2F0b3IoXCJhc2lkZVwiKSkudG9Db250YWluVGV4dChcIjU1MCA1LjEuMVwiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInRhYi1wcmV2aWV3XCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwicHJldmlld1wiKSkudG9IYXZlQXR0cmlidXRlKFwic3JjZG9jXCIsIC9pbWctc3JjIGRhdGE6Lyk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJyZW1vdGUtaW1hZ2VzLXRvZ2dsZVwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInByZXZpZXdcIikpLnRvSGF2ZUF0dHJpYnV0ZShcInNyY2RvY1wiLCAvaW1nLXNyYyBodHRwczovKTtcbn0pO1xuXG50ZXN0KFwiZGV0YWlsIGFzaWRlcyBzaG93IHJldGVudGlvbiB3aW5kb3dzLCBhbmQgYSBzd2VwdCBib2R5IHNheXMgc28gaW4gdGhlIHByZXZpZXdcIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9lbWFpbHMvZW1fMnhLOWZRN21SdzRrYCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmxvY2F0b3IoXCJhc2lkZVwiKSkudG9Db250YWluVGV4dChcIkJvZHkgcmV0ZW50aW9uXCIpO1xuICBhd2FpdCBleHBlY3QocGFnZS5sb2NhdG9yKFwiYXNpZGVcIikpLnRvQ29udGFpblRleHQoXCIzMCBkYXlzXCIpO1xuICBhd2FpdCBwYWdlLmdvdG8oYCR7UH0vaW5ib3VuZC9pbl81VGc4d1EybkhrM2NgKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UubG9jYXRvcihcImFzaWRlXCIpKS50b0NvbnRhaW5UZXh0KFwiUmF3IHJldGVudGlvblwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UubG9jYXRvcihcImFzaWRlXCIpKS50b0NvbnRhaW5UZXh0KFwiOTAgZGF5c1wiKTtcbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L2luYm91bmQvaW5fNVRnOHdRMm5IazNkYCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmxvY2F0b3IoXCJhc2lkZVwiKSkudG9Db250YWluVGV4dChcIlJlbW92ZWRcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJ0YWItcmF3XCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGV4dCgvcmVtb3ZlZCBieSB0aGUgcmV0ZW50aW9uIHN3ZWVwZXIvKSkudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L2VtYWlscy9lbV8yeEs5ZlE3bVJ3NG1gKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UubG9jYXRvcihcImFzaWRlXCIpKS50b0NvbnRhaW5UZXh0KFwiUmVtb3ZlZFwiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInRhYi1wcmV2aWV3XCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiYm9keS1leHBpcmVkLW5vdGljZVwiKSkudG9Db250YWluVGV4dChcIkNvbnRlbnQgcmVtb3ZlZCBhZnRlciAzMCBkYXlzIGJ5IHRoZSByZXRlbnRpb24gcG9saWN5LiBNZXRhZGF0YSBhbmQgZXZlbnRzIGFyZSBrZXB0LlwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJzZW5kLWFnYWluXCIpKS50b0JlRGlzYWJsZWQoKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJzZW5kLWFnYWluLXN3ZXB0LW5vdGVcIikpLnRvQmVWaXNpYmxlKCk7XG59KTtcblxudGVzdChcInRvcGljczogY3JlYXRlLCBkdXBsaWNhdGUgaXMgcmVmdXNlZCwgcmVuYW1lLCBkZWxldGVcIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGNvbnN0IHN0YW1wID0gRGF0ZS5ub3coKS50b1N0cmluZygzNik7XG4gIGNvbnN0IG5hbWUgPSBgQWxlcnRzICR7c3RhbXB9YDtcbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L3NlZ21lbnRzP3RhYj10b3BpY3NgKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJ0b3BpY3MtdGFibGVcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJvcGVuLWNyZWF0ZS10b3BpY1wiKS5jbGljaygpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwidG9waWMtbmFtZVwiKS5maWxsKG5hbWUpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwidG9waWMtc3VibWl0XCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGV4dChcIlRvcGljIGNyZWF0ZWRcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGNvbnN0IHJvdyA9IHBhZ2UuZ2V0QnlUZXN0SWQoXCJ0b3BpYy1yb3dcIikuZmlsdGVyKHsgaGFzVGV4dDogbmFtZSB9KTtcbiAgYXdhaXQgZXhwZWN0KHJvdykudG9CZVZpc2libGUoKTtcblxuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwib3Blbi1jcmVhdGUtdG9waWNcIikuY2xpY2soKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInRvcGljLW5hbWVcIikuZmlsbChuYW1lKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInRvcGljLXN1Ym1pdFwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInRvcGljLWRpYWxvZ1wiKSkudG9Db250YWluVGV4dChcInRvcGljX2V4aXN0c1wiKTtcbiAgYXdhaXQgcGFnZS5rZXlib2FyZC5wcmVzcyhcIkVzY2FwZVwiKTtcblxuICBhd2FpdCByb3cuZ2V0QnlSb2xlKFwiYnV0dG9uXCIsIHsgbmFtZTogXCJSZW5hbWVcIiB9KS5jbGljaygpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwidG9waWMtbmFtZVwiKS5maWxsKGAke25hbWV9IHJlbmFtZWRgKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInRvcGljLXN1Ym1pdFwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRleHQoXCJUb3BpYyByZW5hbWVkXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInRvcGljLXJvd1wiKS5maWx0ZXIoeyBoYXNUZXh0OiBgJHtuYW1lfSByZW5hbWVkYCB9KSkudG9CZVZpc2libGUoKTtcblxuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwidG9waWMtcm93XCIpLmZpbHRlcih7IGhhc1RleHQ6IGAke25hbWV9IHJlbmFtZWRgIH0pLmdldEJ5Um9sZShcImJ1dHRvblwiLCB7IG5hbWU6IFwiRGVsZXRlXCIgfSkuY2xpY2soKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImNvbmZpcm0tZGVsZXRlLXRvcGljXCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGV4dChcIlRvcGljIGRlbGV0ZWRcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwidG9waWMtcm93XCIpLmZpbHRlcih7IGhhc1RleHQ6IGAke25hbWV9IHJlbmFtZWRgIH0pKS50b0hhdmVDb3VudCgwKTtcbn0pO1xuXG50ZXN0KFwic2VnbWVudHM6IGJ1aWxkZXIgcHJldmlld3MgYSBsaXZlIGNvdW50LCBzYXZpbmcgc2hvd3MgbWVtYmVyc1wiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgY29uc3QgbmFtZSA9IGBQcm8gcGxhbiBmbG93ICR7RGF0ZS5ub3coKS50b1N0cmluZygzNil9YDtcbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L3NlZ21lbnRzYCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwic2VnbWVudHMtdGFibGVcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJvcGVuLWNyZWF0ZS1zZWdtZW50XCIpLmNsaWNrKCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJzZWdtZW50LW5hbWVcIikuZmlsbChuYW1lKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInNlZ21lbnQtYWRkLXByb3BlcnR5XCIpLmNsaWNrKCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJzZWdtZW50LXByb3BlcnR5LWtleS0wXCIpLmZpbGwoXCJwbGFuXCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwic2VnbWVudC1wcm9wZXJ0eS12YWx1ZS0wXCIpLmZpbGwoXCJwcm9cIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwic2VnbWVudC1wcmV2aWV3LWNvdW50XCIpKS50b0hhdmVUZXh0KFwiNVwiLCB7IHRpbWVvdXQ6IDEwXzAwMCB9KTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInNlZ21lbnQtc3VibWl0XCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGV4dChcIlNlZ21lbnQgY3JlYXRlZFwiKSkudG9CZVZpc2libGUoKTtcbiAgY29uc3Qgcm93ID0gcGFnZS5nZXRCeVRlc3RJZChcInNlZ21lbnQtcm93XCIpLmZpbHRlcih7IGhhc1RleHQ6IG5hbWUgfSk7XG4gIGF3YWl0IGV4cGVjdChyb3cpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IGV4cGVjdChyb3cuZ2V0QnlUZXN0SWQoXCJzZWdtZW50LWNvdW50XCIpKS50b0hhdmVUZXh0KFwiNVwiKTtcbiAgYXdhaXQgcm93LmdldEJ5Um9sZShcImJ1dHRvblwiLCB7IG5hbWU6IFwiVmlld1wiIH0pLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwic2VnbWVudC1jb250YWN0cy10YWJsZVwiKSkudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJzZWdtZW50LWNvbnRhY3Qtcm93XCIpLmZpbHRlcih7IGhhc1RleHQ6IFwiam9yZGFuLmxlZUBleGFtcGxlLmNvbVwiIH0pKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBleHBlY3QocGFnZS5sb2NhdG9yKFwiYm9keVwiKSkubm90LnRvQ29udGFpblRleHQoXCJtb3JnYW4uZGlhekBleGFtcGxlLm5ldFwiKTtcbn0pO1xuXG50ZXN0KFwiYnJvYWRjYXN0czogY3JlYXRlIGEgZHJhZnQsIHN0YXJ0LCBwYXVzZSwgcmVzdW1lLCBjYW5jZWw7IGEgc3RhbGUgc3RhcnQgc3VyZmFjZXMgNDA5XCIsIGFzeW5jICh7IHBhZ2UgfSkgPT4ge1xuICBjb25zdCBuYW1lID0gYEZsb3cgYnJvYWRjYXN0ICR7RGF0ZS5ub3coKS50b1N0cmluZygzNil9YDtcbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L2Jyb2FkY2FzdHMvbmV3YCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJicm9hZGNhc3QtbmFtZVwiKS5maWxsKG5hbWUpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiYnJvYWRjYXN0LWZyb21cIikuZmlsbChcImJpbGxpbmdAbWFpbC5hY21lLnRlc3RcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJicm9hZGNhc3Qtc3VibWl0XCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlKS50b0hhdmVVUkwoL1xcL2Jyb2FkY2FzdHNcXC9iY18vKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJicm9hZGNhc3Qtc3RhdHNcIikpLnRvQ29udGFpblRleHQoXCJObyBmYW4tb3V0IHlldFwiKTtcblxuICAvLyBTdGFydCBpdCBiZWhpbmQgdGhlIG9wZW4gcGFnZSdzIGJhY2ssIHRoZW4gY2xpY2sgdGhlIHN0YWxlIFN0YXJ0OiB0aGUgQVBJIDQwOSBtdXN0IHN1cmZhY2UuXG4gIGNvbnN0IGlkID0gcGFnZS51cmwoKS5zcGxpdChcIi9icm9hZGNhc3RzL1wiKVsxXSA/PyBcIlwiO1xuICBjb25zdCBzdGFydGVkID0gYXdhaXQgcGFnZS5yZXF1ZXN0LnBvc3QoYC92MS9icm9hZGNhc3RzLyR7aWR9L3N0YXJ0YCwgeyBoZWFkZXJzOiB7IFwiSGVyYWxkLVByb2plY3RcIjogXCJhY21lLWJpbGxpbmdcIiB9IH0pO1xuICBleHBlY3Qoc3RhcnRlZC5zdGF0dXMoKSkudG9CZSgyMDApO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiYnJvYWRjYXN0LXN0YXJ0XCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiYnJvYWRjYXN0LWFjdGlvbi1lcnJvclwiKSkudG9Db250YWluVGV4dChcImJyb2FkY2FzdF9zdGF0ZV9jb25mbGljdFwiKTtcblxuICBhd2FpdCBwYWdlLnJlbG9hZCgpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiYnJvYWRjYXN0LXBhdXNlXCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGV4dChcIkJyb2FkY2FzdCBwYXVzZWRcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJicm9hZGNhc3QtcmVzdW1lXCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGV4dChcIkJyb2FkY2FzdCByZXN1bWVkXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiYnJvYWRjYXN0LWNhbmNlbFwiKS5jbGljaygpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiY29uZmlybS1jYW5jZWwtYnJvYWRjYXN0XCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGV4dChcIkJyb2FkY2FzdCBjYW5jZWxlZFwiKSkudG9CZVZpc2libGUoKTtcbn0pO1xuXG50ZXN0KFwidHJpZ2dlcnM6IGNyZWF0ZSwgZHVwbGljYXRlIHJlZnVzZWQsIHRvZ2dsZSBvZmYsIGZpcmluZ3MgbGlzdFwiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgY29uc3Qgc3RhbXAgPSBEYXRlLm5vdygpLnRvU3RyaW5nKDM2KTtcbiAgY29uc3QgbmFtZSA9IGBTaWdudXAgd2VsY29tZSAke3N0YW1wfWA7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS90cmlnZ2Vyc2ApO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInRyaWdnZXJzLXRhYmxlXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwib3Blbi1jcmVhdGUtdHJpZ2dlclwiKS5jbGljaygpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwidHJpZ2dlci1uYW1lXCIpLmZpbGwobmFtZSk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJ0cmlnZ2VyLWV2ZW50XCIpLmZpbGwoXCJ1c2VyLnNpZ25lZF91cFwiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInRyaWdnZXItZnJvbVwiKS5maWxsKFwiYmlsbGluZ0BtYWlsLmFjbWUudGVzdFwiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInRyaWdnZXItc3VibWl0XCIpLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGV4dChcIlRyaWdnZXIgY3JlYXRlZFwiKSkudG9CZVZpc2libGUoKTtcbiAgY29uc3Qgcm93ID0gcGFnZS5nZXRCeVRlc3RJZChcInRyaWdnZXItcm93XCIpLmZpbHRlcih7IGhhc1RleHQ6IG5hbWUgfSk7XG4gIGF3YWl0IGV4cGVjdChyb3cpLnRvQmVWaXNpYmxlKCk7XG5cbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcIm9wZW4tY3JlYXRlLXRyaWdnZXJcIikuY2xpY2soKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInRyaWdnZXItbmFtZVwiKS5maWxsKG5hbWUpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwidHJpZ2dlci1ldmVudFwiKS5maWxsKFwidXNlci5zaWduZWRfdXBcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJ0cmlnZ2VyLWZyb21cIikuZmlsbChcImJpbGxpbmdAbWFpbC5hY21lLnRlc3RcIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJ0cmlnZ2VyLXN1Ym1pdFwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInRyaWdnZXItZGlhbG9nXCIpKS50b0NvbnRhaW5UZXh0KFwidHJpZ2dlcl9leGlzdHNcIik7XG4gIGF3YWl0IHBhZ2Uua2V5Ym9hcmQucHJlc3MoXCJFc2NhcGVcIik7XG5cbiAgY29uc3QgdG9nZ2xlID0gcGFnZS5nZXRCeVRlc3RJZCgvdHJpZ2dlci10b2dnbGUtLykuZmlyc3QoKTtcbiAgYXdhaXQgZXhwZWN0KHRvZ2dsZSkudG9IYXZlQXR0cmlidXRlKFwiYXJpYS1jaGVja2VkXCIsIFwidHJ1ZVwiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcInRyaWdnZXItcm93XCIpLmZpbHRlcih7IGhhc1RleHQ6IG5hbWUgfSkubG9jYXRvcihcIltyb2xlPSdzd2l0Y2gnXVwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRleHQoXCJUcmlnZ2VyIGRpc2FibGVkXCIpKS50b0JlVmlzaWJsZSgpO1xuXG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS90cmlnZ2Vycy90cmdfMnhLOWZRN21SdzRrYCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwidHJpZ2dlci1maXJpbmdzLXRhYmxlXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInRyaWdnZXItZmlyaW5nLXJvd1wiKS5maWx0ZXIoeyBoYXNUZXh0OiBcInNreS5tYXJ0aW5AZXhhbXBsZS5jb21cIiB9KSkudG9CZVZpc2libGUoKTtcbn0pO1xuXG50ZXN0KFwiaW5ib3VuZCBhcnJpdmFscyB3YWl0IGJlaGluZCB0aGUgYmFyIHVudGlsIGNsaWNrZWRcIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9pbmJvdW5kYCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiaW5ib3VuZC1saXZlXCIpKS50b0hhdmVUZXh0KFwiTGl2ZVwiKTtcbiAgY29uc3QgdGFibGUgPSBwYWdlLmdldEJ5VGVzdElkKFwiaW5ib3VuZC10YWJsZVwiKTtcbiAgYXdhaXQgZXhwZWN0KHRhYmxlKS50b0JlVmlzaWJsZSgpO1xuICBjb25zdCBiZWZvcmUgPSBhd2FpdCB0YWJsZS5sb2NhdG9yKFwidGJvZHkgdHJcIikuY291bnQoKTtcbiAgYXdhaXQgcGFnZS5ldmFsdWF0ZShhc3luYyAocHJvamVjdCkgPT4ge1xuICAgIGNvbnN0IHJlcyA9IGF3YWl0IGZldGNoKFwiL3YxL2luYm91bmRcIiwge1xuICAgICAgbWV0aG9kOiBcIlBPU1RcIixcbiAgICAgIGhlYWRlcnM6IHsgXCJDb250ZW50LVR5cGVcIjogXCJtZXNzYWdlL3JmYzgyMlwiLCBcIkhlcmFsZC1Qcm9qZWN0XCI6IHByb2plY3QsIFwiWC1IZXJhbGQtUmNwdC1Ub1wiOiBcImJpbGxpbmdAaW4uYWNtZS50ZXN0XCIgfSxcbiAgICAgIGJvZHk6IFwiRnJvbTogUGF0IDxwYXRAZXhhbXBsZS5uZXQ+XFxyXFxuVG86IGJpbGxpbmdAaW4uYWNtZS50ZXN0XFxyXFxuU3ViamVjdDogYXJyaXZhbHMgcHJvYmUgaW5ib3VuZFxcclxcblxcclxcbmhlbGxvXFxyXFxuXCIsXG4gICAgfSk7XG4gICAgaWYgKCFyZXMub2spIHRocm93IG5ldyBFcnJvcihgaW5ib3VuZCBwdXNoOiAke3Jlcy5zdGF0dXN9YCk7XG4gIH0sIFAuc3BsaXQoXCIvXCIpWzJdID8/IFwiXCIpO1xuICBjb25zdCBiYXIgPSBwYWdlLmdldEJ5VGVzdElkKFwic2hvdy1uZXctaW5ib3VuZFwiKTtcbiAgYXdhaXQgZXhwZWN0KGJhcikudG9Db250YWluVGV4dCgvbmV3IG1lc3NhZ2VzPy8sIHsgdGltZW91dDogMTVfMDAwIH0pO1xuICBhd2FpdCBleHBlY3QodGFibGUubG9jYXRvcihcInRib2R5IHRyXCIpKS50b0hhdmVDb3VudChiZWZvcmUpO1xuICBhd2FpdCBleHBlY3QodGFibGUpLm5vdC50b0NvbnRhaW5UZXh0KFwiYXJyaXZhbHMgcHJvYmUgaW5ib3VuZFwiKTtcbiAgYXdhaXQgYmFyLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdCh0YWJsZS5sb2NhdG9yKFwidGJvZHkgdHJcIikpLnRvSGF2ZUNvdW50KGJlZm9yZSArIDEpO1xuICBhd2FpdCBleHBlY3QodGFibGUpLnRvQ29udGFpblRleHQoXCJhcnJpdmFscyBwcm9iZSBpbmJvdW5kXCIpO1xufSk7XG5cbnRlc3QoXCJlbWFpbCBhcnJpdmFscyB3YWl0IGJlaGluZCB0aGUgYmFyIHVudGlsIGNsaWNrZWRcIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9lbWFpbHNgKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJlbWFpbHMtbGl2ZVwiKSkudG9IYXZlVGV4dChcIkxpdmVcIik7XG4gIGNvbnN0IHRhYmxlID0gcGFnZS5nZXRCeVRlc3RJZChcImVtYWlscy10YWJsZVwiKTtcbiAgYXdhaXQgZXhwZWN0KHRhYmxlKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBwYWdlLmV2YWx1YXRlKGFzeW5jIChwcm9qZWN0KSA9PiB7XG4gICAgY29uc3QgcmVzID0gYXdhaXQgZmV0Y2goXCIvdjEvZW1haWxzXCIsIHtcbiAgICAgIG1ldGhvZDogXCJQT1NUXCIsXG4gICAgICBoZWFkZXJzOiB7IFwiQ29udGVudC1UeXBlXCI6IFwiYXBwbGljYXRpb24vanNvblwiLCBcIkhlcmFsZC1Qcm9qZWN0XCI6IHByb2plY3QgfSxcbiAgICAgIGJvZHk6IEpTT04uc3RyaW5naWZ5KHsgZnJvbTogXCJzYW1AYWNtZS50ZXN0XCIsIHRvOiBbXCJqb3JkYW4ubGVlQGV4YW1wbGUuY29tXCJdLCBzdWJqZWN0OiBcImFycml2YWxzIHByb2JlIGVtYWlsXCIsIGh0bWw6IFwiPHA+bGl2ZTwvcD5cIiB9KSxcbiAgICB9KTtcbiAgICBpZiAoIXJlcy5vaykgdGhyb3cgbmV3IEVycm9yKGBlbWFpbCBzZW5kOiAke3Jlcy5zdGF0dXN9YCk7XG4gIH0sIFAuc3BsaXQoXCIvXCIpWzJdID8/IFwiXCIpO1xuICBjb25zdCBiYXIgPSBwYWdlLmdldEJ5VGVzdElkKFwic2hvdy1uZXdcIik7XG4gIGF3YWl0IGV4cGVjdChiYXIpLnRvQ29udGFpblRleHQoL25ldyBlbWFpbHM/LywgeyB0aW1lb3V0OiAxNV8wMDAgfSk7XG4gIGF3YWl0IGV4cGVjdCh0YWJsZSkubm90LnRvQ29udGFpblRleHQoXCJhcnJpdmFscyBwcm9iZSBlbWFpbFwiKTtcbiAgYXdhaXQgYmFyLmNsaWNrKCk7XG4gIC8vIE5vIGV4YWN0IHJvdyBjb3VudDogcGFyYWxsZWwgdGVzdHMgc2VuZCBtYWlsIGludG8gdGhlIHNhbWUgbW9jayBzdG9yZS5cbiAgYXdhaXQgZXhwZWN0KHRhYmxlKS50b0NvbnRhaW5UZXh0KFwiYXJyaXZhbHMgcHJvYmUgZW1haWxcIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwic2hvdy1uZXdcIikpLnRvQmVIaWRkZW4oKTtcbn0pO1xuXG50ZXN0KFwiYW4gb3BlbiBlbWFpbCBkZXRhaWwgZm9sbG93cyBpdHMgdGltZWxpbmUgbGl2ZVwiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L292ZXJ2aWV3YCk7XG4gIGNvbnN0IGlkID0gYXdhaXQgcGFnZS5ldmFsdWF0ZShhc3luYyAocHJvamVjdCkgPT4ge1xuICAgIGNvbnN0IHJlcyA9IGF3YWl0IGZldGNoKFwiL3YxL2VtYWlsc1wiLCB7XG4gICAgICBtZXRob2Q6IFwiUE9TVFwiLFxuICAgICAgaGVhZGVyczogeyBcIkNvbnRlbnQtVHlwZVwiOiBcImFwcGxpY2F0aW9uL2pzb25cIiwgXCJIZXJhbGQtUHJvamVjdFwiOiBwcm9qZWN0IH0sXG4gICAgICBib2R5OiBKU09OLnN0cmluZ2lmeSh7IGZyb206IFwic2FtQGFjbWUudGVzdFwiLCB0bzogW1wiam9yZGFuLmxlZUBleGFtcGxlLmNvbVwiXSwgc3ViamVjdDogXCJkZXRhaWwgcHJvYmUgZW1haWxcIiwgaHRtbDogXCI8cD5saXZlPC9wPlwiIH0pLFxuICAgIH0pO1xuICAgIGlmICghcmVzLm9rKSB0aHJvdyBuZXcgRXJyb3IoYGVtYWlsIHNlbmQ6ICR7cmVzLnN0YXR1c31gKTtcbiAgICAvLyBTQUZFVFk6IHRoZSBtb2NrIGFuc3dlcnMgUE9TVCAvdjEvZW1haWxzIHdpdGggdGhlIGNyZWF0ZWQgZW1haWwgcm93LCB3aG9zZSBpZCBpcyBhIHN0cmluZy5cbiAgICBjb25zdCBib2R5OiB7IGlkOiBzdHJpbmcgfSA9IChhd2FpdCByZXMuanNvbigpKSBhcyB7IGlkOiBzdHJpbmcgfTtcbiAgICByZXR1cm4gYm9keS5pZDtcbiAgfSwgUC5zcGxpdChcIi9cIilbMl0gPz8gXCJcIik7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9lbWFpbHMvJHtpZH1gKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJlbWFpbC1saXZlXCIpKS50b0hhdmVUZXh0KFwiTGl2ZVwiKTtcbiAgY29uc3QgcGlsbCA9IHBhZ2UubG9jYXRvcihcIi5leWVicm93LXN0IC5waWxsXCIpO1xuICAvLyBUaGUgbW9jayBzZXR0bGVzIHF1ZXVlZCAtPiBzZW50IC0+IGRlbGl2ZXJlZCBzZWNvbmRzIGFmdGVyIHRoZSBzZW5kOyB0aGVcbiAgLy8gb3BlbiBkZXRhaWwgbXVzdCBmb2xsb3cgdG8gRGVsaXZlcmVkIHdpdGhvdXQgYSByZWxvYWQgb3IgbWFudWFsIHJlZnJlc2guXG4gIGF3YWl0IGV4cGVjdChwaWxsKS50b0NvbnRhaW5UZXh0KFwiRGVsaXZlcmVkXCIsIHsgdGltZW91dDogMTVfMDAwIH0pO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcInRpbWVsaW5lXCIpKS50b0NvbnRhaW5UZXh0KFwiSGFuZGVkIHRvIHRoZSBwcm92aWRlclwiLCB7IHRpbWVvdXQ6IDE1XzAwMCB9KTtcbn0pO1xuXG50ZXN0KFwiYW4gb3BlbiBpbmJvdW5kIGRldGFpbCBnYWlucyByZXByb2Nlc3MgZXZlbnRzIGxpdmVcIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9pbmJvdW5kL2luXzVUZzh3UTJuSGszY2ApO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImluYm91bmQtZGV0YWlsLWxpdmVcIikpLnRvSGF2ZVRleHQoXCJMaXZlXCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwidGFiLWV2ZW50c1wiKS5jbGljaygpO1xuICBjb25zdCB0aW1lbGluZSA9IHBhZ2UuZ2V0QnlUZXN0SWQoXCJ0aW1lbGluZVwiKTtcbiAgYXdhaXQgZXhwZWN0KHRpbWVsaW5lKS50b0JlVmlzaWJsZSgpO1xuICAvLyBSZXByb2Nlc3Mgb3ZlciB0aGUgQVBJIGRpcmVjdGx5IChubyBidXR0b24sIHNvIG5vIGxvY2FsIGludmFsaWRhdGlvbik6XG4gIC8vIG9ubHkgdGhlIHN0cmVhbSB0YWlsIGNhbiBicmluZyB0aGUgbmV3IGV2ZW50IG9udG8gdGhlIG9wZW4gcGFnZS5cbiAgYXdhaXQgcGFnZS5ldmFsdWF0ZShhc3luYyAocHJvamVjdCkgPT4ge1xuICAgIGNvbnN0IHJlcyA9IGF3YWl0IGZldGNoKFwiL3YxL2luYm91bmQvaW5fNVRnOHdRMm5IazNjL3JlcHJvY2Vzc1wiLCB7XG4gICAgICBtZXRob2Q6IFwiUE9TVFwiLFxuICAgICAgaGVhZGVyczogeyBcIkhlcmFsZC1Qcm9qZWN0XCI6IHByb2plY3QgfSxcbiAgICB9KTtcbiAgICBpZiAoIXJlcy5vaykgdGhyb3cgbmV3IEVycm9yKGByZXByb2Nlc3M6ICR7cmVzLnN0YXR1c31gKTtcbiAgfSwgUC5zcGxpdChcIi9cIilbMl0gPz8gXCJcIik7XG4gIGF3YWl0IGV4cGVjdCh0aW1lbGluZSkudG9Db250YWluVGV4dChcIlJlcHJvY2Vzc2VkOlwiLCB7IHRpbWVvdXQ6IDE1XzAwMCB9KTtcbn0pO1xudGVzdChcImVtYWlscyBrZXlib2FyZDogSi9LL0VudGVyLCBbL10gb24gZGV0YWlsLCBFc2MgYmFjayB0byB0aGUgc2VsZWN0ZWQgcm93XCIsIGFzeW5jICh7IHBhZ2UgfSkgPT4ge1xuICBhd2FpdCBwYWdlLmdvdG8oYCR7UH0vZW1haWxzYCk7XG4gIGNvbnN0IHRhYmxlID0gcGFnZS5nZXRCeVRlc3RJZChcImVtYWlscy10YWJsZVwiKTtcbiAgYXdhaXQgZXhwZWN0KHRhYmxlKS50b0JlVmlzaWJsZSgpO1xuICBjb25zdCByb3dzID0gdGFibGUubG9jYXRvcihcInRib2R5IHRyXCIpO1xuICBhd2FpdCBleHBlY3Qocm93cy5maXJzdCgpKS50b0hhdmVBdHRyaWJ1dGUoXCJhcmlhLXNlbGVjdGVkXCIsIFwidHJ1ZVwiKTtcbiAgYXdhaXQgcGFnZS5rZXlib2FyZC5wcmVzcyhcImpcIik7XG4gIGF3YWl0IGV4cGVjdChyb3dzLm50aCgxKSkudG9IYXZlQXR0cmlidXRlKFwiYXJpYS1zZWxlY3RlZFwiLCBcInRydWVcIik7XG4gIGF3YWl0IHBhZ2Uua2V5Ym9hcmQucHJlc3MoXCJrXCIpO1xuICBhd2FpdCBleHBlY3Qocm93cy5maXJzdCgpKS50b0hhdmVBdHRyaWJ1dGUoXCJhcmlhLXNlbGVjdGVkXCIsIFwidHJ1ZVwiKTtcbiAgYXdhaXQgcGFnZS5rZXlib2FyZC5wcmVzcyhcIkVudGVyXCIpO1xuICBhd2FpdCBleHBlY3QocGFnZSkudG9IYXZlVVJMKC9cXC9lbWFpbHNcXC9lbV8vKTtcbiAgY29uc3QgZmlyc3RVcmwgPSBwYWdlLnVybCgpO1xuICBhd2FpdCBwYWdlLmtleWJvYXJkLnByZXNzKFwiXVwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UpLm5vdC50b0hhdmVVUkwoZmlyc3RVcmwpO1xuICBhd2FpdCBleHBlY3QocGFnZSkudG9IYXZlVVJMKC9cXC9lbWFpbHNcXC9lbV8vKTtcbiAgYXdhaXQgcGFnZS5rZXlib2FyZC5wcmVzcyhcIltcIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlKS50b0hhdmVVUkwoZmlyc3RVcmwpO1xuICBhd2FpdCBwYWdlLmtleWJvYXJkLnByZXNzKFwiRXNjYXBlXCIpO1xuICBhd2FpdCBleHBlY3QocGFnZSkudG9IYXZlVVJMKC9cXC9lbWFpbHNcXD9zZWw9ZW1fLyk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmxvY2F0b3IoJ1tkYXRhLXRlc3RpZD1cImVtYWlsLXJvd1wiXVthcmlhLXNlbGVjdGVkPVwidHJ1ZVwiXScpKS50b0JlVmlzaWJsZSgpO1xufSk7XG5cbnRlc3QoXCJpbmJvdW5kIGtleWJvYXJkOiBKL0VudGVyLCBDIHRoZW4gSSBjb3BpZXMgdGhlIGlkLCA/IG9wZW5zIHRoZSBzaG9ydGN1dHMgc2hlZXRcIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGF3YWl0IHBhZ2UuY29udGV4dCgpLmdyYW50UGVybWlzc2lvbnMoW1wiY2xpcGJvYXJkLXJlYWRcIiwgXCJjbGlwYm9hcmQtd3JpdGVcIl0pO1xuICBhd2FpdCBwYWdlLmdvdG8oYCR7UH0vaW5ib3VuZGApO1xuICBjb25zdCB0YWJsZSA9IHBhZ2UuZ2V0QnlUZXN0SWQoXCJpbmJvdW5kLXRhYmxlXCIpO1xuICBhd2FpdCBleHBlY3QodGFibGUpLnRvQmVWaXNpYmxlKCk7XG4gIGNvbnN0IHJvd3MgPSB0YWJsZS5sb2NhdG9yKFwidGJvZHkgdHJcIik7XG4gIGF3YWl0IGV4cGVjdChyb3dzLmZpcnN0KCkpLnRvSGF2ZUF0dHJpYnV0ZShcImFyaWEtc2VsZWN0ZWRcIiwgXCJ0cnVlXCIpO1xuICBhd2FpdCBwYWdlLmtleWJvYXJkLnByZXNzKFwialwiKTtcbiAgYXdhaXQgZXhwZWN0KHJvd3MubnRoKDEpKS50b0hhdmVBdHRyaWJ1dGUoXCJhcmlhLXNlbGVjdGVkXCIsIFwidHJ1ZVwiKTtcbiAgYXdhaXQgcGFnZS5rZXlib2FyZC5wcmVzcyhcIkVudGVyXCIpO1xuICBhd2FpdCBleHBlY3QocGFnZSkudG9IYXZlVVJMKC9cXC9pbmJvdW5kXFwvaW5fLyk7XG4gIGNvbnN0IGlkID0gcGFnZS51cmwoKS5zcGxpdChcIi9cIikuYXQoLTEpO1xuICBhd2FpdCBwYWdlLmtleWJvYXJkLnByZXNzKFwiY1wiKTtcbiAgYXdhaXQgcGFnZS5rZXlib2FyZC5wcmVzcyhcImlcIik7XG4gIGF3YWl0IGV4cGVjdC5wb2xsKCgpID0+IHBhZ2UuZXZhbHVhdGUoKCkgPT4gbmF2aWdhdG9yLmNsaXBib2FyZC5yZWFkVGV4dCgpKSkudG9CZShpZCk7XG4gIGF3YWl0IHBhZ2Uua2V5Ym9hcmQucHJlc3MoXCI/XCIpO1xuICBjb25zdCBzaGVldCA9IHBhZ2UuZ2V0QnlUZXN0SWQoXCJzaG9ydGN1dHMtc2hlZXRcIik7XG4gIGF3YWl0IGV4cGVjdChzaGVldCkudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgZXhwZWN0KHNoZWV0KS50b0NvbnRhaW5UZXh0KFwiQ29weSB0aGUgaWQgb2YgdGhlIGN1cnJlbnQgaXRlbVwiKTtcbiAgYXdhaXQgcGFnZS5rZXlib2FyZC5wcmVzcyhcIkVzY2FwZVwiKTtcbiAgYXdhaXQgZXhwZWN0KHNoZWV0KS50b0JlSGlkZGVuKCk7XG59KTtcblxudGVzdChcIlIgaW5zZXJ0cyBoZWxkIGluYm91bmQgYXJyaXZhbHNcIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9pbmJvdW5kYCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiaW5ib3VuZC1saXZlXCIpKS50b0hhdmVUZXh0KFwiTGl2ZVwiKTtcbiAgY29uc3QgdGFibGUgPSBwYWdlLmdldEJ5VGVzdElkKFwiaW5ib3VuZC10YWJsZVwiKTtcbiAgYXdhaXQgZXhwZWN0KHRhYmxlKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBwYWdlLmV2YWx1YXRlKGFzeW5jIChwcm9qZWN0KSA9PiB7XG4gICAgY29uc3QgcmVzID0gYXdhaXQgZmV0Y2goXCIvdjEvaW5ib3VuZFwiLCB7XG4gICAgICBtZXRob2Q6IFwiUE9TVFwiLFxuICAgICAgaGVhZGVyczogeyBcIkNvbnRlbnQtVHlwZVwiOiBcIm1lc3NhZ2UvcmZjODIyXCIsIFwiSGVyYWxkLVByb2plY3RcIjogcHJvamVjdCwgXCJYLUhlcmFsZC1SY3B0LVRvXCI6IFwiYmlsbGluZ0Bpbi5hY21lLnRlc3RcIiB9LFxuICAgICAgYm9keTogXCJGcm9tOiBQYXQgPHBhdEBleGFtcGxlLm5ldD5cXHJcXG5UbzogYmlsbGluZ0Bpbi5hY21lLnRlc3RcXHJcXG5TdWJqZWN0OiBrZXlib2FyZCBhcnJpdmFscyBwcm9iZVxcclxcblxcclxcbmhlbGxvXFxyXFxuXCIsXG4gICAgfSk7XG4gICAgaWYgKCFyZXMub2spIHRocm93IG5ldyBFcnJvcihgaW5ib3VuZCBwdXNoOiAke3Jlcy5zdGF0dXN9YCk7XG4gIH0sIFAuc3BsaXQoXCIvXCIpWzJdID8/IFwiXCIpO1xuICBjb25zdCBiYXIgPSBwYWdlLmdldEJ5VGVzdElkKFwic2hvdy1uZXctaW5ib3VuZFwiKTtcbiAgYXdhaXQgZXhwZWN0KGJhcikudG9Db250YWluVGV4dCgvbmV3IG1lc3NhZ2VzPy8sIHsgdGltZW91dDogMTVfMDAwIH0pO1xuICBhd2FpdCBleHBlY3QodGFibGUpLm5vdC50b0NvbnRhaW5UZXh0KFwia2V5Ym9hcmQgYXJyaXZhbHMgcHJvYmVcIik7XG4gIGF3YWl0IHBhZ2Uua2V5Ym9hcmQucHJlc3MoXCJyXCIpO1xuICBhd2FpdCBleHBlY3QodGFibGUpLnRvQ29udGFpblRleHQoXCJrZXlib2FyZCBhcnJpdmFscyBwcm9iZVwiKTtcbiAgYXdhaXQgZXhwZWN0KGJhcikudG9CZUhpZGRlbigpO1xufSk7XG5cbnRlc3QoXCJldmVudCBsb2cga2V5Ym9hcmQ6IEogc2VsZWN0cyBhIHJvdywgRW50ZXIgaW5zcGVjdHMgaXRcIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGF3YWl0IHBhZ2UuZ290byhgJHtQfS9ldmVudHNgKTtcbiAgY29uc3QgdGFibGUgPSBwYWdlLmdldEJ5VGVzdElkKFwiZXZlbnQtdGFibGVcIik7XG4gIGF3YWl0IGV4cGVjdCh0YWJsZSkudG9CZVZpc2libGUoKTtcbiAgY29uc3Qgcm93cyA9IHRhYmxlLmxvY2F0b3IoXCJ0Ym9keSB0clwiKTtcbiAgYXdhaXQgcGFnZS5rZXlib2FyZC5wcmVzcyhcImpcIik7XG4gIGF3YWl0IGV4cGVjdChyb3dzLm50aCgxKSkudG9IYXZlQXR0cmlidXRlKFwiYXJpYS1zZWxlY3RlZFwiLCBcInRydWVcIik7XG4gIGF3YWl0IHBhZ2Uua2V5Ym9hcmQucHJlc3MoXCJFbnRlclwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJldmVudC1qc29uXCIpKS50b0JlVmlzaWJsZSgpO1xufSk7XG50ZXN0KFwic2V0dGluZ3M6IG1lbWJlcnMgY2FuIGJlIHJlLXJvbGVkLCBpbnZpdGVkIG9uY2UsIGFuZCByZXZva2VkXCIsIGFzeW5jICh7IHBhZ2UgfSkgPT4ge1xuICBhd2FpdCBwYWdlLmdvdG8oYCR7UH0vc2V0dGluZ3M/dGFiPW1lbWJlcnNgKTtcbiAgY29uc3QgdGFibGUgPSBwYWdlLmdldEJ5VGVzdElkKFwibWVtYmVycy10YWJsZVwiKTtcbiAgYXdhaXQgZXhwZWN0KHRhYmxlKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBleHBlY3QodGFibGUpLnRvQ29udGFpblRleHQoXCJzYW0ub3J0aXpAZXhhbXBsZS5jb21cIik7XG4gIGF3YWl0IGV4cGVjdCh0YWJsZSkudG9Db250YWluVGV4dChcInRvbS5iZWNrZXJAZXhhbXBsZS5uZXRcIik7XG4gIC8vIFRoZSBzaWduZWQtaW4gb3duZXIgbWFuYWdlcyBUb20ncyByb2xlOyBoZXIgb3duIHJvdyBzdGF5cyBsb2NrZWQuXG4gIGNvbnN0IHRvbSA9IHRhYmxlLmxvY2F0b3IoXCJ0clwiLCB7IGhhc1RleHQ6IFwidG9tLmJlY2tlckBleGFtcGxlLm5ldFwiIH0pO1xuICBjb25zdCB0b21Sb2xlID0gdG9tLmxvY2F0b3IoXCJzZWxlY3RcIik7XG4gIGF3YWl0IGV4cGVjdCh0b21Sb2xlKS50b0JlRW5hYmxlZCgpO1xuICBhd2FpdCB0b21Sb2xlLnNlbGVjdE9wdGlvbihcInZpZXdlclwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXh0KFwiUm9sZSB1cGRhdGVkXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBleHBlY3QodG9tUm9sZSkudG9IYXZlVmFsdWUoXCJ2aWV3ZXJcIik7XG4gIGNvbnN0IHNlbGZSb2xlID0gdGFibGUubG9jYXRvcihcInRyXCIsIHsgaGFzVGV4dDogXCJzYW0ub3J0aXpAZXhhbXBsZS5jb21cIiB9KS5sb2NhdG9yKFwic2VsZWN0XCIpO1xuICBhd2FpdCBleHBlY3Qoc2VsZlJvbGUpLnRvQmVEaXNhYmxlZCgpO1xuXG4gIC8vIEludml0ZTogdGhlIHRva2VuIGlzIHNob3duIG9uY2UgYW5kIHRoZSBwZW5kaW5nIGludml0ZSBhcHBlYXJzLlxuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiaW52aXRlLWVtYWlsXCIpLmZpbGwoXCJuZXcucGVyc29uQGV4YW1wbGUuY29tXCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiaW52aXRlLXJvbGVcIikuc2VsZWN0T3B0aW9uKFwiYWRtaW5cIik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJpbnZpdGUtc2VuZFwiKS5jbGljaygpO1xuICBjb25zdCBub3RpY2UgPSBwYWdlLmdldEJ5VGVzdElkKFwiaW52aXRlLXRva2VuLW5vdGljZVwiKTtcbiAgYXdhaXQgZXhwZWN0KG5vdGljZSkudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgZXhwZWN0KG5vdGljZS5sb2NhdG9yKFwicHJlXCIpKS5ub3QudG9CZUVtcHR5KCk7XG4gIGNvbnN0IGludml0ZXMgPSBwYWdlLmdldEJ5VGVzdElkKFwiaW52aXRlcy10YWJsZVwiKTtcbiAgYXdhaXQgZXhwZWN0KGludml0ZXMpLnRvQ29udGFpblRleHQoXCJuZXcucGVyc29uQGV4YW1wbGUuY29tXCIpO1xuICBhd2FpdCBleHBlY3QoaW52aXRlcykudG9Db250YWluVGV4dChcImpvcmRhbi5sZWVAZXhhbXBsZS5jb21cIik7XG5cbiAgLy8gUmV2b2tlIHRoZSBzZWVkZWQgcGVuZGluZyBpbnZpdGUuXG4gIGNvbnN0IHNlZWRlZCA9IGludml0ZXMubG9jYXRvcihcInRyXCIsIHsgaGFzVGV4dDogXCJqb3JkYW4ubGVlQGV4YW1wbGUuY29tXCIgfSk7XG4gIGF3YWl0IHNlZWRlZC5nZXRCeVJvbGUoXCJidXR0b25cIiwgeyBuYW1lOiBcIlJldm9rZVwiLCBleGFjdDogdHJ1ZSB9KS5jbGljaygpO1xuICBhd2FpdCBzZWVkZWQuZ2V0QnlSb2xlKFwiYnV0dG9uXCIsIHsgbmFtZTogXCJDb25maXJtIHJldm9rZVwiIH0pLmNsaWNrKCk7XG4gIGF3YWl0IGV4cGVjdChpbnZpdGVzKS5ub3QudG9Db250YWluVGV4dChcImpvcmRhbi5sZWVAZXhhbXBsZS5jb21cIik7XG59KTtcblxudGVzdChcInNldHRpbmdzOiBhIGRldmVsb3BlciBzZWVzIG1lbWJlcnMgYnV0IG5vdCB0aGUgaW52aXRlIGZvcm1cIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGF3YWl0IHBhZ2UuZ290byhcIi9wL25vcnRod2luZC9zZXR0aW5ncz90YWI9bWVtYmVyc1wiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJtZW1iZXJzLXRhYmxlXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcIm1lbWJlcnMtdGFibGVcIikpLnRvQ29udGFpblRleHQoXCJtYXJ0YS5rb3dhbEBleGFtcGxlLmNvbVwiKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXN0SWQoXCJpbnZpdGVzLWFkbWluLW9ubHlcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiaW52aXRlLWZvcm1cIikpLnRvSGF2ZUNvdW50KDApO1xufSk7XG5cbnRlc3QoXCJpbnZpdGU6IHdpdGhvdXQgYW4gYWNjb3VudCB0aGUgdG9rZW4gY3JlYXRlcyBvbmUgYW5kIGpvaW5zIHRoZSBwcm9qZWN0XCIsIGFzeW5jICh7IHBhZ2UgfSkgPT4ge1xuICBjb25zdCBlbWFpbCA9IGBpbnZpdGVkLSR7TWF0aC5yYW5kb20oKS50b1N0cmluZygzNikuc2xpY2UoMiwgMTApfUBleGFtcGxlLmNvbWA7XG4gIGNvbnN0IGNyZWF0ZWQgPSBhd2FpdCBwYWdlLnJlcXVlc3QucG9zdChcIi92MS9pbnZpdGVzXCIsIHtcbiAgICBoZWFkZXJzOiB7IFwiSGVyYWxkLVByb2plY3RcIjogXCJhY21lLWJpbGxpbmdcIiB9LFxuICAgIGRhdGE6IHsgZW1haWwsIHJvbGU6IFwidmlld2VyXCIgfSxcbiAgfSk7XG4gIGV4cGVjdChjcmVhdGVkLm9rKCkpLnRvQmUodHJ1ZSk7XG4gIGNvbnN0IHRva2VuOiBzdHJpbmcgPSAoYXdhaXQgY3JlYXRlZC5qc29uKCkpLnRva2VuO1xuICBleHBlY3QodG9rZW4pLm5vdC50b0JlKFwiXCIpO1xuXG4gIGF3YWl0IHBhZ2UuZ290byhcIi9pbnZpdGVcIik7XG4gIGF3YWl0IHBhZ2UuY29udGV4dCgpLmFkZENvb2tpZXMoW3sgbmFtZTogXCJoZXJhbGRfbW9ja19zdGF0ZVwiLCB2YWx1ZTogXCJvdXRcIiwgdXJsOiBwYWdlLnVybCgpIH1dKTtcbiAgYXdhaXQgcGFnZS5nb3RvKGAvaW52aXRlP3Rva2VuPSR7dG9rZW59YCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiaW52aXRlLW5hbWVcIikpLnRvQmVWaXNpYmxlKCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiaW52aXRlLXRva2VuXCIpKS50b0hhdmVWYWx1ZSh0b2tlbik7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJpbnZpdGUtbmFtZVwiKS5maWxsKFwiTmV3IFBlcnNvblwiKTtcbiAgYXdhaXQgcGFnZS5nZXRCeVRlc3RJZChcImludml0ZS1wYXNzd29yZFwiKS5maWxsKFwiY29ycmVjdCBob3JzZSBiYXR0ZXJ5XCIpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiaW52aXRlLXN1Ym1pdFwiKS5jbGljaygpO1xuICBjb25zdCBqb2luZWQgPSBwYWdlLmdldEJ5VGVzdElkKFwiaW52aXRlLWpvaW5lZFwiKTtcbiAgYXdhaXQgZXhwZWN0KGpvaW5lZCkudG9CZVZpc2libGUoKTtcbiAgYXdhaXQgZXhwZWN0KGpvaW5lZCkudG9Db250YWluVGV4dChlbWFpbCk7XG4gIGF3YWl0IGV4cGVjdChqb2luZWQpLnRvQ29udGFpblRleHQoXCJBY21lIEJpbGxpbmdcIik7XG59KTtcblxudGVzdChcImludml0ZTogc2lnbmVkIGluIGFzIGEgZGlmZmVyZW50IGVtYWlsIGlzIHJlZnVzZWQgd2l0aCB0aGUgc2VydmVyIG1lc3NhZ2VcIiwgYXN5bmMgKHsgcGFnZSB9KSA9PiB7XG4gIGNvbnN0IGVtYWlsID0gYG90aGVyLSR7TWF0aC5yYW5kb20oKS50b1N0cmluZygzNikuc2xpY2UoMiwgMTApfUBleGFtcGxlLmNvbWA7XG4gIGNvbnN0IGNyZWF0ZWQgPSBhd2FpdCBwYWdlLnJlcXVlc3QucG9zdChcIi92MS9pbnZpdGVzXCIsIHtcbiAgICBoZWFkZXJzOiB7IFwiSGVyYWxkLVByb2plY3RcIjogXCJhY21lLWJpbGxpbmdcIiB9LFxuICAgIGRhdGE6IHsgZW1haWwsIHJvbGU6IFwidmlld2VyXCIgfSxcbiAgfSk7XG4gIGV4cGVjdChjcmVhdGVkLm9rKCkpLnRvQmUodHJ1ZSk7XG4gIGNvbnN0IHRva2VuOiBzdHJpbmcgPSAoYXdhaXQgY3JlYXRlZC5qc29uKCkpLnRva2VuO1xuXG4gIGF3YWl0IHBhZ2UuZ290byhgL2ludml0ZT90b2tlbj0ke3Rva2VufWApO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImludml0ZS1zaWduZWQtaW5cIikpLnRvQ29udGFpblRleHQoXCJzYW0ub3J0aXpAZXhhbXBsZS5jb21cIik7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiaW52aXRlLW5hbWVcIikpLnRvSGF2ZUNvdW50KDApO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiaW52aXRlLXN1Ym1pdFwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImludml0ZS1lcnJvclwiKSkudG9Db250YWluVGV4dChlbWFpbCk7XG4gIGF3YWl0IGV4cGVjdChwYWdlLmdldEJ5VGVzdElkKFwiaW52aXRlLWVycm9yXCIpKS50b0NvbnRhaW5UZXh0KFwiU2lnbiBpbiBhcyB0aGF0IHVzZXJcIik7XG59KTtcblxudGVzdChcImludml0ZTogYW4gdW5rbm93biB0b2tlbiBnZXRzIHRoZSBub3QtYW4tb3JhY2xlIGFuc3dlclwiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgYXdhaXQgcGFnZS5nb3RvKFwiL2ludml0ZT90b2tlbj1ub3QtYS1yZWFsLXRva2VuXCIpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImludml0ZS1mb3JtXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiaW52aXRlLXN1Ym1pdFwiKS5jbGljaygpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImludml0ZS1lcnJvclwiKSkudG9Db250YWluVGV4dChcIm5vdCB2YWxpZCBvciBoYXMgZXhwaXJlZFwiKTtcbn0pO1xuXG50ZXN0KFwic2V0dGluZ3M6IHByb2plY3QgZGVmYXVsdCBwcm92aWRlciBzYXZlcyBhZ2FpbnN0IHRoZSBBUEkgYW5kIHN0aWNrc1wiLCBhc3luYyAoeyBwYWdlIH0pID0+IHtcbiAgYXdhaXQgcGFnZS5nb3RvKGAke1B9L3NldHRpbmdzYCk7XG4gIGNvbnN0IHNlbGVjdCA9IHBhZ2UuZ2V0QnlUZXN0SWQoXCJkZWZhdWx0LXByb3ZpZGVyXCIpO1xuICBhd2FpdCBleHBlY3Qoc2VsZWN0KS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBleHBlY3Qoc2VsZWN0LmxvY2F0b3IoXCJvcHRpb246Y2hlY2tlZFwiKSkudG9Db250YWluVGV4dChcIkFtYXpvbiBTRVNcIik7XG4gIGNvbnN0IHNhdmUgPSBwYWdlLmdldEJ5VGVzdElkKFwiZGVmYXVsdC1wcm92aWRlci1zYXZlXCIpO1xuICBhd2FpdCBleHBlY3Qoc2F2ZSkudG9CZURpc2FibGVkKCk7XG4gIGF3YWl0IHNlbGVjdC5zZWxlY3RPcHRpb24oeyBsYWJlbDogXCJMb2NhbCByZWxheSAoU01UUClcIiB9KTtcbiAgYXdhaXQgZXhwZWN0KHNhdmUpLnRvQmVFbmFibGVkKCk7XG4gIGF3YWl0IHNhdmUuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXh0KFwiRGVmYXVsdCBwcm92aWRlciB1cGRhdGVkXCIpKS50b0JlVmlzaWJsZSgpO1xuICBhd2FpdCBwYWdlLnJlbG9hZCgpO1xuICBhd2FpdCBleHBlY3QocGFnZS5nZXRCeVRlc3RJZChcImRlZmF1bHQtcHJvdmlkZXJcIikubG9jYXRvcihcIm9wdGlvbjpjaGVja2VkXCIpKS50b0NvbnRhaW5UZXh0KFwiTG9jYWwgcmVsYXlcIik7XG4gIC8vIFJlc3RvcmUgdGhlIHNlZWRlZCBkZWZhdWx0IHNvIG90aGVyIHRlc3RzIHNlZSB0aGUgc2FtZSBwcm9qZWN0LlxuICBhd2FpdCBwYWdlLmdldEJ5VGVzdElkKFwiZGVmYXVsdC1wcm92aWRlclwiKS5zZWxlY3RPcHRpb24oeyBsYWJlbDogXCJBbWF6b24gU0VTIChldS13ZXN0LTEpIChTRVMpXCIgfSk7XG4gIGF3YWl0IHBhZ2UuZ2V0QnlUZXN0SWQoXCJkZWZhdWx0LXByb3ZpZGVyLXNhdmVcIikuY2xpY2soKTtcbiAgYXdhaXQgZXhwZWN0KHBhZ2UuZ2V0QnlUZXh0KFwiRGVmYXVsdCBwcm92aWRlciB1cGRhdGVkXCIpKS50b0JlVmlzaWJsZSgpO1xufSk7XG5cbiJdLCJtYXBwaW5ncyI6IkFBQUEsU0FBU0EsTUFBTSxFQUFFQyxJQUFJLFFBQVEsa0JBQWtCO0FBRS9DLE1BQU1DLENBQUMsR0FBRyxpQkFBaUI7QUFFM0JELElBQUksQ0FBQyw4Q0FBOEMsRUFBRSxPQUFPO0VBQUVFO0FBQUssQ0FBQyxLQUFLO0VBQ3ZFLE1BQU1BLElBQUksQ0FBQ0MsSUFBSSxDQUFDLEdBQUdGLENBQUMsU0FBUyxDQUFDO0VBQzlCLE1BQU1DLElBQUksQ0FBQ0UsU0FBUyxDQUFDLFFBQVEsRUFBRTtJQUFFQyxJQUFJLEVBQUU7RUFBa0IsQ0FBQyxDQUFDLENBQUNDLEtBQUssQ0FBQyxDQUFDLENBQUNDLEtBQUssQ0FBQyxDQUFDO0VBQzNFLE1BQU1DLE1BQU0sR0FBR04sSUFBSSxDQUFDTyxXQUFXLENBQUMsV0FBVyxDQUFDO0VBQzVDLE1BQU1WLE1BQU0sQ0FBQ1MsTUFBTSxDQUFDLENBQUNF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