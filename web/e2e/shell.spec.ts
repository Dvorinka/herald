import { expect, test } from "@playwright/test";

const P = "/p/acme-billing";

test("the sidebar is a single-scroll-free hub menu with one active entry", async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(`${P}/sms/conversations`);
  await expect(page.getByTestId("sms-conversations-layout")).toBeVisible();
  await expect(page.locator(".sidebar .nav-item[aria-current='page']")).toHaveCount(1);
  await expect(page.getByTestId("nav-sms")).toHaveAttribute("aria-current", "page");
  const dims = await page.locator(".sidebar .nav").evaluate((el) => ({ scrollHeight: el.scrollHeight, clientHeight: el.clientHeight }));
  expect(dims.scrollHeight).toBeLessThanOrEqual(dims.clientHeight + 1);

  await page.getByTestId("hub-tab-sms-senders").click();
  await expect(page).toHaveURL(`${P}/sms/senders`);
  await expect(page.getByTestId("sms-senders-table")).toBeVisible();
  await expect(page.getByTestId("nav-sms")).toHaveAttribute("aria-current", "page");

  await page.getByTestId("hub-tab-sms-inbound").click();
  await expect(page).toHaveURL(`${P}/sms/inbound`);
  await expect(page.getByTestId("sms-inbound-table")).toBeVisible();
});

test("mail hub tabs keep the Mail entry active across its pages", async ({ page }) => {
  await page.goto(`${P}/emails`);
  await expect(page.getByTestId("emails-table")).toBeVisible();
  await expect(page.getByTestId("nav-emails")).toHaveAttribute("aria-current", "page");
  await page.getByTestId("hub-tab-routes").click();
  await expect(page).toHaveURL(`${P}/routes`);
  await expect(page.getByTestId("routes-table")).toBeVisible();
  await expect(page.getByTestId("nav-emails")).toHaveAttribute("aria-current", "page");
  await page.getByTestId("hub-tab-templates").click();
  await expect(page).toHaveURL(`${P}/templates`);
  await expect(page.getByTestId("template-editor")).toBeVisible();
  await expect(page.getByTestId("nav-emails")).toHaveAttribute("aria-current", "page");
});

test("audience, insights and connect hubs unify sub-pages as tabs", async ({ page }) => {
  await page.goto(`${P}/contacts`);
  await expect(page.getByTestId("contacts-table")).toBeVisible();
  await expect(page.getByTestId("nav-contacts")).toHaveAttribute("aria-current", "page");
  await page.getByTestId("hub-tab-broadcasts").click();
  await expect(page).toHaveURL(`${P}/broadcasts`);
  await expect(page.getByTestId("broadcasts-table")).toBeVisible();
  await expect(page.getByTestId("nav-contacts")).toHaveAttribute("aria-current", "page");

  await page.goto(`${P}/costs`);
  await expect(page.getByTestId("costs-providers")).toBeVisible();
  await expect(page.getByTestId("nav-analytics")).toHaveAttribute("aria-current", "page");
  await page.getByTestId("hub-tab-analytics").click();
  await expect(page).toHaveURL(`${P}/analytics`);
  await expect(page.getByTestId("analytics-totals")).toBeVisible();

  await page.goto(`${P}/playground`);
  await expect(page.getByTestId("playground")).toBeVisible();
  await expect(page.getByTestId("nav-connect")).toHaveAttribute("aria-current", "page");
  await page.getByTestId("hub-tab-connect").click();
  await expect(page).toHaveURL(`${P}/connect`);
  await expect(page.getByTestId("connect-page")).toBeVisible();
});

test("overview channel cards link into each channel hub", async ({ page }) => {
  await page.goto(`${P}/overview`);
  await expect(page.getByTestId("channel-snapshot")).toBeVisible();
  await expect(page.getByTestId("channel-card-email")).toBeVisible();
  await expect(page.getByTestId("channel-card-inbound")).toBeVisible();
  await page.getByTestId("channel-card-voice").click();
  await expect(page).toHaveURL(`${P}/voice`);
  await expect(page.getByTestId("voice-calls-table")).toBeVisible();
  await expect(page.getByTestId("nav-voice")).toHaveAttribute("aria-current", "page");
  await expect(page.getByTestId("hub-tab-voice-senders")).toBeVisible();
});
