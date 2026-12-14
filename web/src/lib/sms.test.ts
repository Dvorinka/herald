import { describe, expect, it } from "vitest";

import {
  createSmsMessageBody,
  createSmsSenderBody,
  smsBattery,
  smsDeviceOnline,
  smsScopeAllows,
  smsSignal,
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
  it("builds an http sender with endpoint config and only filled credentials", () => {
    const body = createSmsSenderBody({
      kind: "http", name: "Gateway", fromNumber: "+15550000000",
      endpoint: " https://gw.example/sms ", authStyle: "bearer", authToken: "tok",
    });
    expect(body).toEqual({
      kind: "http", name: "Gateway", from_number: "+15550000000",
      config: { endpoint: "https://gw.example/sms", auth_style: "bearer" },
      credentials: { token: "tok" },
    });
  });
  it("builds an sns sender with region config and aws credentials", () => {
    expect(createSmsSenderBody({
      kind: "sns", name: "SNS", fromNumber: "INVICO",
      region: " eu-west-1 ", accessKeyId: " AKIAEXAMPLE ", secretAccessKey: "secret", smsType: "transactional",
    })).toEqual({
      kind: "sns", name: "SNS", from_number: "INVICO",
      credentials: { access_key_id: "AKIAEXAMPLE", secret_access_key: "secret" },
      config: { region: "eu-west-1", sms_type: "transactional" },
    });
  });
  it("builds a vonage sender with api credentials and an optional callback secret", () => {
    expect(createSmsSenderBody({
      kind: "vonage", name: "Vonage", fromNumber: "INVICO",
      apiKey: " vnkey ", apiSecret: "vnsecret", callbackSecret: " cbsecret ",
    })).toEqual({
      kind: "vonage", name: "Vonage", from_number: "INVICO",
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
