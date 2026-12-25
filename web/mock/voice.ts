// Dev-only programmable Voice mock routes (/v1/voice/*), split out of
// plugin.ts so the route module can grow independently. All fixtures live in
// data.ts; state is in-memory per project store until the dev server restarts.
import type { IncomingMessage } from "node:http";

import type { MockVoiceCall, ProjectStore } from "./data.ts";

import type { components } from "../src/api/schema";

type S = components["schemas"];

export type VoiceRouteResult = [number, unknown, string?, Record<string, string | string[]>?];

export type VoiceRoute = [
  method: string,
  pattern: RegExp,
  handler: (m: string[], req: IncomingMessage, url: URL) => Promise<VoiceRouteResult> | VoiceRouteResult,
];

export interface VoiceDeps {
  storeFor(req: IncomingMessage): ProjectStore;
  readJson(req: IncomingMessage): Promise<unknown>;
  HttpError: new (status: number, code: string, message: string) => Error;
  newId(prefix: string): string;
  iso(t: number): string;
  page<T extends { id: string }>(items: T[], url: URL): { data: T[]; next_cursor: string | null };
}

const isObj = (v: unknown): v is object => typeof v === "object" && v !== null;
const field = (v: object, k: string): unknown => (k in v ? Reflect.get(v, k) : undefined);

export function normalizeE164(raw: string): string | null {
  let s = raw.trim().replace(/[\s\t\-().]/g, "");
  if (s.startsWith("00")) s = `+${s.slice(2)}`;
  return /^\+[1-9][0-9]{6,14}$/.test(s) ? s : null;
}

function modeOf(req: IncomingMessage): "live" | "test" {
  const auth = req.headers.authorization;
  return typeof auth === "string" && auth.startsWith("Bearer hk_test_") ? "test" : "live";
}

function faceValue(v: unknown): v is string | number | boolean | null {
  return v === null || typeof v === "string" || typeof v === "number" || typeof v === "boolean";
}

function configMap(v: unknown, HttpError: VoiceDeps["HttpError"]): S["VoiceSenderConfig"] {
  if (v === undefined || v === null) return {};
  if (!isObj(v) || Array.isArray(v)) throw new HttpError(400, "invalid_request", "config must be a JSON object.");
  const out: S["VoiceSenderConfig"] = {};
  for (const [key, value] of Object.entries(v)) {
    if (!faceValue(value)) throw new HttpError(400, "invalid_request", "config values must be strings, numbers, booleans or null.");
    if (key === "base_url" || key === "endpoint" || key === "answer_url") {
      if (typeof value === "string" && value.trim() !== "") out[key] = value.trim();
    } else if (key === "auth_style") {
      if (value === "bearer" || value === "basic" || value === "none") out.auth_style = value;
    }
  }
  return out;
}

function credentialsMap(v: unknown, HttpError: VoiceDeps["HttpError"]): NonNullable<S["CreateVoiceSenderRequest"]["credentials"]> {
  if (v === undefined || v === null) return {};
  if (!isObj(v) || Array.isArray(v)) throw new HttpError(400, "invalid_request", "credentials must be a JSON object.");
  const out: NonNullable<S["CreateVoiceSenderRequest"]["credentials"]> = {};
  for (const key of ["account_sid", "auth_token", "api_key", "auth_id", "connection_id", "public_key", "username", "password", "callback_secret"] as const) {
    const value = field(v, key);
    if (typeof value === "string" && value.trim() !== "") out[key] = value.trim();
  }
  return out;
}

function senderView(sender: S["VoiceSender"]): S["VoiceSender"] {
  return { ...sender, config: { ...sender.config } };
}

function validateSenderCredentials(
  kind: S["VoiceSenderKind"],
  creds: NonNullable<S["CreateVoiceSenderRequest"]["credentials"]>,
  config: S["VoiceSenderConfig"],
  HttpError: VoiceDeps["HttpError"],
) {
  if (kind === "twilio" && (!creds.account_sid || !creds.auth_token)) {
    throw new HttpError(400, "invalid_request", "Twilio voice needs account_sid and auth_token.");
  }
  if (kind === "telnyx" && (!creds.api_key || !creds.connection_id)) {
    throw new HttpError(400, "invalid_request", "Telnyx voice needs api_key and connection_id.");
  }
  if (kind === "telnyx" && !creds.public_key && !creds.callback_secret) {
    throw new HttpError(400, "invalid_request", "Telnyx voice needs a webhook public_key or callback_secret.");
  }
  if (kind === "plivo" && (!creds.auth_id || !creds.auth_token)) {
    throw new HttpError(400, "invalid_request", "Plivo voice needs auth_id and auth_token.");
  }
  if (kind === "http") {
    if (!config.endpoint) throw new HttpError(400, "invalid_request", "HTTP voice bridge needs config.endpoint.");
    if (!creds.callback_secret) {
      throw new HttpError(400, "invalid_request", "HTTP voice bridge needs credentials.callback_secret so callbacks are authenticated.");
    }
  }
}

function makeEvent(deps: VoiceDeps, type: string, subjectType: string, subjectId: string, detail: string): S["Event"] {
  // SAFETY: callers only emit named voice events; voice.test joins the generated enum with the v1.8 schema.
  const eventType = type as S["Event"]["type"];
  // SAFETY: callers only pass voice_call, voice_sender or voice_inbound subject types.
  const eventSubject = subjectType as S["Event"]["subject_type"];
  return {
    id: deps.newId("ev_"),
    type: eventType,
    subject_type: eventSubject,
    subject_id: subjectId,
    created_at: deps.iso(Date.now()),
    detail,
    response: null,
    actor_api_key_id: null,
    actor_api_key_name: null,
    actor_user_id: null,
    actor_user_name: null,
  };
}

function appendEvent(s: ProjectStore, ev: S["Event"]) {
  const list = s.events.get(ev.subject_id) ?? [];
  list.push(ev);
  s.events.set(ev.subject_id, list);
}

export function createVoiceRoutes(deps: VoiceDeps): VoiceRoute[] {
  const { HttpError } = deps;

  function visibleCall(s: ProjectStore, id: string, mode: "live" | "test"): MockVoiceCall {
    const call = s.voiceCalls.find((c) => c.id === id && (c.mode ?? "live") === mode);
    if (!call) throw new HttpError(404, "not_found", "There is no voice call with that id in this project.");
    return call;
  }

  return [
    ["GET", /^\/v1\/voice\/senders$/, (_m, req) => {
      const s = deps.storeFor(req);
      return [200, { data: s.voiceSenders.map(senderView) }];
    }],
    ["POST", /^\/v1\/voice\/senders$/, async (_m, req) => {
      const s = deps.storeFor(req);
      const body = await deps.readJson(req);
      if (!isObj(body)) throw new HttpError(400, "invalid_json", "The request body is not valid voice sender JSON.");
      const kind = String(field(body, "kind") ?? "").toLowerCase();
      if (kind !== "twilio" && kind !== "telnyx" && kind !== "plivo" && kind !== "http") {
        throw new HttpError(400, "invalid_request", "kind must be twilio, telnyx, plivo or http.");
      }
      const name = String(field(body, "name") ?? "").trim();
      if (name === "" || [...name].length > 120) throw new HttpError(400, "invalid_request", "name must be 1 to 120 characters.");
      const from = normalizeE164(String(field(body, "from_number") ?? ""));
      if (!from) throw new HttpError(400, "invalid_request", "from_number must be a valid E.164 number.");
      const enabled = field(body, "enabled");
      if (enabled !== undefined && typeof enabled !== "boolean") throw new HttpError(400, "invalid_request", "enabled must be a boolean.");
      const creds = credentialsMap(field(body, "credentials"), HttpError);
      const config = configMap(field(body, "config"), HttpError);
      validateSenderCredentials(kind, creds, config, HttpError);
      const now = deps.iso(Date.now());
      const sender: S["VoiceSender"] = {
        id: deps.newId("vcs_"),
        kind,
        name,
        enabled: enabled ?? true,
        from_number: from,
        credentials_set: Object.keys(creds).length > 0,
        config,
        created_at: now,
        updated_at: now,
      };
      s.voiceSenders.unshift(sender);
      appendEvent(s, makeEvent(deps, "voice_sender.created", "voice_sender", sender.id, `Voice sender ${name} created`));
      return [201, senderView(sender)];
    }],
    ["GET", /^\/v1\/voice\/senders\/([\w-]+)$/, ([, id = ""], req) => {
      const s = deps.storeFor(req);
      const sender = s.voiceSenders.find((x) => x.id === id);
      if (!sender) throw new HttpError(404, "not_found", "There is no voice sender with that id in this project.");
      return [200, senderView(sender)];
    }],
    ["PATCH", /^\/v1\/voice\/senders\/([\w-]+)$/, async ([, id = ""], req) => {
      const s = deps.storeFor(req);
      const cur = s.voiceSenders.find((x) => x.id === id);
      if (!cur) throw new HttpError(404, "not_found", "There is no voice sender with that id in this project.");
      const body = await deps.readJson(req);
      if (!isObj(body)) throw new HttpError(400, "invalid_json", "The request body is not valid voice sender JSON.");
      const next: S["VoiceSender"] = { ...cur, config: { ...cur.config } };
      const name = field(body, "name");
      if (name !== undefined) {
        if (typeof name !== "string" || name.trim() === "" || [...name.trim()].length > 120) throw new HttpError(400, "invalid_request", "name must be 1 to 120 characters.");
        next.name = name.trim();
      }
      const enabled = field(body, "enabled");
      if (enabled !== undefined) {
        if (typeof enabled !== "boolean") throw new HttpError(400, "invalid_request", "enabled must be a boolean.");
        next.enabled = enabled;
      }
      const fromRaw = field(body, "from_number");
      if (fromRaw !== undefined) {
        if (typeof fromRaw !== "string") throw new HttpError(400, "invalid_request", "from_number must be a string.");
        const from = normalizeE164(fromRaw);
        if (!from) throw new HttpError(400, "invalid_request", "from_number must be a valid E.164 number.");
        next.from_number = from;
      }
      if ("config" in body && field(body, "config") !== undefined) {
        next.config = configMap(field(body, "config"), HttpError);
      }
      const credsRaw = field(body, "credentials");
      if (credsRaw !== undefined && credsRaw !== null) {
        const creds = credentialsMap(credsRaw, HttpError);
        if (Object.keys(creds).length > 0) next.credentials_set = true;
        if (!cur.credentials_set) validateSenderCredentials(next.kind, creds, next.config, HttpError);
      }
      next.updated_at = deps.iso(Date.now());
      Object.assign(cur, next);
      appendEvent(s, makeEvent(deps, "voice_sender.updated", "voice_sender", cur.id, `Voice sender ${cur.name} updated`));
      return [200, senderView(cur)];
    }],
    ["DELETE", /^\/v1\/voice\/senders\/([\w-]+)$/, ([, id = ""], req) => {
      const s = deps.storeFor(req);
      const idx = s.voiceSenders.findIndex((x) => x.id === id);
      if (idx < 0) throw new HttpError(404, "not_found", "There is no voice sender with that id in this project.");
      const [removed] = s.voiceSenders.splice(idx, 1);
      for (const call of s.voiceCalls) {
        if (call.sender_id === id) call.sender_id = null;
      }
      for (const call of s.voiceInbound) {
        if (call.sender_id === id) call.sender_id = null;
      }
      appendEvent(s, makeEvent(deps, "voice_sender.deleted", "voice_sender", id, `Voice sender ${removed?.name ?? id} deleted`));
      return [204, null];
    }],
    ["POST", /^\/v1\/voice\/calls$/, async (_m, req) => {
      const s = deps.storeFor(req);
      const mode = modeOf(req);
      const body = await deps.readJson(req);
      if (!isObj(body)) throw new HttpError(400, "invalid_json", "The request body is not valid voice call JSON.");
      const toRaw = field(body, "to");
      const to = typeof toRaw === "string" ? normalizeE164(toRaw) : null;
      if (!to) throw new HttpError(400, "invalid_request", "to must be a valid E.164 number.");
      const ttsText = typeof field(body, "tts_text") === "string" ? String(field(body, "tts_text")).trim() : "";
      const audioRaw = typeof field(body, "audio_url") === "string" ? String(field(body, "audio_url")).trim() : "";
      if (ttsText === "" && audioRaw === "") throw new HttpError(400, "invalid_request", "Provide either tts_text or audio_url.");
      if ([...ttsText].length > 4000) throw new HttpError(400, "invalid_request", "tts_text must be at most 4000 characters.");
      if (audioRaw !== "") {
        try {
          const u = new URL(audioRaw);
          if (u.protocol !== "http:" && u.protocol !== "https:") throw new Error("scheme");
        } catch {
          throw new HttpError(400, "invalid_url", "audio_url rejected by egress policy: only http and https URLs are accepted.");
        }
      }
      const bodyMeta = field(body, "metadata");
      if (bodyMeta !== undefined && bodyMeta !== null && (!isObj(bodyMeta) || Array.isArray(bodyMeta))) {
        throw new HttpError(400, "invalid_request", "metadata must be a JSON object.");
      }
      const record = field(body, "record") === true;
      const scheduledRaw = field(body, "scheduled_at");
      let scheduledAt: string | null = null;
      if (scheduledRaw !== undefined && scheduledRaw !== null) {
        if (typeof scheduledRaw !== "string" || Number.isNaN(Date.parse(scheduledRaw))) throw new HttpError(400, "invalid_request", "scheduled_at must be an RFC 3339 timestamp.");
        scheduledAt = new Date(scheduledRaw).toISOString();
      }
      const senderIdRaw = typeof field(body, "sender_id") === "string" ? String(field(body, "sender_id")).trim() : "";
      let sender: S["VoiceSender"] | undefined;
      if (senderIdRaw !== "") {
        sender = s.voiceSenders.find((x) => x.id === senderIdRaw);
        if (!sender) throw new HttpError(404, "voice_sender_not_found", "No such voice sender in this project.");
        if (mode === "live" && !sender.enabled) throw new HttpError(400, "invalid_request", "That voice sender is disabled.");
      } else if (mode === "live") {
        sender = s.voiceSenders.find((x) => x.enabled);
        if (!sender) throw new HttpError(400, "no_voice_sender", "This project has no enabled voice sender; create one at POST /v1/voice/senders first.");
      }
      let from = sender?.from_number ?? "";
      const fromRaw = field(body, "from");
      if (fromRaw !== undefined && fromRaw !== null && fromRaw !== "") {
        if (typeof fromRaw !== "string") throw new HttpError(400, "invalid_request", "from must be an E.164 number.");
        const normalized = normalizeE164(fromRaw);
        if (!normalized) throw new HttpError(400, "invalid_request", "from must be a valid E.164 number.");
        from = normalized;
      }
      const ttsVoice = typeof field(body, "tts_voice") === "string" ? String(field(body, "tts_voice")).trim() : "";
      const ttsLanguage = typeof field(body, "tts_language") === "string" ? String(field(body, "tts_language")).trim() : "";
      const metaObj = isObj(bodyMeta) && !Array.isArray(bodyMeta) ? { ...bodyMeta } : {};
      const idemHeader = req.headers["idempotency-key"];
      const idemBody = typeof field(body, "idempotency_key") === "string" ? String(field(body, "idempotency_key")).trim() : "";
      const idemKey = (typeof idemHeader === "string" ? idemHeader.trim() : "") || idemBody;
      if (idemKey.length > 255) throw new HttpError(400, "invalid_request", "Idempotency-Key may be at most 255 characters.");
      const hash = JSON.stringify({
        sender_id: sender?.id ?? null,
        to,
        from,
        tts_text: ttsText || null,
        tts_voice: ttsVoice || null,
        tts_language: ttsLanguage || null,
        audio_url: audioRaw || null,
        record,
        scheduled_at: scheduledAt,
        metadata: metaObj,
      });
      if (idemKey !== "") {
        const existing = s.voiceIdempotency.get(idemKey);
        if (existing) {
          if (existing.hash !== hash) throw new HttpError(409, "idempotency_conflict", "That Idempotency-Key was already used with a different call payload.");
          const prior = s.voiceCalls.find((c) => c.id === existing.callId);
          if (prior) return [200, prior];
        }
      }
      const suppressed = s.suppressions.some((sup) => sup.type === "voice" && sup.address && normalizeE164(sup.address) === to);
      const now = Date.now();
      const scheduledFuture = scheduledAt !== null && Date.parse(scheduledAt) > now;
      let status: MockVoiceCall["status"];
      if (suppressed) status = "suppressed";
      else if (mode === "test") status = "test";
      else if (scheduledFuture) status = "scheduled";
      else status = "queued";
      const call: MockVoiceCall = {
        id: deps.newId("vc_"),
        mode,
        sender_id: sender?.id ?? null,
        to,
        from,
        tts_text: ttsText || null,
        tts_voice: ttsVoice || null,
        tts_language: ttsLanguage || null,
        audio_url: audioRaw || null,
        record,
        status,
        attempts: 0,
        scheduled_at: scheduledAt,
        provider_call_id: null,
        duration_seconds: null,
        recording_url: null,
        last_error: null,
        started_at: null,
        answered_at: null,
        ended_at: null,
        metadata: metaObj,
        created_at: deps.iso(now),
        updated_at: deps.iso(now),
      };
      s.voiceCalls.unshift(call);
      if (idemKey !== "") s.voiceIdempotency.set(idemKey, { hash, callId: call.id });
      const evType = mode === "test" ? "voice.test" : `voice.${status}`;
      const detail =
        mode === "test"
          ? "Accepted with a test-mode key; recorded in the sandbox and never dialed"
          : suppressed
            ? "Not dialed: the number is on the voice DNC list"
            : status === "scheduled"
              ? "Scheduled by the API"
              : "Accepted by the API";
      appendEvent(s, makeEvent(deps, evType, "voice_call", call.id, detail));
      return [201, call];
    }],
    ["GET", /^\/v1\/voice\/calls$/, (_m, req, url) => {
      const s = deps.storeFor(req);
      const mode = modeOf(req);
      const status = (url.searchParams.get("status") ?? "").trim();
      const senderId = (url.searchParams.get("sender_id") ?? "").trim();
      const to = (url.searchParams.get("to") ?? "").trim();
      const list = s.voiceCalls
        .filter((c) => (c.mode ?? "live") === mode)
        .filter((c) => !status || c.status === status)
        .filter((c) => !senderId || c.sender_id === senderId)
        .filter((c) => !to || c.to === to)
        .toSorted((a, b) => b.created_at.localeCompare(a.created_at) || b.id.localeCompare(a.id));
      return [200, deps.page(list, url)];
    }],
    ["GET", /^\/v1\/voice\/calls\/([\w-]+)$/, ([, id = ""], req) => {
      const s = deps.storeFor(req);
      return [200, visibleCall(s, id, modeOf(req))];
    }],
    ["POST", /^\/v1\/voice\/calls\/([\w-]+)\/cancel$/, ([, id = ""], req) => {
      const s = deps.storeFor(req);
      const call = visibleCall(s, id, modeOf(req));
      if (call.status !== "queued" && call.status !== "scheduled") {
        throw new HttpError(409, "voice_call_not_cancelable", "Only queued or scheduled voice calls can be canceled.");
      }
      call.status = "canceled";
      call.updated_at = deps.iso(Date.now());
      appendEvent(s, makeEvent(deps, "voice.canceled", "voice_call", call.id, "Canceled before dial"));
      return [200, call];
    }],
    ["GET", /^\/v1\/voice\/calls\/([\w-]+)\/recording$/, ([, id = ""], req) => {
      const s = deps.storeFor(req);
      const call = visibleCall(s, id, modeOf(req));
      if (!call.recording_url) throw new HttpError(404, "recording_not_found", "This voice call has no recording.");
      return [
        200,
        "ID3mock-voice-recording-audio-bytes",
        "audio/mpeg",
        {
          "X-Content-Type-Options": "nosniff",
          "Content-Disposition": `inline; filename="call-${call.id}.mp3"`,
        },
      ];
    }],
    ["GET", /^\/v1\/voice\/inbound$/, (_m, req, url) => {
      const s = deps.storeFor(req);
      const senderId = (url.searchParams.get("sender_id") ?? "").trim();
      const fromNumber = (url.searchParams.get("from_number") ?? "").trim();
      const list = s.voiceInbound
        .filter((c) => !senderId || c.sender_id === senderId)
        .filter((c) => !fromNumber || c.from_number === fromNumber)
        .toSorted((a, b) => b.created_at.localeCompare(a.created_at) || b.id.localeCompare(a.id));
      return [200, deps.page(list, url)];
    }],
    ["GET", /^\/v1\/voice\/inbound\/([\w-]+)$/, ([, id = ""], req) => {
      const s = deps.storeFor(req);
      const call = s.voiceInbound.find((x) => x.id === id);
      if (!call) throw new HttpError(404, "not_found", "There is no inbound voice call with that id in this project.");
      return [200, call];
    }],
  ];
}
