import { expect, test, type Page } from "@playwright/test";

const P = "/p/acme-billing";

/** The mock's auth state rides in a cookie, so parallel workers stay isolated. */
async function mockAuth(page: Page, value: "totpout") {
  const base = test.info().project.use.baseURL;
  if (!base) throw new Error("no baseURL in the dashboard project config");
  await page.context().addCookies([{ name: "herald_mock_state", value, url: base }]);
}

test("security dialog: enroll with a wrong code, then confirm and see recovery codes once", async ({ page }) => {
  await page.goto(`${P}/overview`);
  await page.getByTestId("security-open").click();
  await expect(page.getByTestId("security-dialog")).toBeVisible();
  await page.getByTestId("totp-enroll-start").click();
  await expect(page.getByTestId("totp-secret")).toContainText("JBSWY3DPEHPK3PXQ");
  await page.getByTestId("totp-confirm-code").fill("000000");
  await page.getByTestId("totp-confirm-submit").click();
  await expect(page.getByTestId("totp-error")).toContainText("not right");
  await page.getByTestId("totp-confirm-code").fill("123456");
  await page.getByTestId("totp-confirm-submit").click();
  await expect(page.getByTestId("totp-recovery-codes")).toContainText("K7P2Q-9X4MR");
  await page.getByTestId("totp-done").click();
  await expect(page.getByTestId("security-dialog")).toBeHidden();

  await page.getByTestId("security-open").click();
  await expect(page.getByTestId("totp-enabled")).toBeVisible();
});

test("security dialog: revoke another session and change the password", async ({ page }) => {
  await page.goto(`${P}/overview`);
  await page.getByTestId("security-open").click();
  await expect(page.getByTestId("security-dialog")).toBeVisible();
  await expect(page.getByTestId("session-row")).toHaveCount(2);
  await expect(page.getByTestId("session-provenance")).toHaveCount(1);
  await expect(page.getByTestId("session-provenance")).toContainText("203.0.113.7");
  await expect(page.getByTestId("session-provenance")).toContainText("Mock browser");
  await expect(page.getByTestId("revoke-others")).toBeVisible();
  await page.getByTestId("revoke-session").first().click();
  await expect(page.getByTestId("session-row")).toHaveCount(1);
  await expect(page.getByTestId("revoke-others")).toBeHidden();

  await page.getByTestId("pwd-current").fill("not the password");
  await page.getByTestId("pwd-new").fill("a brand new password");
  await page.getByTestId("pwd-submit").click();
  await expect(page.getByTestId("pwd-error")).toContainText("not right");
  await page.getByTestId("pwd-current").fill("correct horse battery");
  await page.getByTestId("pwd-submit").click();
  await expect(page.getByTestId("pwd-done")).toBeVisible();
});

test("login with TOTP on: password alone fails, the code field signs in", async ({ page }) => {
  await mockAuth(page, "totpout");
  await page.goto("/login");
  await page.getByTestId("login-email").fill("sam@acme.test");
  await page.getByTestId("login-password").fill("correct horse battery");
  await page.getByTestId("login-submit").click();
  await expect(page.getByTestId("login-error")).toContainText("not right");
  await page.getByTestId("login-totp").fill("123456");
  await page.getByTestId("login-submit").click();
  await expect(page).toHaveURL(`${P}/overview`);
});
