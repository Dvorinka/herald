import { expect, test, type Page } from "@playwright/test";

const P = "/p/acme-billing";

/** The mock's auth state rides in a cookie, so parallel workers stay isolated. */
async function mockAuth(page: Page, value: "bootstrap" | "out" | "no-projects") {
  const base = test.info().project.use.baseURL;
  if (!base) throw new Error("no baseURL in the dashboard project config");
  await page.context().addCookies([{ name: "herald_mock_state", value, url: base }]);
}

/** The mock's SSO fixture: herald_mock_oidc=1 turns the config endpoint on (default off). */
async function mockOIDC(page: Page) {
  const base = test.info().project.use.baseURL;
  if (!base) throw new Error("no baseURL in the dashboard project config");
  await page.context().addCookies([{ name: "herald_mock_oidc", value: "1", url: base }]);
}

test("first run: no users gates to bootstrap, and creating the owner lands on the overview", async ({ page }) => {
  await mockAuth(page, "bootstrap");
  await page.goto("/");
  await expect(page).toHaveURL(/\/bootstrap$/);
  await page.getByTestId("bootstrap-name").fill("Sam Ortiz");
  await page.getByTestId("bootstrap-email").fill("sam@acme.test");
  await page.getByTestId("bootstrap-password").fill("correct horse battery");
  await page.getByTestId("bootstrap-submit").click();
  await expect(page).toHaveURL(`${P}/overview`);
  await expect(page.getByTestId("hero-figure")).toBeVisible();
});

test("signed in with no projects: slug autogenerates, skipping shows the dashboard, creating works from there", async ({ page }) => {
  await mockAuth(page, "no-projects");
  await page.goto("/");
  await expect(page.getByTestId("first-project-form")).toBeVisible();
  await page.getByTestId("first-project-name").fill("First App");
  // The slug autogenerates from the name until edited by hand.
  await expect(page.getByTestId("first-project-slug")).toHaveValue("first-app");
  // Creating is offered, never forced: skipping lands on the visible
  // projectless dashboard, which carries the same form.
  await page.getByTestId("skip-first-project").click();
  await expect(page).toHaveURL("/dashboard");
  await expect(page.getByTestId("projectless-home")).toBeVisible();
  await expect(page.getByTestId("first-project-form")).toBeVisible();
  await page.getByTestId("first-project-name").fill("Invico");
  await expect(page.getByTestId("first-project-slug")).toHaveValue("invico");
  await page.getByTestId("create-first-project").click();
  await expect(page.getByTestId("first-key")).toBeVisible();
  await expect(page.getByTestId("first-key")).toContainText("hk_live_");
  await page.getByTestId("first-key").getByRole("button", { name: "Done" }).click();
  await expect(page).toHaveURL("/p/invico/overview");
});

test("bootstrap rejects a short password before sending", async ({ page }) => {
  await mockAuth(page, "bootstrap");
  await page.goto("/bootstrap");
  await page.getByTestId("bootstrap-name").fill("Sam Ortiz");
  await page.getByTestId("bootstrap-email").fill("sam@acme.test");
  await page.getByTestId("bootstrap-password").fill("short");
  await page.getByTestId("bootstrap-submit").click();
  await expect(page.getByTestId("bootstrap-error")).toContainText("at least 12 characters");
  await expect(page).toHaveURL(/\/bootstrap$/);
});

test("signed out: deep links gate to login and return to the page after sign-in", async ({ page }) => {
  await mockAuth(page, "out");
  await page.goto(`${P}/emails`);
  await expect(page).toHaveURL(new RegExp(`/login\\?next=${encodeURIComponent(`${P}/emails`)}`));
  await page.getByTestId("login-email").fill("sam@acme.test");
  await page.getByTestId("login-password").fill("wrong-password");
  await page.getByTestId("login-submit").click();
  await expect(page.getByTestId("login-error")).toContainText("That email or password is not right.");
  await page.getByTestId("login-password").fill("correct horse battery");
  await page.getByTestId("login-submit").click();
  await expect(page).toHaveURL(`${P}/emails`);
});

test("sso button shows only when the instance configures SSO, and lands signed in", async ({ page }) => {
  await mockAuth(page, "out");
  await page.goto("/login");
  await expect(page.getByTestId("login-sso")).toHaveCount(0);
  await mockOIDC(page);
  await page.reload();
  await expect(page.getByTestId("login-sso")).toBeVisible();
  await page.getByTestId("login-sso").click();
  await expect(page).toHaveURL(`${P}/overview`);
});

test("the sso callback refusal explains itself on the login page", async ({ page }) => {
  await mockAuth(page, "out");
  await page.goto("/login?error=oidc_failed");
  await expect(page.getByTestId("login-error")).toContainText("SSO sign-in did not complete");
});

test("signing out ends the session and the gate keeps the browser on login", async ({ page }) => {
  await mockAuth(page, "out");
  await page.goto("/login");
  await page.getByTestId("login-email").fill("sam@acme.test");
  await page.getByTestId("login-password").fill("correct horse battery");
  await page.getByTestId("login-submit").click();
  await expect(page).toHaveURL(`${P}/overview`);
  await page.getByTestId("sign-out").click();
  await expect(page).toHaveURL(/\/login$/);
  await page.goto(`${P}/overview`);
  await expect(page).toHaveURL(/\/login/);
});
