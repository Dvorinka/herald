import { expect, test } from "@playwright/test";

const P = "/p/acme-billing";

test("project usage limits save and show on Costs", async ({ page }) => {
  await page.goto(`${P}/settings?tab=limits`);
  await expect(page.getByTestId("usage-limits-form")).toBeVisible();
  await page.getByTestId("limits-monthly").fill("5000");
  await page.getByTestId("limits-sms").fill("120");
  await page.getByTestId("limits-alert").fill("80");
  await page.getByTestId("limits-save").click();
  await expect(page.getByText("Usage limits saved")).toBeVisible();

  await page.reload();
  await expect(page.getByTestId("limits-monthly")).toHaveValue("5000");
  await expect(page.getByTestId("limits-sms")).toHaveValue("120");
  await expect(page.getByTestId("limits-alert")).toHaveValue("80");

  await page.goto(`${P}/costs`);
  await expect(page.getByTestId("costs-guardrails")).toContainText("Project monthly limit");
  await expect(page.getByTestId("costs-project-limit")).toContainText("5,000");
});

test("an SES inbound source can be created and its S3 bucket probed", async ({ page }) => {
  const name = `E2E SES ${Date.now().toString(36)}`;
  await page.goto(`${P}/providers?tab=inbound`);
  await page.getByTestId("open-create-inbound-source").click();
  await expect(page.getByTestId("inbound-source-dialog")).toBeVisible();
  await page.getByTestId("inbound-source-name").fill(name);
  await page.getByRole("button", { name: "SES (S3+SNS)" }).click();
  await page.getByTestId("inbound-source-aws-key").fill("AKIAEXAMPLE");
  await page.getByTestId("inbound-source-aws-secret").fill("secret");
  await page.getByTestId("inbound-source-bucket").fill("receipt-bucket");
  await page.getByTestId("create-inbound-source-submit").click();

  const tokenDialog = page.getByTestId("inbound-token-dialog");
  await expect(tokenDialog).toBeVisible();
  await expect(page.getByTestId("inbound-endpoint-url")).toContainText("/v1/inbound/ses/ins_");
  await page.getByTestId("inbound-token-done").click();

  const row = page.getByTestId("inbound-source-row").filter({ hasText: name });
  await expect(row).toContainText("SES");
  await row.getByRole("button", { name: `Test connection for ${name}` }).click();
  await expect(page.getByText("Connection succeeded")).toBeVisible();
  await expect(page.getByText(/S3 bucket "receipt-bucket"/)).toBeVisible();
});
