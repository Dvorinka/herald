import { expect, test, type Page } from "@playwright/test";

// The landing page (web/site), served from its production build at /herald/.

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

test("the black and white switch is a toggle", async ({ page }) => {
  await page.goto("./");
  const sw = page.getByRole("button", { name: "Print it in black and white" });
  await expect(sw).toHaveAttribute("aria-pressed", "false");
  await sw.click();
  await expect(sw).toHaveAttribute("aria-pressed", "true");
});

test("unknown addresses get the designed 404", async ({ page }) => {
  const errors = watchErrors(page);
  await page.goto("./404.html");
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Nothing was announced here");
  await expect(page.getByRole("link", { name: "Go to the front page" })).toHaveAttribute("href", "/herald/");
  expect(errors).toEqual([]);
});
