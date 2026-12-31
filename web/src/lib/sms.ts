import { ApiError, csrfToken, scoped } from "@/api/client";

import type { JsonValue } from "./contacts";

/**
 * SMS channel client (v1.0). The generated client in `api/client.ts` follows
 * api/openapi.yaml; the SMS backend slice lands the spec operations, so until
 * the coordinator restacks this branch onto it, this module speaks the fixed
 * contract directly with fetch, in the same error shape (`ApiError` with a
 * stable `code`, `X-Herald-CSRF` on session mutations, `Herald-Project`
 * header). When the spec gains the operations, these helpers can move onto
 * the generated client without changing any call site here.
 */

export type SmsSenderKind = "twilio" | "http" | "android" | "sns" | "vonage" | "plivo" | "telnyx";
export type SmsMessageStatus = "queued" | "scheduled" | "sending" | "sent" | "delivered" | "failed" | "suppressed" | "canceled";

/** Sender configuration: flat provider settings (endpoint, auth style, device facts). */
export type SmsConfigValue = string | number | boolean | null;
export type SmsConfig = Record<string, SmsConfigValue>;

export interface SnsMonitoring {
  sender_id: string;
  region: string;
  sms_type: string;
  monthly_spend_limit_usd: number;
  month_to_date_spend_usd: number;
  remaining_budget_usd: number;
  month_to_date_sent_parts: number;
  month_to_date_delivered_parts: number;
  delivery_rate: number;
  spend_metric_at: string | null;
  checked_at: string;
}

export interface SmsSender {
  id: string;
  kind: SmsSenderKind;
  name: string;
  enabled: boolean;
  from_number: string | null;
  credentials_set: boolean;
  config: SmsConfig;
  last_seen_at: string | null;
  /** Device facts from the last heartbeat, when the backend reports them. */
  battery_percent?: number | null;
  signal_dbm?: number | null;
  app_version?: string | null;
  created_at: string;
  updated_at: string;
  /** One-time device token: only on android create and rotate-token responses. */
  token?: string;
}

export interface SmsMessage {
  id: string;
  sender_id: string | null;
  to: string;
  body: string;
  /** MMS attachment URLs, when the message carries media. */
  media_urls?: string[];
  status: SmsMessageStatus | string;
  attempts: number;
  provider_message_id: string | null;
  last_error: string | null;
  created_at: string;
  updated_at: string;
  sent_at: string | null;
  /** Stamped when a provider delivery receipt reports the message delivered (Twilio status callback). */
  delivered_at?: string | null;
  scheduled_at?: string | null;
  template_id?: string | null;
  template_version?: number | null;
  variables?: Record<string, string>;
  broadcast_id?: string | null;
  metadata?: { [key: string]: JsonValue };
}

export interface SmsTemplate {
  id: string;
  name: string;
  version: number;
  body: string;
  variables: string[];
  created_at: string;
  updated_at: string;
}

export interface SmsTemplateVersion {
  version: number;
  body: string;
  variables: string[];
  created_at: string;
}

export interface SmsBroadcastCounts {
  total: number;
  pending: number;
  queued: number;
  suppressed: number;
  failed: number;
  canceled: number;
}

export interface SmsBroadcast {
  id: string;
  name: string;
  body: string;
  status: string;
  sender_id: string | null;
  scheduled_at: string | null;
  template_id: string | null;
  template_version: number | null;
  variables: Record<string, JsonValue>;
  counts: SmsBroadcastCounts;
  recipients?: { to: string; status: string; sms_message_id: string | null; detail: string }[];
  created_at: string;
  updated_at: string;
}

export interface SmsLookupResult {
  input: string;
  valid: boolean;
  e164: string | null;
  country_code: string | null;
  carrier: string | null;
  line_type: string | null;
  source: string;
  reason?: string;
}

export interface PhoneFormatCheck {
  e164: string;
  digits: number;
  startsPlus: boolean;
  digitsOnly: boolean;
  valid: boolean;
  reason?: string;
}

/** Mirror of the server's normalizeE164 with a live, inspectable breakdown for the lookup screen. */
export function checkPhoneFormat(raw: string): PhoneFormatCheck {
  let s = raw.trim().replace(/[\s().-]/g, "");
  if (s.startsWith("00")) s = "+" + s.slice(2);
  const startsPlus = s.startsWith("+");
  const body = startsPlus ? s.slice(1) : s;
  const digitsOnly = /^[0-9]+$/.test(body);
  const digits = body.length;
  const valid = startsPlus && digitsOnly && digits >= 8 && digits <= 15 && /^[1-9]/.test(body);
  let reason: string | undefined;
  if (!startsPlus) reason = "Start with + and the country calling code.";
  else if (!digitsOnly) reason = "Use digits only after +.";
  else if (digits < 8 || digits > 15) reason = "A phone number needs 8 to 15 digits.";
  else if (body.startsWith("0")) reason = "The country calling code cannot start with 0.";
  return {
    e164: startsPlus && digitsOnly ? `+${body}` : "",
    digits,
    startsPlus,
    digitsOnly,
    valid,
    ...(reason ? { reason } : {}),
  };
}

export interface SmsList<T> {
  data: T[];
  next_cursor?: string | null;
}

export type SmsInboundAction = "opt_out" | "opt_in" | "ignored";

export interface SmsInboundMessage {
  id: string;
  sender_id: string | null;
  from_number: string;
  to_number: string | null;
  body: string;
  /** MMS attachment URLs reported by the provider, when present. */
  media_urls?: string[];
  keyword: string | null;
  action: SmsInboundAction;
  suppression_id: string | null;
  provider_message_id: string | null;
  received_at: string;
  created_at: string;
}

export interface SmsInboundFilters {
  sender_id?: string;
  from_number?: string;
  q?: string;
  action?: string;
  cursor?: string;
  limit?: number;
}

export interface SmsMessageFilters {
  status?: string;
  sender_id?: string;
  to?: string;
  q?: string;
  cursor?: string;
  limit?: number;
}

export interface CreateSmsSenderForm {
  kind: SmsSenderKind;
  name: string;
  fromNumber: string;
  accountSid?: string;
  authToken?: string;
  endpoint?: string;
  authStyle?: string;
  username?: string;
  password?: string;
  apiKey?: string;
  region?: string;
  accessKeyId?: string;
  secretAccessKey?: string;
  sessionToken?: string;
  smsType?: string;
  maxPrice?: string;
  apiSecret?: string;
  callbackSecret?: string;
  webhookPublicKey?: string;
  minIntervalSeconds?: string;
  quietHoursStart?: string;
  quietHoursEnd?: string;
  quietHoursTimezone?: string;
}

export interface SmsConversationSummary {
  peer_number: string;
  sender_id: string | null;
  last_direction: "outbound" | "inbound";
  last_body: string;
  last_status: string | null;
  last_action: string | null;
  last_at: string;
  message_count: number;
  outbound_count: number;
  inbound_count: number;
  suppressed: boolean;
}

export interface SmsConversationItem {
  id: string;
  direction: "outbound" | "inbound";
  sender_id: string | null;
  from_number: string | null;
  to_number: string | null;
  body: string;
  media_urls: string[];
  status: string | null;
  action: string | null;
  keyword: string | null;
  provider_message_id: string | null;
  last_error: string | null;
  created_at: string;
  sent_at: string | null;
  delivered_at: string | null;
}

export interface SmsConversationDetail {
  peer_number: string;
  suppressed: boolean;
  messages: SmsConversationItem[];
}

export { measureSmsBody, type SmsSegmentStats } from "./sms-segments";

/** Provider webhook URLs for copy-paste setup on SMS senders. */
export function smsWebhookUrls(origin: string, sender: Pick<SmsSender, "id" | "kind">): { inboundUrl: string; statusUrl: string; note: string } | null {
  const base = origin.replace(/\/$/, "");
  switch (sender.kind) {
    case "twilio":
      return {
        inboundUrl: `${base}/v1/sms-gateway/twilio/${encodeURIComponent(sender.id)}`,
        statusUrl: `${base}/v1/sms-gateway/twilio/${encodeURIComponent(sender.id)}/status`,
        note: "Signed automatically with X-Twilio-Signature using your stored auth token.",
      };
    case "vonage":
      return {
        inboundUrl: `${base}/v1/sms-gateway/vonage/${encodeURIComponent(sender.id)}`,
        statusUrl: `${base}/v1/sms-gateway/vonage/${encodeURIComponent(sender.id)}/status`,
        note: "Append ?secret=<callback_secret> when you configure a callback secret.",
      };
    case "plivo":
      return {
        inboundUrl: `${base}/v1/sms-gateway/plivo/${encodeURIComponent(sender.id)}`,
        statusUrl: `${base}/v1/sms-gateway/plivo/${encodeURIComponent(sender.id)}/status`,
        note: "Signed automatically with X-Plivo-Signature-V2/V3 using your stored auth token.",
      };
    case "telnyx":
      return {
        inboundUrl: `${base}/v1/sms-gateway/telnyx/${encodeURIComponent(sender.id)}`,
        statusUrl: `${base}/v1/sms-gateway/telnyx/${encodeURIComponent(sender.id)}/status`,
        note: "Verified with Telnyx-Signature-Ed25519 when webhook_public_key is set (plus optional callback secret).",
      };
    case "http":
      return {
        inboundUrl: `${base}/v1/sms-gateway/http/${encodeURIComponent(sender.id)}`,
        statusUrl: `${base}/v1/sms-gateway/http/${encodeURIComponent(sender.id)}/status`,
        note: "Send Authorization: Bearer <callback_secret> or ?secret=<callback_secret> when configured.",
      };
    default:
      return null;
  }
}

export interface CreateSmsMessageForm {
  /** Recipient; may be omitted when inReplyTo is set (defaults from the inbound message). */
  to?: string;
  body: string;
  senderId?: string;
  /** Inbound message id this send replies to (locks recipient and sender server-side). */
  inReplyTo?: string;
  /** MMS attachment URLs (twilio/http senders only; the API refuses other kinds). */
  mediaUrls?: string[];
  /** Schedule the send for a future RFC 3339 time. */
  scheduledAt?: string;
  /** Render an SMS template instead of body. */
  templateId?: string;
  templateVersion?: number;
  variables?: Record<string, string>;
}

/** Whether a scope bundle covers one SMS action (mirrors the server rules). */
export function smsScopeAllows(scopes: readonly string[], action: "read" | "send" | "admin"): boolean {
  if (scopes.includes("admin")) return true;
  if (action === "read") return scopes.includes("read") || scopes.includes("sms:read") || scopes.includes("sms:send") || scopes.includes("sms:admin");
  if (action === "send") return scopes.includes("send") || scopes.includes("sms:send") || scopes.includes("sms:admin");
  return scopes.includes("sms:admin");
}

/** Dashboard session roles that may use an action (viewers are read-only). */
export function smsRoleAllows(role: string | undefined, action: "read" | "send" | "admin"): boolean {
  if (action === "read") return true;
  if (!role || role === "viewer") return false;
  if (action === "send") return true;
  return role === "admin" || role === "owner";
}

/** An android device is online when it heartbeat/poll within the last 5 minutes. */
export function smsDeviceOnline(sender: Pick<SmsSender, "kind" | "last_seen_at">, now = Date.now()): boolean {
  if (sender.kind !== "android" || !sender.last_seen_at) return false;
  const seen = Date.parse(sender.last_seen_at);
  return Number.isFinite(seen) && now - seen < 5 * 60_000;
}

/** Battery percent whether the backend puts it on the sender or in its config. */
export function smsBattery(sender: SmsSender): number | null {
  if (typeof sender.battery_percent === "number") return sender.battery_percent;
  const v = sender.config?.battery_percent;
  return typeof v === "number" ? v : null;
}

export function smsSignal(sender: SmsSender): number | null {
  if (typeof sender.signal_dbm === "number") return sender.signal_dbm;
  const v = sender.config?.signal_dbm;
  return typeof v === "number" ? v : null;
}

export interface CreateSmsSenderBody {
  kind: SmsSenderKind;
  name: string;
  from_number?: string;
  credentials?: Record<string, string>;
  config?: SmsConfig;
}

/** The create-sender body for one kind, credentials only when filled. */
export function createSmsSenderBody(form: CreateSmsSenderForm): CreateSmsSenderBody {
  const body: CreateSmsSenderBody = { kind: form.kind, name: form.name.trim() };
  const pacingQuiet: Record<string, string | number> = {};
  if (form.minIntervalSeconds?.trim()) pacingQuiet.min_interval_seconds = Number(form.minIntervalSeconds.trim());
  if (form.quietHoursStart?.trim()) pacingQuiet.quiet_hours_start = form.quietHoursStart.trim();
  if (form.quietHoursEnd?.trim()) pacingQuiet.quiet_hours_end = form.quietHoursEnd.trim();
  if (form.quietHoursTimezone?.trim()) pacingQuiet.quiet_hours_timezone = form.quietHoursTimezone.trim();
  if (form.kind === "android") {
    if (Object.keys(pacingQuiet).length > 0) body.config = pacingQuiet;
    return body;
  }
  if (form.fromNumber.trim()) body.from_number = form.fromNumber.trim();
  if (form.kind === "twilio") {
    const credentials: Record<string, string> = {};
    if (form.accountSid?.trim()) credentials.account_sid = form.accountSid.trim();
    if (form.authToken?.trim()) credentials.auth_token = form.authToken.trim();
    if (Object.keys(credentials).length > 0) body.credentials = credentials;
    if (Object.keys(pacingQuiet).length > 0) body.config = pacingQuiet;
    return body;
  }
  if (form.kind === "plivo") {
    const credentials: Record<string, string> = {};
    if (form.accountSid?.trim()) credentials.account_sid = form.accountSid.trim();
    if (form.authToken?.trim()) credentials.auth_token = form.authToken.trim();
    if (Object.keys(credentials).length > 0) body.credentials = credentials;
    if (Object.keys(pacingQuiet).length > 0) body.config = pacingQuiet;
    return body;
  }
  if (form.kind === "telnyx") {
    const credentials: Record<string, string> = {};
    if (form.apiKey?.trim()) credentials.api_key = form.apiKey.trim();
    if (Object.keys(credentials).length > 0) body.credentials = credentials;
    const config: SmsConfig = {};
    if (form.webhookPublicKey?.trim()) config.webhook_public_key = form.webhookPublicKey.trim();
    if (form.callbackSecret?.trim()) config.callback_secret = form.callbackSecret.trim();
    Object.assign(config, pacingQuiet);
    if (Object.keys(config).length > 0) body.config = config;
    return body;
  }
  if (form.kind === "vonage") {
    const credentials: Record<string, string> = {};
    if (form.apiKey?.trim()) credentials.api_key = form.apiKey.trim();
    if (form.apiSecret?.trim()) credentials.api_secret = form.apiSecret.trim();
    if (Object.keys(credentials).length > 0) body.credentials = credentials;
    const config: SmsConfig = {};
    Object.assign(config, pacingQuiet);
    if (form.callbackSecret?.trim()) config.callback_secret = form.callbackSecret.trim();
    if (Object.keys(config).length > 0) body.config = config;
    return body;
  }
  if (form.kind === "sns") {
    const credentials: Record<string, string> = {};
    if (form.accessKeyId?.trim()) credentials.access_key_id = form.accessKeyId.trim();
    if (form.secretAccessKey?.trim()) credentials.secret_access_key = form.secretAccessKey.trim();
    if (form.sessionToken?.trim()) credentials.session_token = form.sessionToken.trim();
    if (Object.keys(credentials).length > 0) body.credentials = credentials;
    const config: SmsConfig = {};
    if (form.region?.trim()) config.region = form.region.trim();
    if (form.smsType?.trim()) config.sms_type = form.smsType.trim();
    if (form.maxPrice?.trim()) config.max_price = form.maxPrice.trim();
    Object.assign(config, pacingQuiet);
    if (Object.keys(config).length > 0) body.config = config;
    return body;
  }
  const config: SmsConfig = {};
  if (form.endpoint?.trim()) config.endpoint = form.endpoint.trim();
  if (form.authStyle?.trim()) config.auth_style = form.authStyle.trim();
  if (form.callbackSecret?.trim()) config.callback_secret = form.callbackSecret.trim();
  Object.assign(config, pacingQuiet);
  if (Object.keys(config).length > 0) body.config = config;
  const credentials: Record<string, string> = {};
  if (form.authStyle === "basic") {
    if (form.username?.trim()) credentials.username = form.username.trim();
    if (form.password?.trim()) credentials.password = form.password;
  } else {
    const key = form.apiKey?.trim() || form.authToken?.trim();
    if (key) credentials.api_key = key;
  }
  if (Object.keys(credentials).length > 0) body.credentials = credentials;
  return body;
}

export interface CreateSmsMessageBody {
  to?: string;
  body?: string;
  sender_id?: string;
  in_reply_to?: string;
  media_urls?: string[];
  scheduled_at?: string;
  template_id?: string;
  template_version?: number;
  variables?: Record<string, string>;
}

export function createSmsMessageBody(form: CreateSmsMessageForm): CreateSmsMessageBody {
  const body: CreateSmsMessageBody = {};
  if (form.templateId) {
    body.template_id = form.templateId;
    if (form.templateVersion) body.template_version = form.templateVersion;
    if (form.variables) body.variables = form.variables;
  } else {
    body.body = form.body;
  }
  if (form.to?.trim()) body.to = form.to.trim();
  if (form.senderId) body.sender_id = form.senderId;
  if (form.inReplyTo) body.in_reply_to = form.inReplyTo;
  if (form.scheduledAt) body.scheduled_at = form.scheduledAt;
  const mediaUrls = (form.mediaUrls ?? []).map((u) => u.trim()).filter((u) => u !== "");
  if (mediaUrls.length > 0) body.media_urls = mediaUrls;
  return body;
}

export interface SmsSenderPatch {
  enabled?: boolean;
  name?: string;
  from_number?: string | null;
  config?: SmsConfig;
  credentials?: Record<string, string>;
}

async function request<T>(project: string, method: string, path: string, body?: unknown): Promise<T> {
  const headers = new Headers(scoped(project));
  if (body !== undefined) headers.set("Content-Type", "application/json");
  const csrf = csrfToken();
  if (csrf && method !== "GET") headers.set("X-Herald-CSRF", csrf);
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
    // SAFETY: a 204 carries no body; openapi-fetch represents it as undefined and void/T callers expect that.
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
    // SAFETY: only the error shape the server documents is read, and every field is optional-checked before use.
    const err = parsed && typeof parsed === "object" && "error" in parsed
      ? (parsed.error as { code?: string; message?: string; request_id?: string } | undefined)
      : undefined;
    throw new ApiError(
      response.status,
      err?.code ?? `http_${response.status}`,
      err?.message ?? response.statusText ?? "Request failed",
      err?.request_id ?? response.headers.get("x-request-id") ?? undefined,
    );
  }
  // SAFETY: parsed is the JSON body the endpoint returned; T is the caller's declared contract type for it.
  return parsed as T;
}

function listOf<T>(value: SmsList<T> | T[]): SmsList<T> {
  return Array.isArray(value) ? { data: value, next_cursor: null } : value;
}

export async function listSmsSenders(project: string): Promise<SmsList<SmsSender>> {
  return listOf(await request<SmsList<SmsSender> | SmsSender[]>(project, "GET", "/v1/sms/senders"));
}

export async function createSmsSender(project: string, form: CreateSmsSenderForm): Promise<SmsSender> {
  return request<SmsSender>(project, "POST", "/v1/sms/senders", createSmsSenderBody(form));
}

export async function updateSmsSender(project: string, id: string, patch: SmsSenderPatch): Promise<SmsSender> {
  return request<SmsSender>(project, "PATCH", `/v1/sms/senders/${encodeURIComponent(id)}`, patch);
}

export async function deleteSmsSender(project: string, id: string): Promise<void> {
  await request<void>(project, "DELETE", `/v1/sms/senders/${encodeURIComponent(id)}`);
}

export async function rotateSmsSenderToken(project: string, id: string): Promise<SmsSender> {
  return request<SmsSender>(project, "POST", `/v1/sms/senders/${encodeURIComponent(id)}/rotate-token`, {});
}

export async function testSmsSender(project: string, id: string): Promise<{ ok: boolean; detail?: string }> {
  return request<{ ok: boolean; detail?: string }>(project, "POST", `/v1/sms/senders/${encodeURIComponent(id)}/test`, {});
}

export async function getSmsSenderMonitoring(project: string, id: string): Promise<SnsMonitoring> {
  return request<SnsMonitoring>(project, "GET", `/v1/sms/senders/${encodeURIComponent(id)}/monitoring`);
}

export async function listSmsMessages(project: string, filters: SmsMessageFilters): Promise<SmsList<SmsMessage>> {
  const qs = new URLSearchParams();
  if (filters.status) qs.set("status", filters.status);
  if (filters.sender_id) qs.set("sender_id", filters.sender_id);
  if (filters.to) qs.set("to", filters.to);
  if (filters.q) qs.set("q", filters.q);
  if (filters.cursor) qs.set("cursor", filters.cursor);
  qs.set("limit", String(filters.limit ?? 50));
  return listOf(await request<SmsList<SmsMessage> | SmsMessage[]>(project, "GET", `/v1/sms/messages?${qs.toString()}`));
}

export async function getSmsMessage(project: string, id: string): Promise<SmsMessage> {
  return request<SmsMessage>(project, "GET", `/v1/sms/messages/${encodeURIComponent(id)}`);
}

export async function createSmsMessage(project: string, form: CreateSmsMessageForm): Promise<SmsMessage> {
  return request<SmsMessage>(project, "POST", "/v1/sms/messages", createSmsMessageBody(form));
}

export async function listSmsInbound(project: string, filters: SmsInboundFilters): Promise<SmsList<SmsInboundMessage>> {
  const qs = new URLSearchParams();
  if (filters.sender_id) qs.set("sender_id", filters.sender_id);
  if (filters.from_number) qs.set("from_number", filters.from_number);
  if (filters.q) qs.set("q", filters.q);
  if (filters.action) qs.set("action", filters.action);
  if (filters.cursor) qs.set("cursor", filters.cursor);
  qs.set("limit", String(filters.limit ?? 50));
  return listOf(await request<SmsList<SmsInboundMessage> | SmsInboundMessage[]>(project, "GET", `/v1/sms/inbound?${qs.toString()}`));
}

export async function getSmsInbound(project: string, id: string): Promise<SmsInboundMessage> {
  return request<SmsInboundMessage>(project, "GET", `/v1/sms/inbound/${encodeURIComponent(id)}`);
}

export async function cancelSmsMessage(project: string, id: string): Promise<SmsMessage> {
  return request<SmsMessage>(project, "POST", `/v1/sms/messages/${encodeURIComponent(id)}/cancel`, {});
}

export async function resendSmsMessage(project: string, id: string): Promise<SmsMessage> {
  return request<SmsMessage>(project, "POST", `/v1/sms/messages/${encodeURIComponent(id)}/resend`, {});
}

export async function listSmsConversations(project: string, filters: { sender_id?: string; q?: string; limit?: number }): Promise<{ data: SmsConversationSummary[] }> {
  const qs = new URLSearchParams();
  if (filters.sender_id) qs.set("sender_id", filters.sender_id);
  if (filters.q) qs.set("q", filters.q);
  if (filters.limit) qs.set("limit", String(filters.limit));
  const query = qs.toString();
  return request<{ data: SmsConversationSummary[] }>(project, "GET", `/v1/sms/conversations${query ? `?${query}` : ""}`);
}

export async function getSmsConversation(project: string, peerNumber: string, limit = 100): Promise<SmsConversationDetail> {
  return request<SmsConversationDetail>(project, "GET", `/v1/sms/conversations/${encodeURIComponent(peerNumber)}?limit=${limit}`);
}


// --- SMS phase 2: templates, broadcasts, lookup ---

export async function listSmsTemplates(project: string): Promise<{ data: SmsTemplate[] }> {
  return request<{ data: SmsTemplate[] }>(project, "GET", "/v1/sms/templates");
}

export async function createSmsTemplate(project: string, name: string, body: string): Promise<SmsTemplate> {
  return request<SmsTemplate>(project, "POST", "/v1/sms/templates", { name, body });
}

export async function updateSmsTemplate(project: string, id: string, patch: { name?: string; body?: string }): Promise<SmsTemplate> {
  return request<SmsTemplate>(project, "PATCH", `/v1/sms/templates/${encodeURIComponent(id)}`, patch);
}

export async function deleteSmsTemplate(project: string, id: string): Promise<void> {
  await request<void>(project, "DELETE", `/v1/sms/templates/${encodeURIComponent(id)}`);
}

export async function listSmsTemplateVersions(project: string, id: string): Promise<{ data: SmsTemplateVersion[] }> {
  return request<{ data: SmsTemplateVersion[] }>(project, "GET", `/v1/sms/templates/${encodeURIComponent(id)}/versions`);
}

export async function previewSmsTemplate(project: string, id: string, variables: Record<string, string>): Promise<{ body: string; version: number; chars: number }> {
  return request<{ body: string; version: number; chars: number }>(project, "POST", `/v1/sms/templates/${encodeURIComponent(id)}/preview`, { variables });
}

export async function listSmsBroadcasts(project: string): Promise<{ data: SmsBroadcast[] }> {
  return request<{ data: SmsBroadcast[] }>(project, "GET", "/v1/sms/broadcasts");
}

export async function createSmsBroadcast(project: string, body: {
  name: string;
  body?: string;
  template_id?: string;
  variables?: Record<string, string>;
  sender_id?: string;
  recipients: string[];
  scheduled_at?: string;
}): Promise<SmsBroadcast> {
  return request<SmsBroadcast>(project, "POST", "/v1/sms/broadcasts", body);
}

export async function getSmsBroadcast(project: string, id: string): Promise<SmsBroadcast> {
  return request<SmsBroadcast>(project, "GET", `/v1/sms/broadcasts/${encodeURIComponent(id)}`);
}

export async function sendSmsBroadcast(project: string, id: string): Promise<SmsBroadcast> {
  return request<SmsBroadcast>(project, "POST", `/v1/sms/broadcasts/${encodeURIComponent(id)}/send`, {});
}

export async function cancelSmsBroadcast(project: string, id: string): Promise<SmsBroadcast> {
  return request<SmsBroadcast>(project, "POST", `/v1/sms/broadcasts/${encodeURIComponent(id)}/cancel`, {});
}

export async function deleteSmsBroadcast(project: string, id: string): Promise<void> {
  await request<void>(project, "DELETE", `/v1/sms/broadcasts/${encodeURIComponent(id)}`);
}

export async function lookupSmsNumber(project: string, number: string, senderId?: string): Promise<SmsLookupResult> {
  return request<SmsLookupResult>(project, "POST", "/v1/sms/lookup", {
    number,
    ...(senderId ? { sender_id: senderId } : {}),
  });
}
