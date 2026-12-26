import { expect, test, type Page } from "@playwright/test";

const P = "/p/acme-billing";
const SCREENS: [name: string, path: string, ready: string][] = [
  ["overview", `${P}/overview`, "attn-card"],
  ["analytics", `${P}/analytics`, "analytics-totals"],
  ["costs", `${P}/costs`, "costs-totals"],
  ["emails", `${P}/emails`, "emails-table"],
  ["email", `${P}/emails/em_2xK9fQ7mRw4k`, "timeline"],
  ["sandbox", `${P}/sandbox?mode=test`, "sandbox-list"],
  ["inbound", `${P}/inbound`, "inbound-table"],
  ["inbound message", `${P}/inbound/in_5Tg8wQ2nHk3c`, "notice"],
  ["routes", `${P}/routes`, "routes-table"],
  ["domains", `${P}/domains`, "verify"],
  ["providers", `${P}/providers`, "providers-table"],
  ["providers inbound", `${P}/providers?tab=inbound`, "inbound-sources-table"],
  ["api keys", `${P}/api-keys`, "api-keys-table"],
  ["connect", `${P}/connect`, "connect-page"],
  ["suppressions", `${P}/suppressions`, "suppressions-table"],
  ["contacts", `${P}/contacts`, "contacts-table"],
  ["segments", `${P}/segments`, "segments-table"],
  ["broadcasts", `${P}/broadcasts`, "broadcasts-table"],
  ["broadcast", `${P}/broadcasts/bc_2xK9fQ7mRw4k`, "broadcast-stats"],
  ["triggers", `${P}/triggers`, "triggers-table"],
  ["trigger", `${P}/triggers/trg_2xK9fQ7mRw4k`, "trigger-firings-table"],
  ["webhooks", `${P}/webhooks`, "inspector"],
  ["settings", `${P}/settings`, "project-info"],
  ["settings sovereignty", `${P}/settings?tab=sovereignty`, "posture-panel"],
  ["settings members", `${P}/settings?tab=members`, "members-table"],
  ["event log", `${P}/events`, "event-table"],
  ["projects", `${P}/projects`, "projects-list"],
  ["organizations", `${P}/organizations`, "organizations-list"],
  ["organization", `${P}/organizations/org_SeedAcmeOrg1`, "org-info"],
  ["templates", `${P}/templates`, "template-editor"],
  ["sms conversations", `${P}/sms/conversations`, "sms-conversations-layout"],
  ["sms messages", `${P}/sms`, "sms-messages-table"],
  ["sms senders", `${P}/sms/senders`, "sms-senders-table"],
  ["sms message", `${P}/sms/sms_2xK9fQ7mRw4k`, "sms-timeline"],
  ["sms inbound", `${P}/sms/inbound`, "sms-inbound-table"],
  ["voice calls", `${P}/voice`, "voice-calls-table"],
  ["voice call", `${P}/voice/vc_2DoneMock1234`, "voice-script"],
  ["voice senders", `${P}/voice/senders`, "voice-senders-table"],
  ["voice inbound", `${P}/voice/inbound`, "voice-inbound-table"],
  ["playground", `${P}/playground`, "playground"],
  ["setup", `${P}/setup`, "setup"],
  ["invite", "/invite", "invite-form"],
  ["empty project", "/p/northwind/overview", "setup-checklist"],
];

// The preview iframe is deliberately sandboxed without allow-scripts and
// carries a meta CSP; Chrome logs a console error when an email tries to run
// script in it, which is the security control doing its job.
const EXPECTED_SANDBOX_ERROR = /^Blocked script execution in 'about:srcdoc' because the document's frame is sandboxed/;
function watchErrors(page: Page) {
  const errors: string[] = [];
  page.on("console", (m) => {
    if (m.type() === "error" && !EXPECTED_SANDBOX_ERROR.test(m.text())) errors.push(m.text());
  });
  page.on("pageerror", (e) => errors.push(String(e)));
  return errors;
}

for (const [w, h] of [[1440, 900], [390, 844]] as const) {
  for (const theme of ["light", "dark"] as const) {
    test.describe(`${w}px ${theme}`, () => {
      test.use({ viewport: { width: w, height: h }, colorScheme: theme });
      for (const [name, path, ready] of SCREENS) {
        test(`${name} renders without errors or sideways scroll`, async ({ page }) => {
          const errors = watchErrors(page);
          await page.goto(`${path}${path.includes("?") ? "&" : "?"}theme=${theme}`);
          await expect(page.getByTestId(ready).first()).toBeVisible();
          await expect(page.locator("html")).toHaveAttribute("data-theme", theme);
          // No networkidle wait: the Emails and Inbound lists hold an SSE
          // stream open by design, so the network never idles there; the
          // ready-table assertion above is the readiness signal.
          const [scroll, inner] = await page.evaluate(() => [document.documentElement.scrollWidth, window.innerWidth]);
          expect(scroll).toBeLessThanOrEqual(inner);
          expect(errors).toEqual([]);
        });
      }
    });
  }
}
