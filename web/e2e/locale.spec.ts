import { expect, test, type Page } from "@playwright/test";

const P = "/p/acme-billing";

/** The mock's auth state rides in a cookie, so parallel workers stay isolated. */
async function mockAuth(page: Page, value: "out") {
  const base = test.info().project.use.baseURL;
  if (!base) throw new Error("no baseURL in the dashboard project config");
  // The prefs bucket cookie isolates this flow's cs switch from the
  // default bucket every other worker hydrates from.
  await page.context().addCookies([
    { name: "herald_mock_state", value, url: base },
    { name: "herald_mock_prefs", value: "locale-test", url: base },
  ]);
}

test("switching language to Czech relabels the dashboard and persists", async ({ page }) => {
  await mockAuth(page, "out");
  await page.goto("/login");
  await expect(page).toHaveTitle(/herald/);
  await expect.poll(() => page.evaluate(() => document.documentElement.lang)).toBe("en");
  await expect(page.getByRole("heading", { name: "Sign in", exact: true })).toBeVisible();

  // The auth shell carries the same switcher as the app topbar.
  await page.getByTestId("locale-switcher").click();
  await page.getByTestId("locale-cs").click();

  await expect.poll(() => page.evaluate(() => document.documentElement.lang)).toBe("cs");
  await expect(page.getByRole("heading", { name: "Přihlásit se", exact: true })).toBeVisible();
  await expect(page.getByTestId("login-submit")).toContainText("Přihlásit se");
  await expect.poll(() => page.evaluate(() => localStorage.getItem("herald.locale"))).toBe("cs");

  // Sign in: the Czech session lands on the Czech overview.
  await page.getByTestId("login-email").fill("sam@acme.test");
  await page.getByTestId("login-password").fill("correct horse battery");
  await page.getByTestId("login-submit").click();
  await expect(page).toHaveURL(`${P}/overview`);
  await expect(page.getByTestId("nav-overview")).toContainText("Přehled");

  // Persistence: a reload keeps Czech (localStorage, then the server pref).
  await page.reload();
  await expect(page.getByTestId("nav-overview")).toContainText("Přehled");
  await expect.poll(() => page.evaluate(() => document.documentElement.lang)).toBe("cs");

  // A list screen relabels too.
  await page.goto(`${P}/emails`);
  await expect(page.getByRole("heading", { name: "E-maily", exact: true })).toBeVisible();

  // Switching back from the topbar restores English.
  await page.getByTestId("locale-switcher").click();
  await page.getByTestId("locale-en").click();
  await expect.poll(() => page.evaluate(() => document.documentElement.lang)).toBe("en");
  await expect(page.getByRole("heading", { name: "Emails", exact: true })).toBeVisible();
});
