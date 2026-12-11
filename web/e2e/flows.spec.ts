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
