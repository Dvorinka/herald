import { describe, expect, it } from "vitest";

import {
  createVoiceCallBody,
  normalizeE164,
  voiceCallKind,
  voiceRoleAllows,
  voiceSenderBody,
  voiceSenderFormError,
  voiceWebhookUrls,
  type VoiceSenderForm,
} from "./voice";

describe("normalizeE164", () => {
  it("normalizes spacing, punctuation and the 00 international prefix", () => {
    expect(normalizeE164("+1 (415) 555-0132")).toBe("+14155550132");
    expect(normalizeE164("00420 777 555 010")).toBe("+420777555010");
    expect(normalizeE164("+14155550132")).toBe("+14155550132");
  });

  it("rejects non-E.164 strings", () => {
    expect(normalizeE164("4155550132")).toBeNull();
    expect(normalizeE164("+0123456789")).toBeNull();
    expect(normalizeE164("+12345")).toBeNull();
    expect(normalizeE164("alice@example.com")).toBeNull();
    expect(normalizeE164("")).toBeNull();
  });
});

describe("voice sender forms", () => {
  const validHttp: VoiceSenderForm = {
    kind: "http",
    name: "Office SIP bridge",
    from_number: "+1 415 555 0101",
    credentials: { callback_secret: "cbsec" },
    config: { endpoint: "https://bridge.example.com/dial", auth_style: "bearer" },
  };

  it("requires the expected credentials and endpoints per kind", () => {
    expect(voiceSenderFormError(validHttp)).toBeNull();
    expect(voiceSenderFormError({ ...validHttp, config: {} })).toBe("The HTTP bridge needs an endpoint URL.");
    expect(voiceSenderFormError({ ...validHttp, credentials: {} })).toBe("The HTTP bridge needs a callback_secret so callbacks are verified.");
    expect(voiceSenderFormError({ kind: "twilio", name: "Twilio", from_number: "+14155550100", credentials: {} })).toBe("Twilio needs account_sid and auth_token.");
    expect(voiceSenderFormError({ kind: "telnyx", name: "Telnyx", from_number: "+14155550100", credentials: { api_key: "k", connection_id: "c" } })).toBe("Telnyx needs a webhook public_key or callback_secret.");
    expect(voiceSenderFormError({ kind: "plivo", name: "Plivo", from_number: "+14155550100", credentials: { auth_id: "a" } })).toBe("Plivo needs auth_id and auth_token.");
  });

  it("skips credential requirements when editing and keeps only non-empty fields", () => {
    expect(voiceSenderFormError({ ...validHttp, credentials: {} }, true)).toBeNull();
    const body = voiceSenderBody(validHttp);
    expect(body).toMatchObject({
      kind: "http",
      name: "Office SIP bridge",
      from_number: "+14155550101",
      credentials: { callback_secret: "cbsec" },
      config: { endpoint: "https://bridge.example.com/dial", auth_style: "bearer" },
    });
    const update = voiceSenderBody({ ...validHttp, enabled: false }, { forUpdate: true });
    expect(update).not.toHaveProperty("kind");
    expect(update.enabled).toBe(false);
  });

  it("builds webhook URLs and explains the signature scheme per kind", () => {
    expect(voiceWebhookUrls("https://herald.example/", { id: "vcs_1", kind: "http" })).toMatchObject({
      feedbackUrl: "https://herald.example/feedback/voice/http/vcs_1",
    });
    expect(voiceWebhookUrls("https://herald.example", { id: "vcs_2", kind: "twilio" }).note).toContain("X-Twilio-Signature");
    expect(voiceWebhookUrls("https://herald.example", { id: "vcs_3", kind: "plivo" }).note).toContain("Plivo V3");
  });
});

describe("voice call bodies", () => {
  it("builds a TTS or audio request and normalizes the destination", () => {
    expect(createVoiceCallBody({ to: "+1 415 555 0132", tts_text: "Hello", record: true, tts_language: "en-US" })).toEqual({
      to: "+14155550132",
      tts_text: "Hello",
      tts_language: "en-US",
      record: true,
    });
    expect(createVoiceCallBody({ to: "+14155550132", audio_url: "https://files.example.com/a.mp3" })).toEqual({
      to: "+14155550132",
      audio_url: "https://files.example.com/a.mp3",
    });
    expect(() => createVoiceCallBody({ to: "+14155550132" })).toThrow();
    expect(() => createVoiceCallBody({ to: "bad", tts_text: "Hi" })).toThrow();
    expect(voiceCallKind({ tts_text: null, audio_url: null })).toBe("TTS");
    expect(voiceCallKind({ tts_text: null, audio_url: "https://example.com/a.mp3" })).toBe("Audio");
  });

  it("limits roles the same way as other channel screens", () => {
    expect(voiceRoleAllows("owner", "admin")).toBe(true);
    expect(voiceRoleAllows("admin", "send")).toBe(true);
    expect(voiceRoleAllows("developer", "send")).toBe(true);
    expect(voiceRoleAllows("developer", "admin")).toBe(false);
    expect(voiceRoleAllows("viewer", "read")).toBe(false);
    expect(voiceRoleAllows(undefined, "read")).toBe(false);
  });
});
