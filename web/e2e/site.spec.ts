import { expect, test, type Page } from "@playwright/test";

// The landing page (web/site), served from its production build at /.

const H1 = "Email you run yourself. Every step announced.";

function watchErrors(page: Page) {
  const errors: string[] = [];
  page.on("console", (m) => {
    if (m.type() === "error") errors.push(m.text());
  });
  page.on("pageerror", (e) => errors.push(String(e)));
  return errors;
}

/** The estimator's two monthly totals, self-hosted first and hosted example second. */
const selfTotal = (page: Page) => page.locator("#cost .cost-line").first().locator(".cost-total");
const hostedTotal = (page: Page) => page.locator("#cost .cost-line").nth(1).locator(".cost-total");

for (const [w, h] of [[1440, 900], [390, 844]] as const) {
  for (const theme of ["light", "dark"] as const) {
    test.describe(`${w}px ${theme}`, () => {
      test.use({ viewport: { width: w, height: h }, colorScheme: theme });

      test("landing renders without errors or sideways scroll", async ({ page }) => {
        const errors = watchErrors(page);
        await page.goto(`./?theme=${theme}`);
        await expect(page.getByRole("heading", { level: 1 })).toHaveText(H1);
        await expect(page.locator("html")).toHaveAttribute("data-theme", theme);
        // Every section, so lazy images and in-view animations get their turn.
        for (const id of ["routes", "how", "status", "dashboard", "cost", "run"]) await page.locator(`#${id}`).scrollIntoViewIfNeeded();
        await page.waitForLoadState("networkidle");
        const [scroll, inner] = await page.evaluate(() => [document.documentElement.scrollWidth, window.innerWidth]);
        expect(scroll).toBeLessThanOrEqual(inner);
        const broken = await page.locator(`img.only-${theme}`).evaluateAll((imgs) =>
          imgs.filter((i) => i instanceof HTMLImageElement && i.complete && i.naturalWidth === 0).map((i) => i.getAttribute("src")),
        );
        expect(broken).toEqual([]);
        expect(errors).toEqual([]);
      });
    });
  }
}

// The console plays one run by itself shortly after load; wait for it so a click is never swallowed mid-run.
async function ready(page: Page) {
  await page.goto("./");
  await expect(page.getByRole("button", { name: "Send this email" })).not.toHaveAttribute("aria-disabled", "true", { timeout: 10_000 });
}

test.describe("hero console", () => {
  test("announces the events of the outcome you pick", async ({ page }) => {
    await ready(page);
    await page.getByRole("radio", { name: "Delayed" }).check();
    await expect(page.locator(".ledger li")).toHaveCount(0);
    await page.getByRole("button", { name: "Send this email" }).click();
    await expect(page.locator(".ledger li code")).toHaveText(["email.queued", "email.sent", "email.delayed", "email.delivered"], { timeout: 10_000 });
    await expect(page.locator(".console-to code")).toHaveText("ops@example.org");
  });

  test("a bounced address is skipped before the provider the second time", async ({ page }) => {
    await ready(page);
    await page.getByRole("radio", { name: "Bounced" }).check();
    await page.getByRole("button", { name: "Send this email" }).click();
    await expect(page.locator(".ledger li code")).toHaveText(["email.queued", "email.sent", "email.bounced"], { timeout: 10_000 });
    const again = page.getByRole("button", { name: "Send it again" });
    await expect(again).not.toHaveAttribute("aria-disabled", "true");
    await again.click();
    await expect(page.locator(".ledger li code")).toHaveText(["email.queued", "email.suppressed"], { timeout: 10_000 });
  });

  test("picking an outcome cancels the demo that would have played", async ({ page }) => {
    await page.goto("./");
    await page.getByRole("radio", { name: "Complaint" }).check();
    await page.waitForTimeout(3500);
    await expect(page.locator(".ledger li")).toHaveCount(0);
  });
});

test("the channel switcher runs SMS and push examples", async ({ page }) => {
  await page.goto("./");
  const sms = page.getByRole("button", { name: "SMS", exact: true });
  await sms.click();
  await expect(sms).toHaveAttribute("aria-pressed", "true");
  await expect(page.locator(".console-bar code")).toHaveText("POST /v1/sms/messages");
  await expect(page.locator(".console-to code")).toHaveText("+15551234567");
  await page.getByRole("radio", { name: "Failed" }).check();
  await page.getByRole("button", { name: "Send this SMS" }).click();
  await expect(page.locator(".ledger li code")).toHaveText(["sms.queued", "sms.sent", "sms.failed"], { timeout: 10_000 });

  await page.getByRole("button", { name: "Push", exact: true }).click();
  await expect(page.locator(".console-bar code")).toHaveText("POST /v1/push/messages");
  await expect(page.locator(".console-to code")).toHaveText("psub_01J9Z3K7");
  await page.getByRole("radio", { name: "Gone" }).check();
  await page.getByRole("button", { name: "Send this push" }).click();
  await expect(page.locator(".ledger li code")).toHaveText(["push.queued", "push.subscription_gone"], { timeout: 10_000 });
});

test("the theme toggle flips and remembers the colour theme", async ({ page }) => {
  await page.goto("./");
  const html = page.locator("html");
  const toggle = page.getByRole("button", { name: "Toggle colour theme" });
  const before = (await html.getAttribute("data-theme")) === "dark" ? "dark" : "light";
  const after = before === "dark" ? "light" : "dark";
  await expect(toggle).toHaveAttribute("aria-pressed", String(before === "dark"));
  await toggle.click();
  await expect(html).toHaveAttribute("data-theme", after);
  await expect(toggle).toHaveAttribute("aria-pressed", String(after === "dark"));
  await page.reload();
  await expect(html).toHaveAttribute("data-theme", after);
});

test("the walkthrough shows one chapter at a time, by mouse and by keyboard", async ({ page }) => {
  await page.goto("./");
  const send = page.locator("#walk-panel-send");
  const receive = page.locator("#walk-panel-receive");
  await expect(send).toBeVisible();
  await expect(receive).toBeHidden();
  await page.locator("#walk-tab-receive").click();
  await expect(page.locator("#walk-tab-receive")).toHaveAttribute("aria-selected", "true");
  await expect(receive).toBeVisible();
  await expect(receive).toContainText("Written to Postgres");
  await expect(send).toBeHidden();
  await page.keyboard.press("ArrowDown");
  await expect(page.locator("#walk-tab-notify")).toHaveAttribute("aria-selected", "true");
  await expect(page.locator("#walk-tab-notify")).toBeFocused();
  await expect(page.locator("#walk-panel-notify")).toContainText("Eight attempts over about 28 hours");
});

test("the dashboard tabs swap the screenshot", async ({ page }) => {
  await page.goto("./");
  const panel = page.locator("#screen-panel");
  const webhooks = page.getByRole("tab", { name: "Webhooks", exact: true });
  await webhooks.click();
  await expect(webhooks).toHaveAttribute("aria-selected", "true");
  // The old screen fades out while the new one fades in; wait for the swap to finish.
  await expect(panel.getByRole("img", { name: /dashboard, webhooks:/ })).toBeVisible();
  await expect(panel.getByRole("img", { name: /dashboard, overview:/ })).toHaveCount(0);
  // Arrow keys move through the tabs and the focus follows.
  await page.keyboard.press("ArrowRight");
  await expect(page.getByRole("tab", { name: "Command palette", exact: true })).toHaveAttribute("aria-selected", "true");
  await expect(page.getByRole("tab", { name: "Command palette", exact: true })).toBeFocused();
  // New v1.6 SMS and Costs tabs follow Command palette.
  await page.getByRole("tab", { name: "SMS", exact: true }).click();
  await expect(panel.getByRole("img", { name: /dashboard, sms:/ })).toBeVisible();
  await page.getByRole("tab", { name: "Costs", exact: true }).click();
  await expect(panel.getByRole("img", { name: /dashboard, costs:/ })).toBeVisible();
});

test.describe("on a phone", () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true });

  test("swiping the screenshot frame moves between dashboard screens", async ({ page }) => {
    await page.goto("./");
    await page.locator("#dashboard").scrollIntoViewIfNeeded();
    const panel = page.locator("#screen-panel");
    await expect(panel.getByRole("img", { name: /dashboard, overview:/ })).toBeVisible();

    // Dispatch a real swipe sequence through the browser's TouchEvent constructor.
    const swipe = (fromX: number, toX: number) =>
      panel.evaluate(
        (el, [fx, tx]) => {
          const rect = el.getBoundingClientRect();
          const y = rect.top + rect.height / 2;
          const start = new Touch({ identifier: 1, target: el, clientX: fx, clientY: y });
          const end = new Touch({ identifier: 1, target: el, clientX: tx, clientY: y });
          el.dispatchEvent(new TouchEvent("touchstart", { touches: [start], changedTouches: [start], bubbles: true }));
          el.dispatchEvent(new TouchEvent("touchend", { touches: [], changedTouches: [end], bubbles: true }));
        },
        [fromX, toX] as const,
      );

    const box = await panel.boundingBox();
    if (!box) throw new Error("panel has no box");
    // Swipe left (next screen): start near the right edge, end near the left.
    await swipe(box.x + box.width - 30, box.x + 30);
    await expect(page.getByRole("tab", { name: "One email", exact: true })).toHaveAttribute("aria-selected", "true");
    // Swipe right (previous screen): start near the left edge, end near the right.
    await swipe(box.x + 30, box.x + box.width - 30);
    await expect(page.getByRole("tab", { name: "Overview", exact: true })).toHaveAttribute("aria-selected", "true");
  });

  test("the menu opens, lists the sections and closes on a choice", async ({ page }) => {
    await page.goto("./");
    const menu = page.getByRole("button", { name: "Menu" });
    await expect(page.locator("#menu")).toBeHidden();
    await menu.click();
    await expect(page.locator("#menu")).toBeVisible();
    await page.locator("#menu").getByRole("link", { name: "Run it" }).click();
    await expect(page.locator("#menu")).toBeHidden();
    await expect(page.locator("#run")).toBeInViewport();
  });

  test("the menu closes on Escape and returns focus to the button", async ({ page }) => {
    await page.goto("./");
    const menuButton = page.getByRole("button", { name: "Menu" });
    await menuButton.click();
    await expect(page.locator("#menu")).toBeVisible();
    // Focus moves into the menu when it opens.
    await expect(page.locator("#menu a").first()).toBeFocused();
    await page.keyboard.press("Escape");
    await expect(page.locator("#menu")).toBeHidden();
    await expect(menuButton).toBeFocused();
  });

  test("focus is trapped inside the open menu", async ({ page }) => {
    await page.goto("./");
    await page.getByRole("button", { name: "Menu" }).click();
    await expect(page.locator("#menu")).toBeVisible();
    const links = page.locator("#menu a");
    const count = await links.count();
    // Tab forward from the last link wraps to the first.
    await links.nth(count - 1).focus();
    await page.keyboard.press("Tab");
    await expect(links.first()).toBeFocused();
    // Shift+Tab from the first link wraps to the last.
    await page.keyboard.press("Shift+Tab");
    await expect(links.nth(count - 1)).toBeFocused();
  });
});

test.describe("cost estimator", () => {
  test("computes both monthly totals from the default assumptions", async ({ page }) => {
    await page.goto("./");
    // Defaults: 50,000 messages, $0.10 per 1,000 through a provider, the Resend example.
    await expect(page.getByRole("spinbutton", { name: "Messages per month" })).toHaveValue("50000");
    await expect(selfTotal(page)).toHaveText("$5.00");
    await expect(hostedTotal(page)).toHaveText("$20.00");
    await expect(page.locator("#cost .cost-formula").first()).toContainText("50,000 / 1,000 × $0.10 = $5.00");
    await expect(page.locator("#cost .cost-formula").nth(1)).toContainText("50,000 / 1,000 × $0.40 = $20.00");
    await expect(page.locator("#cost .cost-say")).toContainText("About $15.00 less per month");
  });

  test("presets, the slider and the number input stay in sync", async ({ page }) => {
    await page.goto("./");
    const volume = page.getByRole("spinbutton", { name: "Messages per month" });
    const slider = page.getByRole("slider", { name: "Messages per month, slider" });
    await page.getByRole("radio", { name: "100,000", exact: true }).check();
    await expect(volume).toHaveValue("100000");
    await expect(slider).toHaveValue("100000");
    await expect(selfTotal(page)).toHaveText("$10.00");
    // The number input drives the same state, and no preset matches a custom volume.
    await volume.fill("250000");
    await expect(slider).toHaveValue("250000");
    await expect(page.getByRole("radio", { name: "100,000", exact: true })).not.toBeChecked();
    await expect(selfTotal(page)).toHaveText("$25.00");
    await expect(hostedTotal(page)).toHaveText("$100.00");
  });

  test("the keyboard drives the slider and the number input", async ({ page }) => {
    await page.goto("./");
    const slider = page.getByRole("slider", { name: "Messages per month, slider" });
    await slider.focus();
    await page.keyboard.press("ArrowRight");
    await expect(slider).toHaveValue("51000");
    await expect(selfTotal(page)).toHaveText("$5.10");
    const volume = page.getByRole("spinbutton", { name: "Messages per month" });
    await volume.focus();
    await page.keyboard.press("Control+A");
    await page.keyboard.type("200000");
    await expect(volume).toHaveValue("200000");
    await expect(selfTotal(page)).toHaveText("$20.00");
  });

  test("direct delivery zeroes the per-message cost and disables the rate", async ({ page }) => {
    await page.goto("./");
    const rate = page.getByRole("spinbutton", { name: "Provider rate, per 1,000" });
    await expect(rate).toBeEnabled();
    await page.getByRole("radio", { name: "Direct or your own SMTP" }).check();
    await expect(rate).toBeDisabled();
    await expect(selfTotal(page)).toHaveText("$0.00");
    await expect(page.locator("#cost .cost-formula").first()).toContainText("no per-message fee");
    await expect(page.locator("#cost .cost-say")).toContainText("About $20.00 less per month");
    // Back to a provider restores the editable rate and its total.
    await page.getByRole("radio", { name: "Through a provider" }).check();
    await expect(rate).toBeEnabled();
    await expect(selfTotal(page)).toHaveText("$5.00");
  });

  test("the rate is editable and the hosted example can be switched, honestly in both directions", async ({ page }) => {
    await page.goto("./");
    await page.getByRole("spinbutton", { name: "Provider rate, per 1,000" }).fill("0.25");
    await expect(selfTotal(page)).toHaveText("$12.50");
    await expect(page.locator("#cost .cost-formula").first()).toContainText("× $0.25 = $12.50");
    await page.getByRole("radio", { name: "Nightmail", exact: true }).check();
    await expect(hostedTotal(page)).toHaveText("$10.00");
    // A dearer self-hosted rate than the example says so, rather than hiding it.
    await expect(page.locator("#cost .cost-say")).toContainText("About $2.50 more per month");
  });

  for (const w of [390, 1440] as const) {
    test(`does not overflow at ${w}px, even at the largest volume`, async ({ page }) => {
      await page.setViewportSize({ width: w, height: 900 });
      await page.goto("./");
      await page.locator("#cost").scrollIntoViewIfNeeded();
      await page.getByRole("spinbutton", { name: "Messages per month" }).fill("2000000");
      await expect(selfTotal(page)).toHaveText("$200.00");
      const [scroll, inner] = await page.evaluate(() => [document.documentElement.scrollWidth, window.innerWidth]);
      expect(scroll).toBeLessThanOrEqual(inner);
    });
  }
});

test("the black and white switch takes colour out of the whole page", async ({ page }) => {
  await page.goto("./");
  const sw = page.getByRole("button", { name: "Print the whole page in black and white" });
  await expect(sw).toHaveAttribute("aria-pressed", "false");
  await sw.click();
  await expect(sw).toHaveAttribute("aria-pressed", "true");
  await expect(page.locator("html")).toHaveAttribute("data-ink-only", "");
  await sw.click();
  await expect(page.locator("html")).not.toHaveAttribute("data-ink-only", "");
});

test("the switchboard follows the route you pick and never moves on its own", async ({ page }) => {
  await page.goto("./");
  const board = page.locator(".sw-wrap");
  await expect(page.getByRole("radio", { name: /^HTTPS push/ })).toBeChecked();
  await page.waitForTimeout(3000);
  await expect(page.getByRole("radio", { name: /^HTTPS push/ })).toBeChecked();
  await page.getByRole("radio", { name: /^Port 25/ }).check();
  // Scoped to the switchboard: the cost estimator has its own "Direct" option.
  await board.getByRole("radio", { name: /^Direct/ }).check();
  await expect(page.getByRole("radio", { name: /^Port 25/ })).toBeChecked();
  await expect(board.locator(".sw-events")).toContainText('{"source": "smtp"}');
  await expect(board.locator(".sw-events")).toContainText('{"provider": "direct"}');
  await expect(board.locator(".sw-say")).toContainText("Shipped in v0.5.");
});

test("the never list finishes struck through", async ({ page }) => {
  await page.goto("./");
  await page.locator(".not").scrollIntoViewIfNeeded();
  await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
  await expect
    .poll(() =>
      page.locator(".not .strike").evaluateAll((els) =>
        els.every((el) => {
          const transform = getComputedStyle(el).transform;
          return transform === "none" || new DOMMatrixReadOnly(transform).a > 0.99;
        }),
      ),
    )
    .toBe(true);
});

test.describe("without JavaScript", () => {
  test.use({ javaScriptEnabled: false });

  test("the page is prerendered and readable", async ({ page }) => {
    await page.goto("./");
    await expect(page.getByRole("heading", { level: 1 })).toHaveText(H1);
    await expect(page.locator(".ledger li code")).toHaveText(["email.queued", "email.sent", "email.delivered"]);
    await expect(page.locator(".sw-events")).toContainText('{"source": "push"}');
    await expect(page.locator(".term")).toContainText("docker compose up -d --build --wait");
    await expect(page.locator(".term .cmd").first()).toBeVisible();
    // Every chapter of the walkthrough is on the page, not only the first.
    await expect(page.locator("#walk-panel-receive")).toBeVisible();
    await expect(page.locator("#walk-panel-notify")).toBeVisible();
    await expect(page.locator("#walk-panel-send .jstep")).toHaveCount(5);
    // The estimator's default arithmetic is prerendered too.
    await expect(page.locator("#cost .cost-total").first()).toHaveText("$5.00");
    await expect(page.locator("#cost .cost-formula").first()).toContainText("50,000 / 1,000 × $0.10 = $5.00");
  });
});

test("unknown addresses get the designed 404", async ({ page }) => {
  const errors = watchErrors(page);
  await page.goto("./404.html");
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Nothing was announced here");
  await expect(page.getByRole("link", { name: "Go to the front page" })).toHaveAttribute("href", "/");
  expect(errors).toEqual([]);
});
