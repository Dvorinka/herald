import { ApiError, csrfToken, scoped, type Schemas } from "@/api/client";

/**
 * Push notifications client (v1.0). Handwritten fetch helpers in the same
 * shape as lib/sms.ts: the generated client carries the spec types, these
 * helpers add the project header, CSRF on mutations and the browser
 * subscribe flow.
 */

export type PushSubscriptionStatus = "active" | "gone";
export type PushMessageStatus = "queued" | "sending" | "sent" | "failed" | "canceled";

export interface PushSubscription {
  id: string;
  endpoint: string;
  /** Bound FCM/APNs sender id; null/absent for WebPush subscriptions. */
  sender_id?: string | null;
  user_agent?: string | null;
  status: PushSubscriptionStatus | string;
  last_used_at?: string | null;
  expires_at?: string | null;
  created_at: string;
  updated_at: string;
}

export type PushSenderKind = "fcm" | "apns" | "ntfy" | "gotify";

/** Typed view of a push sender's config_json (fcm reads project_id; apns reads the rest). */
export type PushSenderConfig = {
  project_id?: string;
  team_id?: string;
  key_id?: string;
  bundle_id?: string;
  production?: boolean;
  server_url?: string;
  topic?: string;
};

export interface PushSender {
  id: string;
  kind: PushSenderKind | string;
  name: string;
  enabled: boolean;
  config: PushSenderConfig;
  credentials_set: boolean;
  created_at: string;
  updated_at: string;
}

export interface PushMessage {
  id: string;
  subscription_id: string | null;
  sender_id?: string | null;
  title: string;
  body: string;
  url?: string | null;
  status: PushMessageStatus | string;
  attempts: number;
  next_attempt_at?: string | null;
  provider_message_id?: string | null;
  last_error?: string | null;
  sent_at?: string | null;
  created_at: string;
  updated_at: string;
}

export interface PushList<T> {
  data: T[];
  next_cursor?: string | null;
}

/** Whether a scope bundle covers one push action (mirrors the server rules: legacy bundles never imply push:*). */
export function pushScopeAllows(scopes: readonly string[], action: "read" | "send" | "write"): boolean {
  if (scopes.includes("admin")) return true;
  if (action === "read") return scopes.includes("push:read");
  if (action === "send") return scopes.includes("push:send");
  return scopes.includes("push:write");
}

/** Dashboard session roles that may use an action (viewers are read-only elsewhere; push reads need developer+ like SMS). */
export function pushRoleAllows(role: string | undefined, _action: "read" | "send" | "write"): boolean {
  if (!role || role === "viewer") return false;
  return true;
}

/** Host part of a push endpoint URL, for display (the full endpoint is a long opaque URL). */
export function endpointHost(endpoint: string): string {
  try {
    return new URL(endpoint).host;
  } catch {
    return endpoint;
  }
}

/** base64url string (VAPID public key) to bytes for PushManager.subscribe. */
export function urlBase64ToUint8Array(base64String: string): Uint8Array {
  const padding = "=".repeat((4 - (base64String.length % 4)) % 4);
  const base64 = (base64String + padding).replace(/-/g, "+").replace(/_/g, "/");
  const rawData = atob(base64);
  const outputArray = new Uint8Array(rawData.length);
  for (let i = 0; i < rawData.length; i++) outputArray[i] = rawData.charCodeAt(i);
  return outputArray;
}

export interface BrowserPushSubscriptionJSON {
  endpoint: string;
  keys: { p256dh: string; auth: string };
}

/** The POST /v1/push/subscriptions body for one browser subscription. */
export function subscriptionBody(sub: BrowserPushSubscriptionJSON, userAgent?: string): Schemas["CreatePushSubscriptionRequest"] {
  return {
    endpoint: sub.endpoint,
    keys: { p256dh: sub.keys.p256dh, auth: sub.keys.auth },
    ...(userAgent ? { user_agent: userAgent } : {}),
  };
}

export interface CreatePushMessageForm {
  subscriptionId: string;
  senderId?: string;
  title: string;
  body: string;
  url?: string;
}

export function createPushMessageBody(form: CreatePushMessageForm): Schemas["SendPushRequest"] {
  const body: Schemas["SendPushRequest"] = {
    subscription_id: form.subscriptionId,
    title: form.title.trim(),
    body: form.body,
  };
  if (form.senderId?.trim()) body.sender_id = form.senderId.trim();
  if (form.url?.trim()) body.url = form.url.trim();
  return body;
}

/** Display badge for a subscription's delivery path. */
export function senderKindLabel(sub: Pick<PushSubscription, "sender_id">, senders: readonly PushSender[]): string {
  if (!sub.sender_id) return "WebPush";
  const found = senders.find((s) => s.id === sub.sender_id);
  return found ? found.kind.toUpperCase() : sub.sender_id;
}

export interface CreatePushSenderForm {
  name: string;
  kind: PushSenderKind;
  enabled?: boolean;
  /** fcm: {project_id}; apns: {team_id, key_id, bundle_id, production?}; ntfy: {server_url, topic?}; gotify: {server_url} */
  config: PushSenderConfig;
  credentials: {
    service_account_email?: string;
    private_key?: string;
    token_uri?: string;
    token?: string;
    username?: string;
    password?: string;
  };
}

export function createPushSenderBody(form: CreatePushSenderForm): Schemas["CreatePushSenderRequest"] {
  const credentials: Schemas["PushSenderCredentials"] = {};
  if (form.credentials.private_key) credentials.private_key = form.credentials.private_key;
  if (form.credentials.service_account_email?.trim()) credentials.service_account_email = form.credentials.service_account_email.trim();
  if (form.credentials.token_uri?.trim()) credentials.token_uri = form.credentials.token_uri.trim();
  if (form.credentials.token) credentials.token = form.credentials.token;
  if (form.credentials.username?.trim()) credentials.username = form.credentials.username.trim();
  if (form.credentials.password) credentials.password = form.credentials.password;
  return {
    name: form.name.trim(),
    kind: form.kind,
    ...(form.enabled !== undefined ? { enabled: form.enabled } : {}),
    config: form.config,
    credentials,
  };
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
    // SAFETY: a 204 carries no body; void callers ignore the value.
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
    // SAFETY: parsed is object-typed and the error key is present (checked); the cast only narrows its shape for safe reads below.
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
  // SAFETY: parsed is the JSON body the endpoint returned; T is the caller's declared contract type.
  return parsed as T;
}

function listOf<T>(value: PushList<T> | T[]): PushList<T> {
  return Array.isArray(value) ? { data: value, next_cursor: null } : value;
}

export async function listPushSubscriptions(project: string, senderId?: string): Promise<PushList<PushSubscription>> {
  const qs = senderId ? `?sender_id=${encodeURIComponent(senderId)}` : "";
  return listOf(await request<PushList<PushSubscription> | PushSubscription[]>(project, "GET", `/v1/push/subscriptions${qs}`));
}

export async function listPushSenders(project: string): Promise<PushList<PushSender>> {
  return listOf(await request<PushList<PushSender> | PushSender[]>(project, "GET", "/v1/push/senders"));
}

export async function createPushSender(project: string, form: CreatePushSenderForm): Promise<PushSender> {
  return request<PushSender>(project, "POST", "/v1/push/senders", createPushSenderBody(form));
}

export async function updatePushSender(project: string, id: string, patch: Schemas["UpdatePushSenderRequest"]): Promise<PushSender> {
  return request<PushSender>(project, "PATCH", `/v1/push/senders/${encodeURIComponent(id)}`, patch);
}

export async function deletePushSender(project: string, id: string): Promise<void> {
  await request<void>(project, "DELETE", `/v1/push/senders/${encodeURIComponent(id)}`);
}

export async function testPushSender(project: string, id: string): Promise<{ id: string; kind: string; ok: boolean }> {
  return request<{ id: string; kind: string; ok: boolean }>(project, "POST", `/v1/push/senders/${encodeURIComponent(id)}/test`, {});
}

export async function getPushSubscription(project: string, id: string): Promise<PushSubscription> {
  return request<PushSubscription>(project, "GET", `/v1/push/subscriptions/${encodeURIComponent(id)}`);
}

export async function deletePushSubscription(project: string, id: string): Promise<void> {
  await request<void>(project, "DELETE", `/v1/push/subscriptions/${encodeURIComponent(id)}`);
}

export async function getVapidPublicKey(project: string): Promise<string> {
  const out = await request<{ public_key: string }>(project, "GET", "/v1/push/vapid-public-key");
  return out.public_key;
}

export async function createPushSubscription(project: string, body: unknown): Promise<PushSubscription> {
  return request<PushSubscription>(project, "POST", "/v1/push/subscriptions", body);
}

export interface PushMessageFilters {
  status?: string;
  subscription_id?: string;
  sender_id?: string;
  cursor?: string;
  limit?: number;
}

export async function listPushMessages(project: string, filters: PushMessageFilters): Promise<PushList<PushMessage>> {
  const qs = new URLSearchParams();
  if (filters.status) qs.set("status", filters.status);
  if (filters.subscription_id) qs.set("subscription_id", filters.subscription_id);
  if (filters.sender_id) qs.set("sender_id", filters.sender_id);
  if (filters.cursor) qs.set("cursor", filters.cursor);
  qs.set("limit", String(filters.limit ?? 50));
  return listOf(await request<PushList<PushMessage> | PushMessage[]>(project, "GET", `/v1/push/messages?${qs.toString()}`));
}

export async function getPushMessage(project: string, id: string): Promise<PushMessage> {
  return request<PushMessage>(project, "GET", `/v1/push/messages/${encodeURIComponent(id)}`);
}

export async function createPushMessage(project: string, form: CreatePushMessageForm): Promise<PushMessage> {
  return request<PushMessage>(project, "POST", "/v1/push/messages", createPushMessageBody(form));
}

export async function cancelPushMessage(project: string, id: string): Promise<PushMessage> {
  return request<PushMessage>(project, "POST", `/v1/push/messages/${encodeURIComponent(id)}/cancel`, {});
}

/**
 * Subscribe this browser: register /sw.js, ask permission via
 * PushManager.subscribe with the instance VAPID key, then register the
 * subscription with herald. Throws ApiError-shaped errors the caller
 * can show; a 404 from the key endpoint means push is not configured.
 */
export async function subscribeThisBrowser(project: string): Promise<PushSubscription> {
  if (!("serviceWorker" in navigator) || !("PushManager" in window)) {
    throw new ApiError(0, "push_unsupported", "This browser does not support push notifications (service worker or PushManager is missing).");
  }
  const registration = await navigator.serviceWorker.register("/sw.js");
  const publicKey = await getVapidPublicKey(project);
  // SAFETY: urlBase64ToUint8Array returns a Uint8Array, which is a BufferSource; the cast only bridges lib.dom's ArrayBufferView<ArrayBufferLike> variance.
  const sub = await registration.pushManager.subscribe({
    userVisibleOnly: true,
    applicationServerKey: urlBase64ToUint8Array(publicKey) as BufferSource,
  });
  // SAFETY: PushSubscription.toJSON() is specified to return {endpoint, keys{p256dh, auth}, expirationTime} - exactly BrowserPushSubscriptionJSON's shape.
  const json = sub.toJSON() as BrowserPushSubscriptionJSON;
  return createPushSubscription(project, subscriptionBody(json, navigator.userAgent));
}
