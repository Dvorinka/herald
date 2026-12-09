import { expect, test, type Page } from "@playwright/test";

// The landing page (web/site), served from its production build at /.

function watchErrors(page: Page) {
  const errors: string[] = [];
  page.on("console", (m) => {
    if (m.type() === "error") errors.push(m.text());
  });
  page.on("pageerror", (e) => errors.push(String(e)));
  return errors;
}

for (const [w, h] of [[1440, 900], [390, 844]] as const) {
  for (const theme of ["light", "dark"] as const) {
    test.describe(`${w}px ${theme}`, () => {
      test.use({ viewport: { width: w, height: h }, colorScheme: theme });

      test("landing renders without errors or sideways scroll", async ({ page }) => {
        const errors = watchErrors(page);
        await page.goto(`./?theme=${theme}`);
        await expect(page.getByRole("heading", { level: 1 })).toHaveText("Every step of your mail, announced.");
        await expect(page.locator("html")).toHaveAttribute("data-theme", theme);
        // Every section, so lazy images and in-view animations get their turn.
        for (const id of ["how", "dashboard", "run"]) await page.locator(`#${id}`).scrollIntoViewIfNeeded();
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

test("the dashboard tabs swap the screenshot", async ({ page }) => {
  await page.goto("./");
  const panel = page.getByRole("tabpanel");
  await page.getByRole("tab", { name: "Webhooks" }).click();
  await expect(page.getByRole("tab", { name: "Webhooks" })).toHaveAttribute("aria-selected", "true");
  // The old screen fades out while the new one fades in; wait for the swap to finish.
  await expect(panel.getByRole("img", { name: /webhooks screen/ })).toBeVisible();
  await expect(panel.getByRole("img", { name: /overview screen/ })).toHaveCount(0);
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

test("the switchboard follows the route you pick", async ({ page }) => {
  await page.goto("./");
  const board = page.locator(".sw-wrap");
  await page.getByRole("radio", { name: /^Port 25/ }).check();
  await page.getByRole("radio", { name: /^Direct/ }).check();
  await expect(page.getByRole("radio", { name: /^Port 25/ })).toBeChecked();
  await expect(board.locator(".sw-events")).toContainText('{"source": "smtp"}');
  await expect(board.locator(".sw-events")).toContainText('{"provider": "direct"}');
  await expect(board.locator(".sw-say")).toContainText("This pair arrives in v0.5.");
});

test("pressing the trumpet announces the next event", async ({ page }) => {
  await page.goto("./");
  const first = page.locator(".ledger li code").first();
  const before = await first.textContent();
  await page.getByRole("button", { name: "Sound the call" }).click();
  await expect(first).not.toHaveText(before ?? "");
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
    await expect(page.getByRole("heading", { level: 1 })).toHaveText("Every step of your mail, announced.");
    await expect(page.locator(".sw-events")).toContainText('{"source": "push"}');
    await expect(page.locator(".term")).toContainText("docker compose up -d --build --wait");
    await expect(page.locator(".term .cmd").first()).toBeVisible();
  });
});

test("unknown addresses get the designed 404", async ({ page }) => {
  const errors = watchErrors(page);
  await page.goto("./404.html");
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Nothing was announced here");
  await expect(page.getByRole("link", { name: "Go to the front page" })).toHaveAttribute("href", "/");
  expect(errors).toEqual([]);
});
