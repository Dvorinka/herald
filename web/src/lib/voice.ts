import { ApiError, csrfToken, scoped, type Schemas } from "@/api/client";

import type { ContactProperties } from "./contacts";

/**
 * Programmable voice client (v1.7). Handwritten fetch helpers in the same
 * shape as lib/sms.ts and lib/push.ts: the generated client carries the
 * spec types, these helpers add the project header, CSRF on mutations and
 * the typed voice response shapes.
 */

export type VoiceSenderKind = "twilio" | "telnyx" | "plivo" | "http";
export type VoiceCallStatus =
  | "queued"
  | "scheduled"
  | "dialing"
  | "ringing"
  | "in_progress"
  | "completed"
  | "busy"
  | "no_answer"
  | "failed"
  | "suppressed"
  | "canceled"
  | "test";

export type VoiceSenderConfig = {
  base_url?: string;
  endpoint?: string;
  auth_style?: "bearer" | "basic" | "none";
  answer_url?: string;
};

export interface VoiceSender {
  id: string;
  kind: VoiceSenderKind;
  name: string;
  enabled: boolean;
  from_number: string;
  credentials_set: boolean;
  config: VoiceSenderConfig;
  created_at: string;
  updated_at: string;
}

export interface VoiceCall {
  id: string;
  mode?: "live" | "test";
  sender_id: string | null;
  to: string;
  from: string;
  tts_text?: string | null;
  tts_voice?: string | null;
  tts_language?: string | null;
  audio_url?: string | null;
  record: boolean;
  status: VoiceCallStatus;
  attempts: number;
  scheduled_at?: string | null;
  provider_call_id?: string | null;
  duration_seconds?: number | null;
  recording_url?: string | null;
  has_recording?: boolean;
  last_error?: string | null;
  started_at?: string | null;
  answered_at?: string | null;
  ended_at?: string | null;
  metadata?: ContactProperties;
  created_at: string;
  updated_at: string;
}

export interface VoiceInboundCall {
  id: string;
  sender_id: string | null;
  from_number: string;
  to_number: string;
  provider_call_id?: string | null;
  status: string;
  duration_seconds?: number | null;
  recording_url?: string | null;
  digits?: string | null;
  raw_payload: ContactProperties;
  created_at: string;
}

export interface VoiceList<T> {
  data: T[];
  next_cursor?: string | null;
}

export interface VoiceCallFilters {
  status?: string;
  sender_id?: string;
  to?: string;
  mode?: "live" | "test";
  cursor?: string;
  limit?: number;
}

export interface VoiceInboundFilters {
  sender_id?: string;
  from_number?: string;
  cursor?: string;
  limit?: number;
}

export interface VoiceSenderForm {
  kind: VoiceSenderKind;
  name: string;
  from_number: string;
  enabled?: boolean;
  credentials?: {
    account_sid?: string;
    auth_token?: string;
    api_key?: string;
    auth_id?: string;
    connection_id?: string;
    public_key?: string;
    username?: string;
    password?: string;
    callback_secret?: string;
  };
  config?: VoiceSenderConfig;
}

export type VoiceSenderCredentialsInput = NonNullable<VoiceSenderForm["credentials"]>;

export interface VoiceSenderPayload {
  kind?: VoiceSenderKind;
  name?: string;
  from_number?: string;
  enabled?: boolean;
  credentials?: VoiceSenderCredentialsInput;
  config?: VoiceSenderConfig;
}

export interface CreateVoiceCallForm {
  to: string;
  from?: string;
  sender_id?: string;
  tts_text?: string;
  tts_voice?: string;
  tts_language?: string;
  audio_url?: string;
  record?: boolean;
  scheduled_at?: string;
  metadata?: ContactProperties;
}

export const VOICE_SENDER_KINDS: { value: VoiceSenderKind; label: string; hint: string }[] = [
  { value: "twilio", label: "Twilio", hint: "Programmable Voice with inline TwiML or audio playback." },
  { value: "telnyx", label: "Telnyx", hint: "Call Control API; webhooks verify Ed25519 or callback secret." },
  { value: "plivo", label: "Plivo", hint: "Voice API; V3 HMAC webhook signatures." },
  { value: "http", label: "HTTP bridge", hint: "Your own SIP/Asterisk/FreeSWITCH bridge over HTTP (deploy/voice-bridge)." },
];

/** E.164 normalization mirroring internal/api/sms.go normalizeE164. */
export function normalizeE164(raw: string): string | null {
  let s = raw.trim().replace(/[\s\t\-().]/g, "");
  if (s.startsWith("00")) s = `+${s.slice(2)}`;
  return /^\+[1-9][0-9]{6,14}$/.test(s) ? s : null;
}

export function isVoiceSenderKind(v: string): v is VoiceSenderKind {
  return v === "twilio" || v === "telnyx" || v === "plivo" || v === "http";
}

/** Whether a role may place calls (developers and up; viewers are read-only). */
export function voiceRoleAllows(role: string | undefined, action: "read" | "send" | "admin"): boolean {
  if (!role) return false;
  if (role === "owner" || role === "admin") return true;
  if (action === "admin") return false;
  return role === "developer";
}

export interface VoiceWebhookUrls {
  feedbackUrl: string;
  note: string;
}

/** Copyable webhook URLs for one voice sender on this origin. */
export function voiceWebhookUrls(origin: string, sender: Pick<VoiceSender, "id" | "kind">): VoiceWebhookUrls {
  const base = origin.replace(/\/$/, "");
  return {
    feedbackUrl: `${base}/feedback/voice/${encodeURIComponent(sender.kind)}/${encodeURIComponent(sender.id)}`,
    note:
      sender.kind === "twilio"
        ? "Twilio signs callbacks with X-Twilio-Signature (HMAC-SHA1 with the Auth token)."
        : sender.kind === "telnyx"
          ? "Telnyx callbacks verify with the Ed25519 public key or the callback secret."
          : sender.kind === "plivo"
            ? "Plivo V3 callbacks verify with the Auth token HMAC and nonce header."
            : "The HTTP bridge signs callbacks with HMAC-SHA256 in X-Herald-Signature (sha256=...).",
  };
}

/** Per-kind credential fields the API expects, for the sender form. */
export function voiceSenderBody(form: VoiceSenderForm, opts: { forUpdate?: boolean } = {}): VoiceSenderPayload {
  const name = form.name.trim();
  const from = normalizeE164(form.from_number);
  const body: VoiceSenderPayload = {
    name,
    from_number: from ?? form.from_number.trim(),
    ...(form.enabled !== undefined ? { enabled: form.enabled } : {}),
  };
  if (!opts.forUpdate) {
    body.kind = form.kind;
  }
  const c = form.credentials ?? {};
  const credentials: VoiceSenderCredentialsInput = {};
  for (const key of ["account_sid", "auth_token", "api_key", "auth_id", "connection_id", "public_key", "username", "password", "callback_secret"] as const) {
    const v = c[key];
    if (typeof v === "string" && v.trim() !== "") credentials[key] = v.trim();
  }
  if (Object.keys(credentials).length > 0) body.credentials = credentials;
  const config: VoiceSenderConfig = {};
  const raw = form.config ?? {};
  for (const key of ["base_url", "endpoint", "answer_url"] as const) {
    const v = raw[key];
    if (typeof v === "string" && v.trim() !== "") config[key] = v.trim();
  }
  if (raw.auth_style) config.auth_style = raw.auth_style;
  if (Object.keys(config).length > 0) body.config = config;
  return body;
}

/** Client-side validation message for a sender form, or null. */
export function voiceSenderFormError(form: VoiceSenderForm, forUpdate = false): string | null {
  if (form.name.trim() === "" || [...form.name.trim()].length > 120) return "name must be 1 to 120 characters.";
  if (normalizeE164(form.from_number) === null) return "from_number must be a valid E.164 number like +14155550132.";
  if (forUpdate) return null;
  const c = form.credentials ?? {};
  switch (form.kind) {
    case "twilio":
      if (!c.account_sid?.trim() || !c.auth_token?.trim()) return "Twilio needs account_sid and auth_token.";
      break;
    case "telnyx":
      if (!c.api_key?.trim() || !c.connection_id?.trim()) return "Telnyx needs api_key and connection_id.";
      if (!c.public_key?.trim() && !c.callback_secret?.trim()) return "Telnyx needs a webhook public_key or callback_secret.";
      break;
    case "plivo":
      if (!c.auth_id?.trim() || !c.auth_token?.trim()) return "Plivo needs auth_id and auth_token.";
      break;
    case "http":
      if (!form.config?.endpoint?.trim()) return "The HTTP bridge needs an endpoint URL.";
      if (!c.callback_secret?.trim()) return "The HTTP bridge needs a callback_secret so callbacks are verified.";
      break;
  }
  return null;
}

export function createVoiceCallBody(form: CreateVoiceCallForm): CreateVoiceCallRequest {
  const to = normalizeE164(form.to);
  if (!to) throw new Error("to must be a valid E.164 number like +14155550132.");
  const audio = form.audio_url?.trim() ?? "";
  const tts = form.tts_text?.trim() ?? "";
  if (audio === "" && tts === "") throw new Error("Provide TTS text or an audio URL.");
  const body: CreateVoiceCallRequest = { to };
  if (form.sender_id?.trim()) body.sender_id = form.sender_id.trim();
  if (form.from?.trim()) body.from = normalizeE164(form.from) ?? form.from.trim();
  if (tts !== "") body.tts_text = tts;
  if (form.tts_voice?.trim()) body.tts_voice = form.tts_voice.trim();
  if (form.tts_language?.trim()) body.tts_language = form.tts_language.trim();
  if (audio !== "") body.audio_url = audio;
  if (form.record) body.record = true;
  if (form.scheduled_at) body.scheduled_at = new Date(form.scheduled_at).toISOString();
  if (form.metadata && Object.keys(form.metadata).length > 0) {
    // SAFETY: the API schema types metadata as a free-form object; the form already carries JSON values.
    body.metadata = form.metadata as Schemas["CreateVoiceCallRequest"]["metadata"];
  }
  return body;
}

export type CreateVoiceCallRequest = Schemas["CreateVoiceCallRequest"] & { mode?: "live" | "test" };

export interface VoiceCallPage {
  data: VoiceCall[];
  next_cursor: string | null;
}

interface RequestError {
  code?: string;
  message?: string;
  request_id?: string;
}

function readErrorEnvelope(body: unknown): RequestError {
  if (typeof body !== "object" || body === null || !("error" in body)) return {};
  const raw = body.error;
  if (typeof raw !== "object" || raw === null) return {};
  const code = Reflect.get(raw, "code");
  const message = Reflect.get(raw, "message");
  const requestId = Reflect.get(raw, "request_id");
  return {
    ...(typeof code === "string" ? { code } : {}),
    ...(typeof message === "string" ? { message } : {}),
    ...(typeof requestId === "string" ? { request_id: requestId } : {}),
  };
}

async function request<T>(project: string, method: string, path: string, body?: object, extraHeaders?: Record<string, string>): Promise<T> {
  const headers = new Headers(scoped(project));
  if (body !== undefined) headers.set("Content-Type", "application/json");
  const csrf = csrfToken();
  if (csrf && method !== "GET") headers.set("X-Herald-CSRF", csrf);
  for (const [k, v] of Object.entries(extraHeaders ?? {})) headers.set(k, v);
  let response: Response;
  try {
    response = await fetch(path, {
      method,
      headers,
      credentials: "include",
      ...(body !== undefined ? { body: JSON.stringify(body) } : {}),
    });
  } catch (e) {
    throw new ApiError(0, "network_error", e instanceof Error ? e.message : "The request did not reach herald.");
  }
  if (response.status === 204) {
    // SAFETY: 204 responses have no body; every 204 caller in this module declares void.
    return undefined as T;
  }
  const text = await response.text();
  let parsed: unknown = undefined;
  try {
    parsed = text ? JSON.parse(text) : undefined;
  } catch {
    parsed = undefined;
  }
  if (!response.ok) {
    const err = readErrorEnvelope(parsed);
    throw new ApiError(
      response.status,
      err.code ?? `http_${response.status}`,
      err.message ?? response.statusText ?? "Request failed",
      err.request_id ?? response.headers.get("x-request-id") ?? undefined,
    );
  }
  // SAFETY: successful response JSON is the contract T declared by the caller for this endpoint.
  return parsed as T;
}

function queryString(params: Record<string, string | number | undefined>): string {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) {
    if (v !== undefined && v !== "") q.set(k, String(v));
  }
  const s = q.toString();
  return s ? `?${s}` : "";
}

export function listVoiceSenders(project: string) {
  return request<VoiceList<VoiceSender>>(project, "GET", "/v1/voice/senders");
}

export function createVoiceSender(project: string, body: VoiceSenderPayload) {
  return request<VoiceSender>(project, "POST", "/v1/voice/senders", body);
}

export function updateVoiceSender(project: string, id: string, body: VoiceSenderPayload) {
  return request<VoiceSender>(project, "PATCH", `/v1/voice/senders/${encodeURIComponent(id)}`, body);
}

export function deleteVoiceSender(project: string, id: string) {
  return request<void>(project, "DELETE", `/v1/voice/senders/${encodeURIComponent(id)}`);
}

export function listVoiceCalls(project: string, filters: VoiceCallFilters = {}) {
  return request<VoiceCallPage>(
    project,
    "GET",
    `/v1/voice/calls${queryString({
      status: filters.status,
      sender_id: filters.sender_id,
      to: filters.to,
      mode: filters.mode,
      cursor: filters.cursor,
      limit: filters.limit ?? 50,
    })}`,
  );
}

export function createVoiceCall(project: string, body: CreateVoiceCallRequest, idempotencyKey?: string) {
  return request<VoiceCall>(project, "POST", "/v1/voice/calls", body, idempotencyKey ? { "Idempotency-Key": idempotencyKey } : undefined);
}

export function getVoiceCall(project: string, id: string) {
  return request<VoiceCall>(project, "GET", `/v1/voice/calls/${encodeURIComponent(id)}`);
}

export function cancelVoiceCall(project: string, id: string) {
  return request<VoiceCall>(project, "POST", `/v1/voice/calls/${encodeURIComponent(id)}/cancel`, {});
}

export function listVoiceInbound(project: string, filters: VoiceInboundFilters = {}) {
  return request<VoiceList<VoiceInboundCall>>(
    project,
    "GET",
    `/v1/voice/inbound${queryString({
      sender_id: filters.sender_id,
      from_number: filters.from_number,
      cursor: filters.cursor,
      limit: filters.limit ?? 50,
    })}`,
  );
}

export function getVoiceInbound(project: string, id: string) {
  return request<VoiceInboundCall>(project, "GET", `/v1/voice/inbound/${encodeURIComponent(id)}`);
}

/** Fetch a call recording as a Blob using the session (audio elements cannot send Herald-Project). */
export async function fetchVoiceRecording(project: string, id: string): Promise<Blob> {
  const response = await fetch(`/v1/voice/calls/${encodeURIComponent(id)}/recording`, {
    headers: scoped(project),
    credentials: "include",
  });
  if (!response.ok) {
    let code = `http_${response.status}`;
    let message = response.statusText || "Could not load the recording.";
    let requestId = response.headers.get("x-request-id") ?? undefined;
    try {
      const body: unknown = await response.json();
      const err = readErrorEnvelope(body);
      code = err.code ?? code;
      message = err.message ?? message;
      requestId = err.request_id ?? requestId;
    } catch {
      // not JSON: keep the status fallback
    }
    throw new ApiError(response.status, code, message, requestId);
  }
  return response.blob();
}

/** One-line summary of how a call will speak (TTS or audio URL). */
export function voiceCallKind(call: Pick<VoiceCall, "tts_text" | "audio_url">): "TTS" | "Audio" {
  return call.audio_url ? "Audio" : "TTS";
}
