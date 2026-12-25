import { expect, test } from "@playwright/test";

const P = "/p/acme-billing";

test.describe("voice channel, suppression DNC, playground, pulse and advisor", () => {
  test("voice calls list, detail recording and cancel flow", async ({ page }) => {
    await page.goto(`${P}/voice?theme=light`);
    await expect(page.getByTestId("voice-calls-table")).toBeVisible();
    await expect(page.getByTestId("voice-row").first()).toBeVisible();

    await page.goto(`${P}/voice/vc_2DoneMock1234?theme=light`);
    await expect(page.getByTestId("voice-script")).toContainText("invoice");
    await expect(page.getByTestId("voice-recording")).toBeVisible();
    await expect(page.getByTestId("voice-recording-download")).toBeVisible();

    await page.goto(`${P}/voice/vc_3QueuedMock12?theme=light`);
    await page.getByTestId("voice-cancel").click();
    await page.getByTestId("voice-cancel-confirm").click();
    await expect(page.getByTestId("voice-cancel")).toHaveCount(0);
    await expect(page.getByText("Canceled").first()).toBeVisible();
  });

  test("adds an HTTP voice sender and shows its webhook URL", async ({ page }) => {
    await page.goto(`${P}/voice/senders?theme=dark`);
    await expect(page.getByTestId("voice-senders-table")).toBeVisible();
    const before = await page.getByTestId("voice-sender-row").count();
    await page.getByTestId("open-create-voice-sender").click();
    await page.getByRole("button", { name: "HTTP bridge" }).click();
    await page.getByTestId("voice-sender-name").fill("QA Bridge");
    await page.getByTestId("voice-sender-from").fill("+1 415 555 0199");
    await page.getByTestId("voice-http-endpoint").fill("https://bridge.example.test/dial");
    await page.getByTestId("voice-http-callback-secret").fill("qa-secret");
    await page.getByTestId("voice-sender-submit").click();
    await expect(page.getByTestId("voice-sender-row")).toHaveCount(before + 1);
    await expect(page.getByTestId("voice-senders-table")).toContainText("QA Bridge");
    await page.getByTestId("voice-senders-table").getByRole("button", { name: "Webhooks" }).last().click();
    await expect(page.getByTestId("voice-webhook-url")).toContainText("/feedback/voice/http/");
  });

  test("inbound call detail and voice DNC suppression with E.164 normalization", async ({ page }) => {
    await page.goto(`${P}/voice/inbound?theme=light`);
    await page.getByTestId("voice-inbound-row").first().click();
    await expect(page.getByTestId("voice-inbound-detail-dialog")).toContainText("CA_inbound_1");
    await page.keyboard.press("Escape");

    await page.goto(`${P}/suppressions?theme=light`);
    await expect(page.getByTestId("suppressions-table")).toBeVisible();
    await page.getByTestId("open-add-suppression").click();
    await page.getByRole("button", { name: "Voice DNC" }).click();
    await page.getByTestId("suppression-target").fill("+1 (415) 555-0198");
    await page.getByTestId("suppression-reason").fill("QA DNC");
    await page.getByTestId("create-suppression-submit").click();
    await expect(page.getByTestId("suppressions-table")).toContainText("+14155550198");
  });

  test("playground sends sandbox voice call, streams the event and verifies OTP", async ({ page }) => {
    await page.goto(`${P}/playground?theme=light`);
    await page.getByTestId("playground-key").fill("hk_test_qa");
    await page.getByTestId("tab-voice").click();
    await page.getByTestId("playground-voice-to").fill("+14155550132");
    await page.getByTestId("playground-voice-script").fill("QA voice test");
    await page.getByTestId("playground-submit").click();
    await expect(page.getByTestId("playground-result")).toContainText("test");
    await expect(page.getByTestId("playground-events")).toContainText("voice.test", { timeout: 10_000 });

    await page.getByTestId("tab-otp").click();
    await page.getByTestId("playground-otp-to").fill("+14155550132");
    await page.getByTestId("playground-submit").click();
    await expect(page.getByTestId("playground-otp-code")).toBeVisible();
    await page.getByTestId("playground-otp-check").click();
    await expect(page.getByTestId("playground-otp-result")).toContainText("Code accepted");
  });

  test("overview Live Ops Pulse and Sovereignty migration advisor", async ({ page }) => {
    await page.goto(`${P}/overview?theme=light`);
    await expect(page.getByTestId("live-ops-pulse")).toBeVisible();
    await expect(page.getByTestId("ops-latency")).toBeVisible();
    await page.goto(`${P}/settings?tab=sovereignty&theme=dark`);
    await expect(page.getByTestId("posture-panel")).toBeVisible();
    await expect(page.getByTestId("advisor-voice")).toBeVisible();
    await expect(page.getByTestId("observed-external-hosts")).toBeVisible();
  });
});
