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
  await page.getByTestId("bootstrap-name").fill("First Run");
  await page.getByTestId("bootstrap-email").fill("sam@acme.test");
  await page.getByTestId("bootstrap-password").fill("correct horse battery");
  await page.getByTestId("bootstrap-submit").click();
  await expect(page).toHaveURL("/p/first-run/overview");
  await expect(page.getByTestId("hero-figure")).toBeVisible();
});

test("signed in with no projects: the personal project is provisioned and the dashboard opens", async ({ page }) => {
  await mockAuth(page, "no-projects");
  await page.goto("/");
  await expect(page).toHaveURL(/\/p\/sam-ortiz(?:-\d+)?\/overview$/);
  await expect(page.getByTestId("hero-figure")).toBeVisible();
  await expect(page.getByTestId("first-project-form")).toHaveCount(0);
  await expect(page.getByTestId("nav-projects")).toHaveCount(0);
  await expect(page.getByTestId("nav-organizations")).toHaveCount(0);
});

test("single-workspace user reaches projects and organizations from settings", async ({ page }) => {
  await mockAuth(page, "no-projects");
  await page.goto("/");
  await expect(page).toHaveURL(/\/p\/sam-ortiz(?:-\d+)?\/overview$/);
  await expect(page.getByTestId("nav-projects")).toHaveCount(0);
  await expect(page.getByTestId("nav-organizations")).toHaveCount(0);
  const prefix = new URL(page.url()).pathname.replace(/\/overview$/, "");
  await page.goto(`${prefix}/settings`);
  await expect(page.getByTestId("workspace-links")).toBeVisible();
  await page.getByTestId("workspace-links").getByRole("link", { name: "Projects" }).click();
  await expect(page).toHaveURL(`${prefix}/projects`);
  await expect(page.getByTestId("projects-list")).toBeVisible();
  await page.goto(`${prefix}/settings`);
  await page.getByTestId("workspace-links").getByRole("link", { name: "Organizations" }).click();
  await expect(page).toHaveURL(`${prefix}/organizations`);
  await expect(page.getByTestId("organizations-list")).toBeVisible();
  await expect(page.getByTestId("organization-row")).toHaveCount(0);
  await expect(page.getByText("No organizations yet")).toBeVisible();
});

test("multi-workspace user keeps the Instance links in the sidebar", async ({ page }) => {
  await page.goto(`${P}/overview`);
  await expect(page.getByTestId("nav-projects")).toBeVisible();
  await expect(page.getByTestId("nav-organizations")).toBeVisible();
});

test("root-level route opens emails directly for a projectless account", async ({ page }) => {
  await mockAuth(page, "no-projects");
  await page.goto("/emails");
  await expect(page).toHaveURL(/\/p\/sam-ortiz(?:-\d+)?\/emails$/);
  await expect(page.getByText("No emails yet")).toBeVisible();
  await expect(page.getByTestId("nav-overview")).toBeVisible();
  await expect(page.getByTestId("nav-emails")).toBeVisible();
  await expect(page.getByTestId("nav-domains")).toBeVisible();
  await expect(page.getByTestId("nav-api-keys")).toBeVisible();
  await expect(page.getByTestId("first-project-form")).toHaveCount(0);
});

test("root-level route preserves query string when resolving the workspace", async ({ page }) => {
  await page.goto("/domains?q=mail");
  await expect(page).toHaveURL(`${P}/domains?q=mail`);
});

test("root-level route gates signed-out callers to login and returns to that screen", async ({ page }) => {
  await mockAuth(page, "out");
  await page.goto("/emails");
  await expect(page).toHaveURL(/\/login\?next=%2Femails$/);
  await page.getByTestId("login-email").fill("sam@acme.test");
  await page.getByTestId("login-password").fill("correct horse battery");
  await page.getByTestId("login-submit").click();
  await expect(page).toHaveURL(`${P}/emails`);
});

test("onboarding uses four steps with no manual project-creation step", async ({ page }) => {
  await mockAuth(page, "bootstrap");
  await page.goto("/bootstrap");
  await expect(page.locator(".ob-count")).toHaveText("Step 1 of 4");
  await expect(page.getByText("Open your project")).toHaveCount(0);
  await mockAuth(page, "no-projects");
  await page.goto("/setup");
  await expect(page).toHaveURL(/\/p\/sam-ortiz(?:-\d+)?\/setup$/);
  await expect(page.locator(".ob-count")).toHaveText("Step 2 of 4");
  await expect(page.getByText("Open your project")).toHaveCount(0);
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
