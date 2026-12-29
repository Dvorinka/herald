// @vitest-environment node
import { describe, expect, it } from "vitest";

import {
  checkPhoneFormat,
  createSmsMessageBody,
  createSmsSenderBody,
  measureSmsBody,
  smsBattery,
  smsDeviceOnline,
  smsScopeAllows,
  smsSignal,
  smsWebhookUrls,
  type SmsSender,
} from "./sms";

const sender = (over: Partial<SmsSender> = {}): SmsSender => ({
  id: "smss_1",
  kind: "android",
  name: "Phone",
  enabled: true,
  from_number: null,
  credentials_set: true,
  config: {},
  last_seen_at: "2026-12-13T10:00:00Z",
  created_at: "2026-12-13T09:00:00Z",
  updated_at: "2026-12-13T10:00:00Z",
  ...over,
});

describe("smsScopeAllows", () => {
  it("maps legacy bundles and the granular sms scopes", () => {
    expect(smsScopeAllows(["admin"], "admin")).toBe(true);
    expect(smsScopeAllows(["send"], "send")).toBe(true);
    expect(smsScopeAllows(["read"], "send")).toBe(false);
    expect(smsScopeAllows(["sms:send"], "send")).toBe(true);
    expect(smsScopeAllows(["sms:send"], "admin")).toBe(false);
    expect(smsScopeAllows(["sms:admin"], "send")).toBe(true);
    expect(smsScopeAllows(["sms:read"], "read")).toBe(true);
  });
});

describe("smsDeviceOnline", () => {
  it("is online only for android devices seen in the last five minutes", () => {
    const now = Date.parse("2026-12-13T10:03:00Z");
    expect(smsDeviceOnline(sender(), now)).toBe(true);
    expect(smsDeviceOnline(sender(), Date.parse("2026-12-13T10:10:00Z"))).toBe(false);
    expect(smsDeviceOnline(sender({ kind: "twilio" }), now)).toBe(false);
    expect(smsDeviceOnline(sender({ last_seen_at: null }), now)).toBe(false);
  });
});

describe("device facts", () => {
  it("reads battery and signal from the sender or its config", () => {
    expect(smsBattery(sender({ battery_percent: 72 }))).toBe(72);
    expect(smsBattery(sender({ config: { battery_percent: 41 } }))).toBe(41);
    expect(smsBattery(sender())).toBeNull();
    expect(smsSignal(sender({ config: { signal_dbm: -83 } }))).toBe(-83);
    expect(smsSignal(sender())).toBeNull();
  });
});

describe("create bodies", () => {
  it("builds a twilio sender with credentials", () => {
    expect(createSmsSenderBody({
      kind: "twilio", name: " Twilio ", fromNumber: " +15551234567 ",
      accountSid: " AC123 ", authToken: "secret",
    })).toEqual({
      kind: "twilio", name: "Twilio", from_number: "+15551234567",
      credentials: { account_sid: "AC123", auth_token: "secret" },
    });
  });
  it("builds an http sender with endpoint config and credentials.api_key for bearer auth", () => {
    const body = createSmsSenderBody({
      kind: "http", name: "Gateway", fromNumber: "+15550000000",
      endpoint: " https://gw.example/sms ", authStyle: "bearer", apiKey: "tok", callbackSecret: "cb",
    });
    expect(body).toEqual({
      kind: "http", name: "Gateway", from_number: "+15550000000",
      config: { endpoint: "https://gw.example/sms", auth_style: "bearer", callback_secret: "cb" },
      credentials: { api_key: "tok" },
    });
    const fallback = createSmsSenderBody({
      kind: "http", name: "Gateway", fromNumber: "+15550000000",
      endpoint: "https://gw.example/sms", authStyle: "bearer", authToken: "tok2",
    });
    expect(fallback.credentials).toEqual({ api_key: "tok2" });
  });
  it("builds a telnyx sender with api key and optional webhook settings", () => {
    expect(createSmsSenderBody({
      kind: "telnyx", name: "Telnyx", fromNumber: "+15550003333",
      apiKey: " KEY_1 ", webhookPublicKey: " pub_b64 ", callbackSecret: " sec ",
    })).toEqual({
      kind: "telnyx", name: "Telnyx", from_number: "+15550003333",
      credentials: { api_key: "KEY_1" },
      config: { webhook_public_key: "pub_b64", callback_secret: "sec" },
    });
  });
  it("builds an sns sender with region config and aws credentials", () => {
    expect(createSmsSenderBody({
      kind: "sns", name: "SNS", fromNumber: "ACME",
      region: " eu-west-1 ", accessKeyId: " AKIAEXAMPLE ", secretAccessKey: "secret", smsType: "transactional",
    })).toEqual({
      kind: "sns", name: "SNS", from_number: "ACME",
      credentials: { access_key_id: "AKIAEXAMPLE", secret_access_key: "secret" },
      config: { region: "eu-west-1", sms_type: "transactional" },
    });
  });
  it("builds a vonage sender with api credentials and an optional callback secret", () => {
    expect(createSmsSenderBody({
      kind: "vonage", name: "Vonage", fromNumber: "ACME",
      apiKey: " vnkey ", apiSecret: "vnsecret", callbackSecret: " cbsecret ",
    })).toEqual({
      kind: "vonage", name: "Vonage", from_number: "ACME",
      credentials: { api_key: "vnkey", api_secret: "vnsecret" },
      config: { callback_secret: "cbsecret" },
    });
    expect(createSmsSenderBody({
      kind: "vonage", name: "Vonage", fromNumber: "+420777123456",
      apiKey: "vnkey", apiSecret: "vnsecret",
    })).toEqual({
      kind: "vonage", name: "Vonage", from_number: "+420777123456",
      credentials: { api_key: "vnkey", api_secret: "vnsecret" },
    });
  });
  it("builds an android sender with a name alone", () => {
    expect(createSmsSenderBody({ kind: "android", name: "Pixel", fromNumber: "+1555" }))
      .toEqual({ kind: "android", name: "Pixel" });
  });
  it("builds a message body with an optional sender", () => {
    expect(createSmsMessageBody({ to: " +15551234567 ", body: "hi" })).toEqual({ to: "+15551234567", body: "hi" });
    expect(createSmsMessageBody({ to: "+1", body: "hi", senderId: "smss_1" }))
      .toEqual({ to: "+1", body: "hi", sender_id: "smss_1" });
  });
  it("builds a reply body that defaults recipient and sender from the inbound message", () => {
    expect(createSmsMessageBody({ body: "thanks!", inReplyTo: "smsin_1" }))
      .toEqual({ body: "thanks!", in_reply_to: "smsin_1" });
    expect(createSmsMessageBody({ to: "+15551234567", body: "thanks!", senderId: "smss_1", inReplyTo: "smsin_1" }))
      .toEqual({ to: "+15551234567", body: "thanks!", sender_id: "smss_1", in_reply_to: "smsin_1" });
  });
  it("builds an MMS body with trimmed media urls only when present", () => {
    expect(createSmsMessageBody({ to: "+1", body: "pics", mediaUrls: [" https://example.com/a.jpg ", ""] }))
      .toEqual({ to: "+1", body: "pics", media_urls: ["https://example.com/a.jpg"] });
    expect(createSmsMessageBody({ to: "+1", body: "plain" })).toEqual({ to: "+1", body: "plain" });
  });
});

describe("measureSmsBody", () => {
  it("measures GSM-7 single and multipart messages", () => {
    expect(measureSmsBody("")).toMatchObject({ encoding: "GSM-7", chars: 0, units: 0, segments: 0, perSegment: 160, remaining: 160, overLimit: false });
    expect(measureSmsBody("Hello world")).toMatchObject({ encoding: "GSM-7", units: 11, segments: 1, perSegment: 160, remaining: 149 });
    expect(measureSmsBody("a".repeat(160))).toMatchObject({ encoding: "GSM-7", units: 160, segments: 1, remaining: 0 });
    expect(measureSmsBody("a".repeat(161))).toMatchObject({ encoding: "GSM-7", units: 161, segments: 2, perSegment: 153 });
    expect(measureSmsBody("Price: 10€")).toMatchObject({ encoding: "GSM-7", chars: 10, units: 11, segments: 1 });
  });
  it("switches to UCS-2 for non-GSM characters like Czech diacritics", () => {
    expect(measureSmsBody("Dobrý den")).toMatchObject({ encoding: "UCS-2", units: 9, segments: 1, perSegment: 70 });
    expect(measureSmsBody("ž".repeat(71))).toMatchObject({ encoding: "UCS-2", units: 71, segments: 2, perSegment: 67 });
    expect(measureSmsBody("a".repeat(1601)).overLimit).toBe(true);
  });
});

describe("smsWebhookUrls", () => {
  it("returns inbound and status urls for webhook-capable kinds and null for android", () => {
    expect(smsWebhookUrls("https://mail.example.com/", { id: "smsnd_1", kind: "telnyx" })).toEqual({
      inboundUrl: "https://mail.example.com/v1/sms-gateway/telnyx/smsnd_1",
      statusUrl: "https://mail.example.com/v1/sms-gateway/telnyx/smsnd_1/status",
      note: expect.stringContaining("Ed25519"),
    });
    expect(smsWebhookUrls("https://mail.example.com", { id: "smsnd_2", kind: "android" })).toBeNull();
  });
});

describe("checkPhoneFormat", () => {
  it("normalizes separators and leading 00 like the server", () => {
    expect(checkPhoneFormat("+420 778 701 838")).toMatchObject({ valid: true, e164: "+420778701838", digits: 12, startsPlus: true, digitsOnly: true });
    expect(checkPhoneFormat("00420 777 000 111")).toMatchObject({ valid: true, e164: "+420777000111" });
    expect(checkPhoneFormat("+1 (415) 555-0132")).toMatchObject({ valid: true, e164: "+14155550132" });
  });

  it("explains invalid input", () => {
    expect(checkPhoneFormat("420778701838")).toMatchObject({ valid: false, startsPlus: false });
    expect(checkPhoneFormat("+420 7787O1838")).toMatchObject({ valid: false, digitsOnly: false });
    expect(checkPhoneFormat("+1234567")).toMatchObject({ valid: false, reason: expect.stringContaining("8 to 15") });
    expect(checkPhoneFormat("+0123456789")).toMatchObject({ valid: false, reason: expect.stringContaining("cannot start with 0") });
  });
});
