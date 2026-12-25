import type { Route, S } from "../shared.ts";
import { addEmail, iso, newId, type MockVoiceCall, type ProjectStore } from "../data.ts";
import { HttpError, field, isObj, page, readJson, storeFor, suppressedFor } from "../shared.ts";
import { normalizeE164 } from "../voice.ts";

type VerificationEventType = "verification.created" | "verification.verified" | "verification.failed" | "verification.expired" | "verification.canceled";

function addVerificationEvent(s: ProjectStore, type: VerificationEventType, id: string, detail: string) {
  // SAFETY: verification.* events are emitted by the API; they join the generated EventType enum with the v1.8 schema update.
  const eventType = type as S["Event"]["type"];
  const evs = s.events.get(id) ?? [];
  evs.push({
    id: newId("ev_"),
    type: eventType,
    subject_type: "verification",
    subject_id: id,
    created_at: iso(Date.now()),
    detail,
    response: null,
    actor_api_key_id: null,
    actor_api_key_name: null,
    actor_user_id: null,
    actor_user_name: null,
  });
  s.events.set(id, evs);
}

export const routes: Route[] = [
  ["GET", /^\/v1\/verifications$/, (_m, req, url) => {
    const s = storeFor(req);
    const auth = req.headers.authorization;
    const mode: S["Mode"] = typeof auth === "string" && auth.startsWith("Bearer hk_test_") ? "test" : "live";
    const statusFilter = url.searchParams.get("status") ?? "";
    const channelFilter = url.searchParams.get("channel") ?? "";
    const toFilter = (url.searchParams.get("to") ?? "").trim();
    const list = s.verifications
      .filter((v) => v.mode === mode)
      .filter((v) => !statusFilter || v.status === statusFilter)
      .filter((v) => !channelFilter || v.channel === channelFilter)
      .filter((v) => !toFilter || v.to === (channelFilter === "email" ? toFilter.toLowerCase() : toFilter))
      .map(({ secretCode: _sc, test_code: _tc, ...rest }) => rest);
    return [200, page(list, url)];
  }],
  ["GET", /^\/v1\/verifications\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const auth = req.headers.authorization;
    const mode: S["Mode"] = typeof auth === "string" && auth.startsWith("Bearer hk_test_") ? "test" : "live";
    const found = s.verifications.find((v) => v.id === id && v.mode === mode);
    if (!found) throw new HttpError(404, "not_found", "There is no verification with that id in this project.");
    const { secretCode: _sc, test_code: _tc, ...rest } = found;
    return [200, rest];
  }],
  ["POST", /^\/v1\/verifications$/, async (_m, req) => {
    const s = storeFor(req);
    const auth = req.headers.authorization;
    const mode: S["Mode"] = typeof auth === "string" && auth.startsWith("Bearer hk_test_") ? "test" : "live";
    const body = await readJson(req);
    if (!isObj(body)) throw new HttpError(400, "invalid_json", "The request body is not valid verification JSON.");
    const channel = String(field(body, "channel") ?? "").toLowerCase();
    if (channel !== "email" && channel !== "sms" && channel !== "voice") {
      throw new HttpError(400, "invalid_request", "channel must be email, sms or voice.");
    }
    const rawTo = String(field(body, "to") ?? "").trim();
    if (!rawTo) throw new HttpError(400, "invalid_request", "to is required.");
    let to = rawTo.toLowerCase();
    if (channel !== "email") {
      const normalized = normalizeE164(rawTo);
      if (!normalized) throw new HttpError(400, "invalid_request", "to must be an E.164 number like +14155550132.");
      to = normalized;
    }
    const recent = s.verifications.filter(
      (v) => v.mode === mode && v.channel === channel && v.to === to && Date.parse(v.created_at) >= Date.now() - 10 * 60_000,
    );
    if (recent.length >= 5) {
      throw new HttpError(429, "verification_rate_limited", "Too many active verification codes for that destination. Wait before requesting another.");
    }
    if (suppressedFor(s, channel, to)) {
      throw new HttpError(422, "recipient_suppressed", "That destination is suppressed for this channel.");
    }
    const codeLength = Number(field(body, "code_length") ?? 6);
    const ttlSeconds = Number(field(body, "ttl_seconds") ?? 600);
    const maxAttempts = Number(field(body, "max_attempts") ?? 5);
    const code = Array.from({ length: Math.min(8, Math.max(4, codeLength)) }, () => Math.floor(Math.random() * 10)).join("");
    let messageId: string | null = null;
    if (channel === "email") {
      const from = String(field(body, "from") ?? "").trim();
      if (!from) throw new HttpError(400, "invalid_request", "from is required for email verifications.");
      const brand = String(field(body, "brand_name") ?? "Herald").trim() || "Herald";
      const em = addEmail(s, {
        from,
        to: [to],
        subject: String(field(body, "subject") ?? `Your ${brand} verification code`),
        text: `Your ${brand} verification code is ${code}.`,
      }, mode);
      messageId = em.id;
    } else if (channel === "voice") {
      const senderId = String(field(body, "sender_id") ?? "").trim();
      const sender = senderId ? s.voiceSenders.find((x) => x.id === senderId) : s.voiceSenders.find((x) => x.enabled);
      if (senderId && !sender) throw new HttpError(404, "voice_sender_not_found", "No such voice sender in this project.");
      if (mode === "live" && !sender) throw new HttpError(400, "no_voice_sender", "This project has no enabled voice sender; create one at POST /v1/voice/senders first.");
      if (mode === "live" && sender && !sender.enabled) throw new HttpError(400, "invalid_request", "That voice sender is disabled.");
      const brand = String(field(body, "brand_name") ?? "Herald").trim() || "Herald";
      const spaced = code.split("").join(", ");
      const now = Date.now();
      const call: MockVoiceCall = {
        id: newId("vc_"), mode, sender_id: sender?.id ?? null, to, from: sender?.from_number ?? "",
        tts_text: `Your ${brand} verification code is ${spaced}. Repeated: ${spaced}.`, tts_voice: null, tts_language: "en-US",
        audio_url: null, record: false, status: mode === "test" ? "test" : "queued", attempts: 0, scheduled_at: null,
        provider_call_id: null, duration_seconds: null, recording_url: null, last_error: null, started_at: null,
        answered_at: null, ended_at: null, metadata: { purpose: "verification" }, created_at: iso(now), updated_at: iso(now),
      };
      s.voiceCalls.unshift(call);
      // SAFETY: voice.test/voice.queued are emitted by the API; voice.test joins the generated enum with v1.8.
      const voiceEventType = (mode === "test" ? "voice.test" : "voice.queued") as S["Event"]["type"];
      s.events.set(call.id, [{
        id: newId("ev_"),
        type: voiceEventType,
        subject_type: "voice_call",
        subject_id: call.id,
        created_at: iso(now),
        detail: mode === "test" ? "Accepted with a test-mode key; recorded in the sandbox and never dialed" : "Accepted by the API",
        response: null,
        actor_api_key_id: null,
        actor_api_key_name: null,
        actor_user_id: null,
        actor_user_name: null,
      }]);
      messageId = call.id;
    }
    const now = Date.now();
    const record: S["Verification"] & { secretCode: string } = {
      id: newId("ver_"),
      mode,
      channel,
      to,
      status: "pending",
      attempts: 0,
      max_attempts: Math.min(10, Math.max(1, maxAttempts)),
      message_id: messageId,
      metadata: {},
      expires_at: new Date(now + Math.min(3600, Math.max(60, ttlSeconds)) * 1000).toISOString(),
      verified_at: null,
      created_at: new Date(now).toISOString(),
      secretCode: code,
      ...(mode === "test" ? { test_code: code } : {}),
    };
    s.verifications.unshift(record);
    addVerificationEvent(s, "verification.created", record.id, `Verification code created for ${record.to} over ${record.channel}`);
    const { secretCode: _sc, ...pub } = record;
    return [201, pub];
  }],
  ["POST", /^\/v1\/verifications\/([\w-]+)\/check$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const auth = req.headers.authorization;
    const mode: S["Mode"] = typeof auth === "string" && auth.startsWith("Bearer hk_test_") ? "test" : "live";
    const found = s.verifications.find((v) => v.id === id && v.mode === mode);
    if (!found) throw new HttpError(404, "not_found", "There is no verification with that id in this project.");
    const body = await readJson(req);
    const code = isObj(body) ? String(field(body, "code") ?? "").trim() : "";
    if (code.length < 4 || code.length > 12) throw new HttpError(400, "invalid_request", "code must be between 4 and 12 characters.");
    const prior = found.status;
    let valid = false;
    if (found.status === "pending") {
      if (Date.now() >= Date.parse(found.expires_at)) {
        found.status = "expired";
      } else if (code === found.secretCode) {
        found.status = "verified";
        found.verified_at = new Date().toISOString();
        valid = true;
      } else {
        found.attempts += 1;
        if (found.attempts >= found.max_attempts) found.status = "failed";
      }
    }
    if (prior === "pending" && found.status !== "pending") {
      if (found.status === "verified") addVerificationEvent(s, "verification.verified", found.id, "Verification code matched");
      else if (found.status === "failed") addVerificationEvent(s, "verification.failed", found.id, "Verification code rejected");
      else if (found.status === "expired") addVerificationEvent(s, "verification.expired", found.id, "Verification code expired");
    }
    const out: S["CheckVerificationResult"] = {
      id: found.id,
      status: found.status,
      valid,
      attempts: found.attempts,
      max_attempts: found.max_attempts,
      remaining_attempts: found.status === "pending" ? Math.max(0, found.max_attempts - found.attempts) : 0,
      verified_at: found.verified_at,
    };
    return [200, out];
  }],
  ["POST", /^\/v1\/verifications\/([\w-]+)\/cancel$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const auth = req.headers.authorization;
    const mode: S["Mode"] = typeof auth === "string" && auth.startsWith("Bearer hk_test_") ? "test" : "live";
    const found = s.verifications.find((v) => v.id === id && v.mode === mode);
    if (!found) throw new HttpError(404, "not_found", "There is no verification with that id in this project.");
    if (found.status !== "pending") throw new HttpError(409, "verification_not_pending", "Only pending verifications can be canceled.");
    found.status = "canceled";
    addVerificationEvent(s, "verification.canceled", found.id, "Verification canceled");
    const { secretCode: _sc, test_code: _tc, ...rest } = found;
    return [200, rest];
  }],
];
