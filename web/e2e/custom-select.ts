import { expect, type Locator, type Page } from "@playwright/test";

async function optionBy(page: Page, selector: string): Promise<Locator> {
  const option = page.locator(`[role="option"]${selector}`);
  await expect(option).toBeVisible();
  return option;
}

export async function chooseByValue(page: Page, trigger: Locator, value: string): Promise<void> {
  await trigger.click();
  const option = await optionBy(page, `[data-value=${JSON.stringify(value)}]`);
  await option.click();
}

export async function chooseByText(page: Page, trigger: Locator, text: string): Promise<void> {
  await trigger.click();
  const option = page.getByRole("option", { name: text, exact: true });
  await expect(option).toBeVisible();
  await option.click();
}
