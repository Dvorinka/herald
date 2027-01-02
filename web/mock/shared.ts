// Dev-only mock of the herald API, served by Vite on /v1 so the dashboard runs
// without the Go server. Implements api/openapi.yaml over the fixtures in
// data.ts; mutations change the in-memory store until the dev server restarts.
// Not part of the production build (vite.config.ts only adds it to `serve`,
// and to `preview` when HERALD_MOCK=1 for the e2e smoke).
import { createPublicKey, randomBytes } from "node:crypto";
import type { IncomingMessage, ServerResponse } from "node:http";
import { isIP } from "node:net";


import type { components } from "../src/api/schema";

import { asJsonObject, type ContactProperties } from "../src/lib/contacts.ts";
import { slugifyProjectName } from "../src/lib/project.ts";

import type { SmsSender } from "../src/lib/sms.ts";

import { addProject, iso, malformedTemplate, me, MissingVariables, newId, renderTemplateParts, SMS_ANDROID_ID, stores, templateVariables, templateVersion, type ProjectStore, type TemplateVersionRecord } from "./data.ts";
import { normalizeE164 } from "./voice.ts";

export type S = components["schemas"];

export function digitsOnly(x: string): string {
  return x.replaceAll(" ", "").replaceAll("-", "").replace(/[().]/g, "");
}

export function renderSmsMock(body: string, variables: unknown): string {
  const root: object = isObj(variables) ? variables : {};
  return body.replace(/\{\{\s*([A-Za-z_][A-Za-z0-9_]*)\s*\}\}/g, (_m, k: string) => {
    const value = k in root ? Reflect.get(root, k) : undefined;
    if (value === undefined) throw new HttpError(400, "missing_variables", `Send values for: ${k}.`);
    return typeof value === "string" ? value : String(value);
  });
}

export const strValue = (v: object, k: string): string => {
  const x = field(v, k);
  return typeof x === "string" ? x : "";
};

export const mockE164 = (raw: string): string => raw.replace(/[\s().-]/g, "").replace(/^00/, "+");

export class HttpError extends Error {
  readonly status: number;
  readonly code: string;
  constructor(status: number, code: string, message: string) {
    super(message);
    this.status = status;
    this.code = code;
  }
}

export function addressView(a: S["InboundAddress"]): S["InboundAddress"] {
  return { ...a, expired: a.expires_at !== null && Date.parse(a.expires_at) <= Date.now() };
}

export function send(res: ServerResponse, status: number, body: unknown, type = "application/json", headers?: Record<string, string | string[]>) {
  res.statusCode = status;
  res.setHeader("content-type", type);
  res.setHeader("x-request-id", `req_mock_${Math.random().toString(36).slice(2, 10)}`);
  for (const [name, value] of Object.entries(headers ?? {})) res.setHeader(name, value);
  res.end(type === "application/json" ? JSON.stringify(body) : String(body));
}

export function cookieValue(req: IncomingMessage, name: string): string | undefined {
  for (const part of (req.headers.cookie ?? "").split(";")) {
    const [k, ...rest] = part.trim().split("=");
    if (k === name) return rest.join("=");
  }
  return undefined;
}

/** Session cookies the real server sets on bootstrap/login, minus Secure (the mock is http). */
export function sessionHeaders() {
  return {
    "set-cookie": [
      "herald_session=mock-session; Path=/; HttpOnly; SameSite=Lax",
      "herald_csrf=mock-csrf; Path=/; SameSite=Strict",
      "herald_mock_state=; Path=/; Max-Age=0",
    ],
  };
}

export async function readText(req: IncomingMessage): Promise<string> {
  const chunks: Buffer[] = [];
  for await (const c of req) chunks.push(Buffer.isBuffer(c) ? c : Buffer.from(String(c)));
  return Buffer.concat(chunks).toString("utf8");
}

export async function readJson(req: IncomingMessage): Promise<unknown> {
  const text = await readText(req);
  if (text.length === 0) return {};
  try {
    return JSON.parse(text);
  } catch {
    throw new HttpError(400, "invalid_json", "The request body is not valid JSON.");
  }
}

/** Stream cursor key: mock event ids are random, so order by time then id. */
export type SandboxOutcome = "delivered" | "delayed" | "bounced" | "complained" | "failed" | "suppressed";
export function isSandboxOutcome(v: unknown): v is SandboxOutcome {
  return v === "delivered" || v === "delayed" || v === "bounced" || v === "complained" || v === "failed" || v === "suppressed";
}

export const keyOfEvent = (e: S["Event"]) => `${e.created_at}\0${e.id}`;

/** Stable event signature for stream diffing: survives settle regeneration (new ids). */
export const sigOfEvent = (e: S["Event"]) => `${e.subject_id}|${e.type}|${e.created_at}`;

export function page<T extends { id: string }>(items: T[], url: URL) {
  const limit = Math.min(200, Math.max(1, Number(url.searchParams.get("limit") ?? 50)));
  const cursor = url.searchParams.get("cursor");
  const start = cursor ? items.findIndex((i) => i.id === cursor) + 1 : 0;
  if (cursor && start === 0) throw new HttpError(400, "invalid_cursor", "That cursor does not match a page. Start again without one.");
  const data = items.slice(start, start + limit);
  const last = data.at(-1);
  return { data, next_cursor: start + limit < items.length && last ? last.id : null };
}

export const SMS_OPT_OUT = new Set(["STOP", "STOPALL", "UNSUBSCRIBE", "CANCEL", "END", "QUIT"]);
export const SMS_OPT_IN = new Set(["START", "UNSTOP", "YES", "SUBSCRIBE"]);

export interface SmsInboundKeyword {
  keyword: string | null;
  action: "opt_out" | "opt_in" | "ignored";
}

/** First-token keyword rule, mirroring store.SMSKeywordFor. */
export function smsInboundKeyword(body: string): SmsInboundKeyword {
  const first = (body.trim().split(/\s+/)[0] ?? "").replace(/^[^A-Za-z0-9]+|[^A-Za-z0-9]+$/g, "").toUpperCase();
  if (SMS_OPT_OUT.has(first)) return { keyword: first, action: "opt_out" };
  if (SMS_OPT_IN.has(first)) return { keyword: first, action: "opt_in" };
  return { keyword: null, action: "ignored" };
}

/** True when the request carries a test-mode API key (hk_test_*). */
export function isTestKeyRequest(req: IncomingMessage): boolean {
  const auth = req.headers.authorization;
  return typeof auth === "string" && auth.startsWith("Bearer hk_test_");
}

/** Reject live SMS/Push dispatch and provider probes for test-mode keys. */
export function forbidTestMode(req: IncomingMessage): void {
  if (isTestKeyRequest(req)) throw new HttpError(403, "test_mode_forbidden", "A test-mode key cannot do this; use a live key.");
}

export function storeFor(req: IncomingMessage): ProjectStore {
  let slug = typeof req.headers["herald-project"] === "string" ? req.headers["herald-project"] : "";
  if (!slug && req.method === "GET" && req.url) {
    const parsed = new URL(req.url, "http://localhost");
    if (parsed.pathname === "/v1/events/stream") {
      slug = parsed.searchParams.get("project") ?? "";
    }
  }
  if (slug) {
    const s = stores.get(slug);
    if (!s || !canOpenProject(req, slug)) throw new HttpError(404, "project_not_found", `There is no project called ${slug} that you can open.`);
    return s;
  }
  const personal = personalProjectFor(req);
  const openable = personal
    ? [...personalSessionSlugs(personal)].map((ps) => stores.get(ps)).filter((store): store is ProjectStore => store !== undefined)
    : me.projects.map((project) => stores.get(project.slug)).filter((store): store is ProjectStore => store !== undefined);
  // SAFETY: the length check just proved index 0 exists.
  if (openable.length === 1) return openable[0]!;
  if (openable.length === 0) throw new HttpError(404, "project_not_found", "There is no project that you can open.");
  throw new HttpError(400, "project_required", "Send Herald-Project with the project slug.");
}

/** The herald_mock_state=out fixture: no signed-in user, as on the login branch's mock. */
export function signedOut(req: IncomingMessage): boolean {
  return (req.headers.cookie ?? "").split(";").some((p) => p.trim() === "herald_mock_state=out");
}

export const MEMBER_ROLES: readonly string[] = ["owner", "admin", "developer", "viewer"];
export const isAdminRole = (role: string): boolean => role === "admin" || role === "owner";

export function find<T extends { id: string }>(items: T[], id: string, what: string): T {
  const x = items.find((i) => i.id === id);
  if (!x) throw new HttpError(404, "not_found", `No ${what} with id ${id}.`);
  return x;
}

/** The mailbox inside a stored From value: "Acme <billing@mail.acme.test>" -> "billing@mail.acme.test". */
export const mailboxOf = (from: string): string => /<([^<>]+)>\s*$/.exec(from)?.[1]?.trim().toLowerCase() ?? from.trim().toLowerCase();

export const domainOf = (from: string): string => {
  const m = mailboxOf(from);
  return m.slice(m.lastIndexOf("@") + 1);
};

export const MAILBOX_RE = /^[^@\s]+@[^@\s]+\.[^@\s]+$/;

export function mailboxFilter(url: URL, name: "from" | "to"): string | null {
  const raw = url.searchParams.get(name);
  if (raw === null) return null;
  if (!MAILBOX_RE.test(raw)) throw new HttpError(400, "invalid_filter", `${name} must be one valid email address.`);
  return raw.toLowerCase();
}

export function domainFilter(url: URL): string | null {
  const raw = url.searchParams.get("domain");
  if (raw === null) return null;
  const domain = raw.trim().toLowerCase().replace(/\.$/, "");
  if (domain === "" || domain.length > 253 || /[\s@/\\<>]/.test(domain)) throw new HttpError(400, "invalid_filter", "domain must be a plain domain name like mail.example.com.");
  return domain;
}

/** The domain part of a stored sender, display name and all. */
export function senderDomain(from: string): string {
  const at = from.lastIndexOf("@");
  return at < 0 ? "" : from.slice(at + 1).replace(/>\s*$/, "").trim().toLowerCase();
}

export function createdBound(url: URL, name: "after" | "before"): number | null {
  const raw = url.searchParams.get(name);
  if (raw === null) return null;
  const parts = /^(\d{4})-(\d{2})-(\d{2})(?:T(\d{2}):(\d{2}):(\d{2})(?:\.\d+)?(?:Z|([+-])(\d{2}):(\d{2})))?$/.exec(raw);
  const year = Number(parts?.[1]);
  const month = Number(parts?.[2]);
  const day = Number(parts?.[3]);
  const validDate = parts !== null && new Date(Date.UTC(year, month - 1, day)).getUTCDate() === day && month >= 1 && month <= 12;
  const validTime = parts?.[4] === undefined || (Number(parts[4]) < 24 && Number(parts[5]) < 60 && Number(parts[6]) < 60 && (parts[7] === undefined || (Number(parts[8]) < 24 && Number(parts[9]) < 60)));
  const ms = validDate && validTime && parts ? Date.parse(parts[4] === undefined ? `${raw}T00:00:00Z` : raw) : Number.NaN;
  if (Number.isNaN(ms)) throw new HttpError(400, "invalid_filter", `${name} must be an RFC 3339 timestamp or YYYY-MM-DD.`);
  return ms;
}

export function dmarcBound(url: URL, name: "from" | "to"): number | null {
  const raw = url.searchParams.get(name);
  if (raw === null) return null;
  const dateOnly = /^\d{4}-\d{2}-\d{2}$/.test(raw);
  const ms = Date.parse(dateOnly ? `${raw}T00:00:00Z` : raw);
  const ok = !Number.isNaN(ms) && (dateOnly ? new Date(ms).toISOString().slice(0, 10) === raw : /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}/.test(raw));
  if (!ok) throw new HttpError(400, "invalid_filter", `${name} must be an RFC 3339 timestamp or YYYY-MM-DD.`);
  return ms;
}

export const isObj = (v: unknown): v is object => typeof v === "object" && v !== null;
/** One field of a parsed JSON body, still unchecked. */
export const field = (v: object, k: string): unknown => (k in v ? Reflect.get(v, k) : undefined);

export const controlledHeaders = new Set(["from", "to", "cc", "bcc", "subject", "date", "message-id", "reply-to", "mime-version", "content-type", "content-transfer-encoding", "dkim-signature"]);

/** SMS from_number rules per kind, mirroring internal/api/sms.go messages. Returns the rejection, or null when valid. */
export function smsFromMockError(kind: string, raw: string): string | null {
  const trimmed = raw.trim();
  const e164 = /^\+[1-9][0-9]{6,14}$/.test(trimmed.replace(/[\s\-().]/g, "").replace(/^00/, "+"));
  if (e164) return null;
  if (kind === "android") return "from_number must be an E.164 number; an Android device sends from its SIM number and cannot use an alphanumeric Sender ID.";
  if (kind === "plivo") return "from_number must be an E.164 number; a Plivo sender sends from a provisioned Plivo number and cannot use an alphanumeric Sender ID.";
  if (kind === "telnyx") return "from_number must be an E.164 number; a Telnyx sender sends from a provisioned Telnyx number and cannot use an alphanumeric Sender ID.";
  if (kind === "twilio" || kind === "vonage") {
    return raw === trimmed && /^[A-Za-z0-9][A-Za-z0-9 ]{0,10}$/.test(raw) && /[A-Za-z]/.test(raw)
      ? null
      : "from_number must be an E.164 number or an alphanumeric Sender ID of 1–11 characters (letters, digits and spaces, at least one letter, e.g. ACME).";
  }
  if (kind === "sns") {
    return raw === trimmed && /^[A-Za-z][A-Za-z0-9 ]{0,10}$/.test(raw)
      ? null
      : "from_number must be an E.164 origination number or an alphanumeric Sender ID of 1–11 characters starting with a letter (letters, digits and spaces only, e.g. ACME).";
  }
  return trimmed.length >= 1 && trimmed.length <= 32 && /^[A-Za-z0-9][A-Za-z0-9 ._-]*$/.test(trimmed)
    ? null
    : "from_number must be E.164 or a short sender-id string (up to 32 characters).";
}

/** A sender as the API returns it: callback_secret is a credential, never returned. */
export function smsConfigMap(v: unknown): SmsSender["config"] | undefined {
  if (v === undefined || v === null) return undefined;
  if (!isObj(v) || Array.isArray(v)) throw new HttpError(400, "invalid_request", "config must be a JSON object.");
  const out: SmsSender["config"] = {};
  for (const [key, value] of Object.entries(v)) {
    if (value === null || typeof value === "string" || typeof value === "number" || typeof value === "boolean") out[key] = value;
    else throw new HttpError(400, "invalid_request", "config values must be strings, numbers, booleans or null.");
  }
  return out;
}

export function smsSenderView(sender: SmsSender): SmsSender {
  const config = { ...sender.config };
  delete config.callback_secret;
  // Keep the seeded online Android device fresh during long test runs.
  const last_seen_at = sender.id === SMS_ANDROID_ID && sender.last_seen_at !== null
    ? iso(Date.now() - 40_000)
    : sender.last_seen_at;
  return { ...sender, last_seen_at, config, token: undefined };
}

export function stringMap(v: unknown): Record<string, string> | undefined {
  if (v === undefined || v === null) return undefined;
  if (!isObj(v) || Array.isArray(v)) throw new HttpError(400, "invalid_request", "Headers and tags must be objects of strings.");
  const out: Record<string, string> = {};
  for (const [key, value] of Object.entries(v)) {
    if (typeof value !== "string") throw new HttpError(400, "invalid_request", "Headers and tags must be objects of strings.");
    out[key] = value;
  }
  return out;
}

/** Template variables: at most 100 string values with valid names, like the server. */
export function variablesMap(v: unknown): S["TemplateVariables"] {
  if (v === undefined || v === null) return {};
  if (!isObj(v) || Array.isArray(v)) throw new HttpError(400, "invalid_variables", "variables must be an object of strings.");
  const entries = Object.entries(v);
  if (entries.length > 100) throw new HttpError(400, "invalid_variables", "variables may have at most 100 entries.");
  const out: Record<string, string> = {};
  for (const [name, value] of entries) {
    if (typeof value !== "string" || !/^[A-Za-z_][A-Za-z0-9_]*$/.test(name) || [...name].length > 64) {
      throw new HttpError(400, "invalid_variables", "Variable names must match [A-Za-z_][A-Za-z0-9_]* and be at most 64 characters.");
    }
    out[name] = value;
  }
  return out;
}

export function parseSend(v: unknown): S["SendEmailRequest"] {
  if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
  const [from, to, cc, bcc, subject, html, text, replyTo, headers, tags, scheduledAt, templateId, templateVersionRaw, variablesRaw] = ["from", "to", "cc", "bcc", "subject", "html", "text", "reply_to", "headers", "tags", "scheduled_at", "template_id", "template_version", "variables"].map((k) => field(v, k));
  if (templateId !== undefined && templateId !== null && typeof templateId !== "string") throw new HttpError(400, "invalid_request", "template_id must be a string.");
  const tid = typeof templateId === "string" ? templateId.trim() : "";
  const hasTemplate = tid !== "";
  if (hasTemplate && ((typeof html === "string" && html !== "") || (typeof text === "string" && text !== ""))) {
    throw new HttpError(400, "invalid_request", "template_id provides html and text; omit them.");
  }
  if (templateVersionRaw !== undefined && templateVersionRaw !== null && (typeof templateVersionRaw !== "number" || !Number.isInteger(templateVersionRaw) || templateVersionRaw < 0)) {
    throw new HttpError(400, "invalid_request", "template_version must be a positive version number.");
  }
  const variables = variablesMap(variablesRaw);
  if (!hasTemplate && (Object.keys(variables).length > 0 || (typeof templateVersionRaw === "number" && templateVersionRaw !== 0))) {
    throw new HttpError(400, "invalid_request", "variables and template_version require template_id.");
  }
  if (typeof from !== "string" || from.trim() === "" || !/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(from.replace(/^.*<([^<>]+)>$/, "$1").trim())) throw new HttpError(400, "invalid_sender", "`from` must be a valid email address.");
  const addressList = (value: unknown, required = false): string[] | undefined => {
    if (value === undefined || value === null) return undefined;
    if (!Array.isArray(value) || (required && value.length === 0) || value.length > 50 || !value.every((t) => typeof t === "string" && /^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(t))) {
      throw new HttpError(400, "invalid_recipient", "Recipient lists need valid addresses.");
    }
    return [...new Set(value.map((t: string) => t.toLowerCase()))];
  };
  const toList = addressList(to, true);
  if (!toList) throw new HttpError(400, "invalid_recipient", "`to` needs at least one valid address.");
  const ccList = addressList(cc);
  const bccList = addressList(bcc);
  const tagValues = stringMap(tags);
  if (!hasTemplate && (typeof subject !== "string" || subject.trim() === "" || subject.length > 998)) throw new HttpError(400, "invalid_request", "`subject` is required and must be at most 998 characters.");
  if (subject !== undefined && subject !== null && typeof subject !== "string") throw new HttpError(400, "invalid_request", "`subject` must be a string.");
  if (typeof subject === "string" && subject.length > 998) throw new HttpError(400, "invalid_request", "`subject` must be at most 998 characters.");
  if (typeof subject === "string" && (subject.includes("\n") || subject.includes("\r"))) throw new HttpError(400, "invalid_subject", "subject must not contain newlines.");
  if ((html !== undefined && html !== null && typeof html !== "string") || (text !== undefined && text !== null && typeof text !== "string")) throw new HttpError(400, "invalid_request", "`html` and `text` must be strings.");
  if (!hasTemplate && (typeof html !== "string" || html === "") && (typeof text !== "string" || text === "")) throw new HttpError(400, "invalid_request", "Send html, text, or both.");
  const messageID = field(v, "message_id");
  if (messageID !== undefined && messageID !== "" && (typeof messageID !== "string" || messageID.length > 512 ||
    !/^<[A-Za-z0-9!#$%&'*+/=?^_\x60{|}~-]+(?:\.[A-Za-z0-9!#$%&'*+/=?^_\x60{|}~-]+)*@[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])?>$/.test(messageID) || messageID.includes(".."))) {
    throw new HttpError(400, "invalid_message_id", "Supply a Message-ID in angle brackets.");
  }
  const customHeaders = stringMap(headers);
  for (const [name, value] of Object.entries(customHeaders ?? {})) {
    if (!/^(?:[!-9]|[;-~])+$/.test(name) || controlledHeaders.has(name.toLowerCase()) || value.includes("\n") || value.includes("\r")) {
      throw new HttpError(400, "invalid_header", "Custom headers must be valid and must not replace herald-controlled headers.");
    }
  }
  if (replyTo !== undefined && replyTo !== null && (typeof replyTo !== "string" || (replyTo !== "" && !/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(replyTo.replace(/^.*<([^<>]+)>$/, "$1").trim())))) throw new HttpError(400, "invalid_reply_to", "reply_to must be a valid RFC 5322 address.");
  if (scheduledAt !== undefined && scheduledAt !== null && (typeof scheduledAt !== "string" || !Number.isFinite(Date.parse(scheduledAt)))) throw new HttpError(400, "invalid_request", "scheduled_at must be a valid date-time.");
  return {
    from: from.trim(),
    ...(messageID ? { message_id: messageID } : {}),
    to: toList,
    // With a template the subject comes from the template unless overridden here.
    ...(typeof subject === "string" && subject.trim() !== "" ? { subject } : {}),
    ...(typeof html === "string" && html !== "" ? { html } : {}),
    ...(typeof text === "string" && text !== "" ? { text } : {}),
    ...(hasTemplate ? { template_id: tid } : {}),
    ...(hasTemplate && typeof templateVersionRaw === "number" && templateVersionRaw > 0 ? { template_version: templateVersionRaw } : {}),
    ...(hasTemplate && Object.keys(variables).length > 0 ? { variables } : {}),
    ...(typeof replyTo === "string" && replyTo !== "" ? { reply_to: replyTo } : {}),
    ...(customHeaders ? { headers: customHeaders } : {}),
    ...(tagValues ? { tags: tagValues } : {}),
    ...(ccList ? { cc: ccList } : {}),
    ...(bccList ? { bcc: bccList } : {}),
    ...(typeof scheduledAt === "string" ? { scheduled_at: scheduledAt } : {}),
  };
}

export function canonicalSend(body: S["SendEmailRequest"]): string {
  return JSON.stringify({
    from: body.from,
    message_id: body.message_id,
    to: [...new Set(body.to.map((x) => x.toLowerCase()))].toSorted(),
    cc: [...new Set((body.cc ?? []).map((x) => x.toLowerCase()))].toSorted(),
    bcc: [...new Set((body.bcc ?? []).map((x) => x.toLowerCase()))].toSorted(),
    subject: body.subject,
    html: body.html,
    text: body.text,
    reply_to: body.reply_to,
    headers: Object.fromEntries(Object.entries(body.headers ?? {}).toSorted(([a], [b]) => a.localeCompare(b))),
    tags: Object.fromEntries(Object.entries(body.tags ?? {}).toSorted(([a], [b]) => a.localeCompare(b))),
    scheduled_at: body.scheduled_at,
    template_id: body.template_id,
    template_version: body.template_version,
    variables: Object.fromEntries(Object.entries(body.variables ?? {}).toSorted(([a], [b]) => a.localeCompare(b))),
  });
}

/** Render a template version for a send/preview/test-send, with the server's errors. */
export function renderForSend(s: ProjectStore, id: string, version: number, vars: Record<string, string>, subjectOverride?: string) {
  const t = find(s.templates, id, "template");
  const v = templateVersion(t, version);
  if (!v) throw new HttpError(404, "not_found", "There is no such version of that template in this project.");
  let rendered: ReturnType<typeof renderTemplateParts>;
  try {
    rendered = renderTemplateParts(
      { subject: subjectOverride?.trim() ? subjectOverride : v.subject, html: v.html, text: v.text },
      vars,
    );
  } catch (e) {
    if (e instanceof MissingVariables) throw new HttpError(400, "missing_variables", `Send values for: ${e.names.join(", ")}.`);
    throw e;
  }
  return { ...rendered, version: v.version };
}

/** Fill a send body from its template: rendered subject/bodies and the resolved version. */
export function applyTemplate(s: ProjectStore, body: S["SendEmailRequest"]) {
  const r = renderForSend(s, body.template_id ?? "", body.template_version ?? 0, body.variables ?? {}, body.subject);
  if (r.subject.includes("\n") || r.subject.includes("\r") || [...r.subject].length > 998) {
    throw new HttpError(400, "invalid_subject", "The rendered subject must be one line of at most 998 characters.");
  }
  body.subject = r.subject;
  if (r.html !== null) body.html = r.html;
  if (r.text !== null) body.text = r.text;
  body.template_version = r.version;
}

export const webhookSecret = () => `whsec_${randomBytes(32).toString("base64")}`;
export const apiKeySecret = (mode: S["Mode"] = "live") =>
  `hk_${mode}_${Array.from(randomBytes(32), (b) => "abcdefghijklmnopqrstuvwxyz234567"[b % 32]).join("")}`;

export function apiKeyFields(v: unknown): S["CreateApiKeyRequest"] {
  if (!isObj(v)) throw new HttpError(400, "invalid_json", "The request body is not valid API key JSON.");
  const name = field(v, "name");
  const rawScopes = field(v, "scopes");
  if (typeof name !== "string" || name.trim() === "" || [...name].length > 120) throw new HttpError(400, "invalid_request", "name must be non-blank and at most 120 characters.");
  const valid = ["send", "read", "inbound", "admin", "emails:read", "emails:send", "emails:admin", "domains:read", "domains:write", "providers:read", "providers:admin", "webhooks:read", "webhooks:write", "inbound:read", "inbound:write", "inbound:admin", "contacts:read", "contacts:write", "suppressions:read", "suppressions:write", "templates:read", "templates:write", "templates:send", "events:read", "events:send", "triggers:read", "triggers:write", "broadcasts:read", "broadcasts:write", "stats:read", "search:read", "dmarc:read", "tlsrpt:read", "instance:read", "audit:admin", "settings:admin", "projects:admin", "members:admin", "apikeys:admin", "sms:read", "sms:send", "sms:admin", "push:read", "push:send", "push:write", "verifications:read", "verifications:write", "voice:read", "voice:send", "voice:admin"];
  const scopes = rawScopes === undefined || (Array.isArray(rawScopes) && rawScopes.length === 0) ? ["read"] : rawScopes;
  if (!Array.isArray(scopes) || scopes.length === 0 || scopes.some((s) => typeof s !== "string" || !valid.includes(s))) {
    throw new HttpError(400, "invalid_request", "scopes must be a list of known legacy or granular scopes (omitted defaults to read).");
  }
  const mode = field(v, "mode");
  if (mode !== undefined && mode !== "live" && mode !== "test") throw new HttpError(400, "invalid_request", "mode must be live or test.");
  const expiresRaw = field(v, "expires_at");
  let expires_at: string | undefined;
  if (expiresRaw !== undefined && expiresRaw !== null) {
    if (typeof expiresRaw !== "string" || Number.isNaN(Date.parse(expiresRaw)) || new Date(expiresRaw).getTime() <= Date.now()) {
      throw new HttpError(400, "invalid_request", "expires_at must be an RFC3339 timestamp in the future.");
    }
    expires_at = new Date(expiresRaw).toISOString();
  }
  const cidrsRaw = field(v, "allowed_cidrs");
  let allowed_cidrs: string[] | undefined;
  if (cidrsRaw !== undefined) {
    if (!Array.isArray(cidrsRaw) || cidrsRaw.length > 16 || cidrsRaw.some((x) => typeof x !== "string" || !/^([0-9a-fA-F:.]+)(\/\d{1,3})?$/.test(x.trim()))) {
      throw new HttpError(400, "invalid_request", "allowed_cidrs must be at most 16 CIDR prefixes or IP addresses.");
    }
    allowed_cidrs = cidrsRaw.map((x) => String(x).trim()).filter((x) => x !== "");
  }
  // SAFETY: the Array.isArray and valid.includes checks above narrow every element to a declared scope.
  return { name: name.trim(), scopes: scopes.map(String) as S["CreateApiKeyRequest"]["scopes"], mode: (mode as S["Mode"] | undefined) ?? "live", ...(expires_at ? { expires_at } : {}), ...(allowed_cidrs ? { allowed_cidrs } : {}) };
}

/** Validate one suppression entry the way the Go handler does; throws HttpError. */
export function suppressionFields(v: unknown): S["CreateSuppressionRequest"] {
  if (!isObj(v)) throw new HttpError(400, "invalid_json", "The request body is not valid suppression JSON.");
  const rawType = field(v, "type");
  if (rawType !== undefined && rawType !== null && typeof rawType !== "string") {
    throw new HttpError(400, "invalid_json", "The request body is not valid suppression JSON.");
  }
  const type = typeof rawType === "string" && rawType !== "" ? rawType : "manual";
  if (type !== "bounce" && type !== "complaint" && type !== "manual" && type !== "sms" && type !== "voice") {
    throw new HttpError(400, "invalid_request", "type must be bounce, complaint, manual, sms or voice.");
  }
  const phoneType = type === "sms" || type === "voice";
  const rawAddress = field(v, "address");
  const rawDomain = field(v, "domain");
  const rawReason = field(v, "reason");
  const rawNotes = field(v, "notes");
  if ((rawAddress == null) === (rawDomain == null) || typeof rawReason !== "string" || rawReason.trim() === "") {
    throw new HttpError(400, "invalid_request", "Give exactly one of address or domain, plus a reason.");
  }
  if (rawNotes !== undefined && rawNotes !== null && typeof rawNotes !== "string") {
    throw new HttpError(400, "invalid_json", "The request body is not valid suppression JSON.");
  }
  const out: S["CreateSuppressionRequest"] = {
    type,
    reason: rawReason.trim(),
    ...(typeof rawNotes === "string" ? { notes: rawNotes } : {}),
  };
  if (rawAddress != null) {
    if (typeof rawAddress !== "string") throw new HttpError(400, "invalid_json", "The request body is not valid suppression JSON.");
    if (phoneType) {
      const normalized = normalizeE164(rawAddress);
      if (normalized === null) throw new HttpError(400, "invalid_request", "address must be a valid E.164 phone number for sms or voice suppressions.");
      out.address = normalized;
    } else {
      const input = rawAddress.trim().toLowerCase();
      if (input.length > 320) throw new HttpError(400, "invalid_request", "address must be at most 320 characters.");
      const box = input.replace(/^.*<([^<>]+)>$/, "$1").trim();
      if (!/^[^@\s]+@[^@\s]+$/.test(box)) throw new HttpError(400, "invalid_request", "address must be a valid email address.");
      out.address = box;
    }
  } else {
    if (phoneType) throw new HttpError(400, "invalid_request", "sms and voice suppressions require a phone address, not a domain.");
    if (typeof rawDomain !== "string") throw new HttpError(400, "invalid_json", "The request body is not valid suppression JSON.");
    const domain = rawDomain.trim().toLowerCase();
    if (domain.length > 253 || !/^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$/.test(domain)) {
      throw new HttpError(400, "invalid_request", "domain must be a domain name, not an address or URL.");
    }
    out.domain = domain;
  }
  return out;
}

export function addSuppression(store: ProjectStore, body: S["CreateSuppressionRequest"]): S["Suppression"] {
  const sup: S["Suppression"] = {
    id: newId("sup_"),
    type: body.type ?? "manual",
    address: body.address ?? null,
    domain: body.domain ?? null,
    reason: body.reason,
    notes: body.notes ?? null,
    created_at: iso(Date.now()),
  };
  store.suppressions.unshift(sup);
  return sup;
}

/** Split CSV text into records, honouring quoted fields, "" escapes and CRLF. */
export function csvRecords(text: string): string[][] {
  const records: string[][] = [];
  let record: string[] = [];
  let cell = "";
  let quoted = false;
  let touched = false;
  const endField = () => {
    record.push(cell);
    cell = "";
  };
  const endRecord = () => {
    endField();
    records.push(record);
    record = [];
    touched = false;
  };
  for (let i = 0; i < text.length; i++) {
    const ch = text[i] ?? "";
    if (quoted) {
      if (ch === '"') {
        if (text[i + 1] === '"') {
          cell += '"';
          i++;
        } else quoted = false;
      } else cell += ch;
      touched = true;
    } else if (ch === '"' && cell === "") {
      quoted = true;
      touched = true;
    } else if (ch === ",") {
      endField();
      touched = true;
    } else if (ch === "\n" || ch === "\r") {
      if (ch === "\r" && text[i + 1] === "\n") i++;
      endRecord();
    } else {
      cell += ch;
      touched = true;
    }
  }
  if (touched || record.length > 0 || cell !== "") endRecord();
  return records;
}

export const csvCell = (v: string) => (/[",\n\r]/.test(v) ? `"${v.replaceAll('"', '""')}"` : v);

/** Normalize one contact address the way the Go handler does; null when invalid. */
export function contactMailbox(raw: unknown): string | null {
  if (typeof raw !== "string") return null;
  const v = raw.trim().toLowerCase();
  if (v === "" || [...v].length > 320) return null;
  const box = v.replace(/^.*<([^<>]+)>$/, "$1").trim();
  return /^[^@\s]+@[^@\s]+$/.test(box) ? box : null;
}

export function contactProperties(v: unknown): ContactProperties {
  if (v === undefined || v === null) return {};
  if (!isObj(v) || Array.isArray(v)) throw new HttpError(400, "invalid_request", "properties must be a JSON object.");
  return asJsonObject(v);
}

/** Validate one contact entry the way the Go handler does; throws HttpError. */
export function contactFields(v: unknown) {
  if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
  const email = contactMailbox(field(v, "email_address"));
  if (!email) throw new HttpError(400, "invalid_request", "email_address must be a valid email address.");
  return { email_address: email, properties: contactProperties(field(v, "properties")) };
}

// SAFETY: the generated schema types free-form properties as Record<string, never>; at runtime p is that JSON object.
export const asProps = (p: ContactProperties): S["Contact"]["properties"] => p as S["Contact"]["properties"];

export function addContact(store: ProjectStore, email: string, properties: ContactProperties): S["Contact"] {
  const now = iso(Date.now());
  const c: S["Contact"] = { id: newId("ct_"), email_address: email, properties: asProps(properties), created_at: now, updated_at: now };
  store.contacts.unshift(c);
  const evs = store.events.get(c.id) ?? [];
  evs.push({
    id: newId("ev_"),
    // SAFETY: contact.* events exist in the API but are not in the generated EventType enum yet.
    type: "contact.created" as S["Event"]["type"],
    subject_type: "contact",
    subject_id: c.id,
    created_at: now,
    detail: "Contact created",
    response: null,
    actor_api_key_id: null,
    actor_api_key_name: null,
    actor_user_id: null,
    actor_user_name: null,
  });
  store.events.set(c.id, evs);
  return c;
}

export function contactEvent(store: ProjectStore, c: S["Contact"], type: string, detail: string) {
  const evs = store.events.get(c.id) ?? [];
  evs.push({
    id: newId("ev_"),
    // SAFETY: contact.* events exist in the API but are not in the generated EventType enum yet.
    type: type as S["Event"]["type"],
    subject_type: "contact",
    subject_id: c.id,
    created_at: iso(Date.now()),
    detail,
    response: null,
    actor_api_key_id: null,
    actor_api_key_name: null,
    actor_user_id: null,
    actor_user_name: null,
  });
  store.events.set(c.id, evs);
}

export const suppressionTarget = (s: { address?: string | null; domain?: string | null; type?: string | null }) => {
  if (s.address) {
    if (s.type === "sms" || s.type === "voice" || /^[+\d]/.test(s.address.trim())) {
      return `a:${normalizeE164(s.address) ?? s.address.trim().toLowerCase()}`;
    }
    return `a:${s.address.trim().toLowerCase()}`;
  }
  return `d:${(s.domain ?? "").trim().toLowerCase()}`;
};

export function suppressedFor(s: ProjectStore, channel: "email" | "sms" | "voice", target: string): boolean {
  const lower = target.toLowerCase();
  return s.suppressions.some((sup) => {
    if (channel === "email") {
      if (sup.type === "sms" || sup.type === "voice") return false;
      if (sup.address && sup.address.toLowerCase() === lower) return true;
      const domain = lower.split("@")[1] ?? "";
      return Boolean(sup.domain && domain !== "" && sup.domain.toLowerCase() === domain);
    }
    return sup.type === channel && Boolean(sup.address) && normalizeE164(sup.address ?? "") === target;
  });
}

export const suppressionCsvCell = (v: string) => (/[",\n]/.test(v) ? `"${v.replaceAll('"', '""')}"` : v);

const WEBHOOK_EVENT_ACTIONS = new Map<string, readonly string[]>([
  ["email", ["scheduled", "queued", "attempted", "suppression_checked", "sent", "delayed", "delivered", "bounced", "complained", "failed", "suppressed", "canceled", "test", "opened", "clicked", "replied"]],
  ["inbound", ["received", "stored", "duplicate", "failed", "routed", "route_failed", "dropped"]],
  ["domain", ["created", "updated", "deleted", "provider_changed", "verified", "failed", "degraded"]],
  ["webhook", ["test", "endpoint_disabled"]],
  ["contact", ["created", "updated", "deleted", "erased", "subscribed", "unsubscribed", "topics_updated"]],
  ["sms", ["queued", "scheduled", "sent", "delivered", "failed", "suppressed", "canceled", "received", "opted_out", "opted_in", "test"]],
  ["push", ["queued", "sent", "delivered", "failed", "canceled", "subscription_gone", "test"]],
  ["voice", ["queued", "ringing", "in_progress", "completed", "busy", "no_answer", "failed", "canceled", "suppressed", "received", "test"]],
  ["broadcast", ["created", "started", "paused", "resumed", "completed", "canceled"]],
  ["verification", ["created", "verified", "failed", "expired", "canceled"]],
]);

export function validEventFilter(v: string) {
  if (v === "*") return true;
  const parts = v.split(".");
  if (parts.length !== 2) return false;
  const group = parts[0] ?? "";
  const action = parts[1] ?? "";
  const actions = WEBHOOK_EVENT_ACTIONS.get(group);
  if (!actions) return false;
  return action === "*" || actions.includes(action);
}

export function webhookURL(raw: string): string | null {
  let u: URL;
  try {
    u = new URL(raw);
  } catch {
    return "url must be http or https.";
  }
  if ((u.protocol !== "https:" && u.protocol !== "http:") || u.host === "") return "url must be http or https.";
  const host = u.hostname.toLowerCase();
  if (host === "localhost" || host.endsWith(".localhost") || /^((127|0)\.|10\.|192\.168\.|169\.254\.|172\.(1[6-9]|2\d|3[01])\.)/.test(host)) {
    return "invalid_webhook_url";
  }
  return null;
}

export function endpointOut(ep: S["WebhookEndpoint"]) {
  if (ep.old_secret_expires_at != null && Date.parse(ep.old_secret_expires_at) <= Date.now()) {
    ep.old_secret_expires_at = null;
  }
  ep.inbound_include ??= [];
  ep.payload_format ??= "herald";
  ep.custom_header_names ??= [];
  return ep;
}

export const inboundIncludeValues = ["raw", "parsed", "attachments"];
export const payloadFormatValues = ["herald", "slack", "discord", "teams", "pagerduty"] as const;
type PayloadFormat = (typeof payloadFormatValues)[number];
const reservedCustomHeaders = new Set([
  "host", "content-length", "content-type", "transfer-encoding", "connection",
  "webhook-id", "webhook-timestamp", "keep-alive", "proxy-authorization", "te", "trailer", "upgrade",
]);
function isReservedCustomHeader(k: string): boolean {
  const n = k.trim().toLowerCase();
  return n === "" || n.startsWith("webhook-signature") || reservedCustomHeaders.has(n);
}

export function endpointFields(v: unknown, partial: boolean): S["UpdateWebhookEndpointRequest"] {
  if (!isObj(v)) throw new HttpError(400, "invalid_json", "The request body is not valid webhook endpoint JSON.");
  const out: S["UpdateWebhookEndpointRequest"] = {};
  let present = false;
  const url = field(v, "url");
  if (url !== undefined) {
    present = true;
    if (typeof url !== "string") throw new HttpError(400, "invalid_json", "The request body is not valid webhook endpoint JSON.");
    const invalid = webhookURL(url);
    if (invalid === "invalid_webhook_url") throw new HttpError(400, "invalid_webhook_url", "The webhook URL must resolve only to public IP addresses. Private, loopback, link-local and metadata-service addresses are blocked unless the operator explicitly allowlists them.");
    if (invalid) throw new HttpError(400, "invalid_request", invalid);
    out.url = url;
  }
  const events = field(v, "events");
  if (events !== undefined) {
    present = true;
    if (!Array.isArray(events) || events.some((x) => typeof x !== "string")) throw new HttpError(400, "invalid_json", "The request body is not valid webhook endpoint JSON.");
    if (events.length === 0) throw new HttpError(400, "invalid_request", "events must not be empty.");
    const bad = events.find((x) => !validEventFilter(String(x)));
    if (bad) throw new HttpError(400, "invalid_event_filter", `${String(bad)} is not a valid event filter.`);
    out.events = events.map(String);
  }
  const description = field(v, "description");
  if (description !== undefined) {
    present = true;
    if (typeof description !== "string") throw new HttpError(400, "invalid_json", "The request body is not valid webhook endpoint JSON.");
    if ([...description].length > 1024) throw new HttpError(400, "invalid_request", "description must be at most 1024 characters.");
    out.description = description;
  }
  const inboundInclude = field(v, "inbound_include");
  if (inboundInclude !== undefined) {
    present = true;
    if (!Array.isArray(inboundInclude) || inboundInclude.some((x) => typeof x !== "string")) throw new HttpError(400, "invalid_json", "The request body is not valid webhook endpoint JSON.");
    const bad = inboundInclude.find((x) => !inboundIncludeValues.includes(String(x)));
    if (bad) throw new HttpError(400, "invalid_request", `${String(bad)} is not a valid inbound_include value (raw, parsed, attachments).`);
    // SAFETY: every element was just checked to be a string in inboundIncludeValues.
    out.inbound_include = [...new Set(inboundInclude.map(String))] as S["InboundInclude"][];
  }
  const payloadFormat = field(v, "payload_format");
  if (payloadFormat !== undefined) {
    present = true;
    const match = typeof payloadFormat === "string" ? payloadFormatValues.find((x): x is PayloadFormat => x === payloadFormat.trim().toLowerCase()) : undefined;
    if (!match) throw new HttpError(400, "invalid_request", "payload_format must be one of herald, slack, discord, teams, pagerduty.");
    out.payload_format = match;
  }
  const customHeaders = field(v, "custom_headers");
  if (customHeaders !== undefined) {
    present = true;
    if (!isObj(customHeaders)) throw new HttpError(400, "invalid_json", "custom_headers must be an object of header names to string values.");
    const entries = Object.entries(customHeaders);
    if (entries.length > 20) throw new HttpError(400, "invalid_request", "custom_headers may contain at most 20 entries.");
    const clean = new Map<string, string>();
    for (const [k, val] of entries) {
      if (isReservedCustomHeader(k) || typeof val !== "string") {
        throw new HttpError(400, "invalid_request", `${k} is a reserved or invalid custom header.`);
      }
      clean.set(k.trim(), val);
    }
    out.custom_headers = Object.fromEntries(clean);
  }
  if (!present && partial) throw new HttpError(400, "invalid_request", "At least one of url, events, description, inbound_include, payload_format or custom_headers is required.");
  if (!partial && (out.url === undefined || out.events === undefined)) throw new HttpError(400, "invalid_request", "url must be http or https and events must not be empty.");
  return out;
}

export type ProviderCreds = { access_key_id?: string; secret_access_key?: string; username?: string; password?: string; server_token?: string; message_stream?: string; webhook_username?: string; webhook_password?: string; api_key?: string; signing_key?: string; domain?: string; project_id?: string ; api_token?: string; account_id?: string; access_token?: string; user_id?: string; access_key?: string; sender_address?: string; public_key?: string };

export function warmupCap(s: S["DirectWarmupSchedule"]): number {
  const today = new Date().toISOString().slice(0, 10);
  if (today < s.start_date) return 0;
  const days = Math.floor((Date.parse(`${today}T00:00:00Z`) - Date.parse(`${s.start_date}T00:00:00Z`)) / 86_400_000);
  return Math.max(0, Math.min(s.max_cap, s.initial_cap + days * s.daily_increment));
}

export function warmupOut(s: S["DirectWarmupSchedule"]): S["DirectWarmupSchedule"] {
  return { ...s, today_cap: warmupCap(s) };
}

export const warmupTargetDomain = /^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/;

export function parseWarmupFields(v: unknown, existing?: S["DirectWarmupSchedule"]): Partial<S["DirectWarmupSchedule"]> {
  if (!isObj(v)) throw new HttpError(400, "invalid_json", "The request body is not valid warm-up schedule JSON.");
  const out: Partial<S["DirectWarmupSchedule"]> = {};
  const present = (k: string) => field(v, k) !== undefined;
  if (present("scope")) {
    const raw = field(v, "scope");
    const scope = typeof raw === "string" ? raw.trim().toLowerCase() : "";
    if (scope !== "ip" && scope !== "domain") throw new HttpError(400, "invalid_request", "scope must be ip or domain.");
    out.scope = scope;
  }
  if (present("target")) {
    const rawTarget = field(v, "target");
    const raw = typeof rawTarget === "string" ? rawTarget.trim() : "";
    const scope = out.scope ?? existing?.scope;
    if (scope === "ip") {
      if (isIP(raw.replace(/^\[|\]$/g, "")) === 0) throw new HttpError(400, "invalid_request", "target must be an IPv4 or IPv6 address when scope is ip.");
      out.target = raw.replace(/^\[|\]$/g, "");
    } else {
      const domain = raw.replace(/\.$/, "").toLowerCase();
      if (!warmupTargetDomain.test(domain)) throw new HttpError(400, "invalid_request", "target must be a lowercase DNS domain when scope is domain.");
      out.target = domain;
    }
  }
  if (present("start_date")) {
    const rawDate = field(v, "start_date");
    const raw = typeof rawDate === "string" ? rawDate.trim() : "";
    if (!/^\d{4}-\d{2}-\d{2}$/.test(raw) || Number.isNaN(Date.parse(`${raw}T00:00:00Z`))) throw new HttpError(400, "invalid_request", "start_date must be YYYY-MM-DD.");
    out.start_date = raw;
  }
  for (const [key, min] of [["initial_cap", 0], ["daily_increment", 0], ["max_cap", 1]] as const) {
    if (!present(key)) continue;
    const n = field(v, key);
    if (typeof n !== "number" || !Number.isInteger(n) || n < min) throw new HttpError(400, "invalid_request", `${key} must be ${min === 0 ? "0 or greater" : "1 or greater"}.`);
    out[key] = n;
  }
  if (present("enabled")) {
    const enabled = field(v, "enabled");
    if (typeof enabled !== "boolean") throw new HttpError(400, "invalid_request", "enabled must be a boolean.");
    out.enabled = enabled;
  }
  return out;
}

export function warmupValues(initialCap: number, dailyIncrement: number, maxCap: number) {
  if (maxCap < initialCap) throw new HttpError(400, "invalid_request", "max_cap must be at least initial_cap.");
  return { initialCap, dailyIncrement, maxCap };
}

export function providerOut(s: ProjectStore, p: S["Provider"]): S["Provider"] {
  const c = s.providerCreds.get(p.id);
  return { ...p, credentials_set: Boolean(c?.access_key_id || c?.secret_access_key || c?.username || c?.password || c?.server_token || c?.webhook_password || c?.api_key || c?.signing_key || c?.project_id || c?.api_token || c?.account_id || c?.access_token || c?.access_key) };
}

export function strField(v: object, k: string): string | undefined {
  const raw = field(v, k);
  if (raw === undefined) return undefined;
  if (typeof raw !== "string") throw new HttpError(400, "invalid_json", "The request body is not valid provider JSON.");
  return raw;
}

export interface ParsedProvider {
  name?: string; type?: S["ProviderType"]; region?: string; host?: string; port?: number;
  security?: "starttls" | "tls" | "none"; helo?: string; creds: ProviderCreds;
}

/** Validates a create (existing undefined) or partial update the way the Go handler does. */
export function parseProvider(v: unknown, existing: S["Provider"] | undefined): ParsedProvider {
  if (!isObj(v)) throw new HttpError(400, "invalid_json", "The request body is not valid provider JSON.");
  const partial = existing !== undefined;
  const nameRaw = strField(v, "name");
  const typeRaw = strField(v, "type");
  const name = nameRaw === undefined ? undefined : nameRaw.trim();
  const type = typeRaw === undefined ? undefined : typeRaw.trim().toLowerCase();
  if (type !== undefined && type !== "ses" && type !== "sesv2" && type !== "smtp" && type !== "postmark" && type !== "mailgun" && type !== "sendgrid" && type !== "brevo" && type !== "scaleway" && type !== "mailjet" && type !== "sparkpost" && type !== "gmail" && type !== "msgraph" && type !== "acs" && type !== "mailersend" && type !== "cloudflare" && type !== "resend" && type !== "direct") throw new HttpError(400, "invalid_request", "name and a type of ses, sesv2, smtp, postmark, mailgun, sendgrid, brevo, scaleway, mailjet, sparkpost, gmail, msgraph, acs, mailersend, cloudflare, resend or direct are required.");
  if (!partial && (name === undefined || name === "" || [...(name ?? "")].length > 120 || type === undefined)) {
    throw new HttpError(400, "invalid_request", "name and a type of ses or smtp are required.");
  }
  if (partial && name !== undefined && (name === "" || [...name].length > 120)) {
    throw new HttpError(400, "invalid_request", "name must be non-blank and at most 120 characters.");
  }
  const kind = existing?.type ?? type;
  const out: ParsedProvider = { creds: {} };
  if (name !== undefined) out.name = name;
  if (type === "ses" || type === "sesv2" || type === "smtp" || type === "postmark" || type === "mailgun" || type === "sendgrid" || type === "brevo" || type === "scaleway" || type === "mailjet" || type === "sparkpost" || type === "gmail" || type === "msgraph" || type === "acs" || type === "mailersend" || type === "cloudflare" || type === "resend" || type === "direct") out.type = type;
  const opt = (k: string, max: number, msg: string): string | undefined => {
    const raw = strField(v, k);
    if (raw === undefined) return undefined;
    if ([...raw].length > max) throw new HttpError(400, "invalid_request", msg);
    return raw;
  };
  if (kind === "ses" || kind === "sesv2") {
    const region = strField(v, "region");
    if (region !== undefined) {
      if ([...region.trim()].length > 64) throw new HttpError(400, "invalid_request", "region must be at most 64 characters.");
      out.region = region.trim();
    }
    const access = opt("access_key_id", 512, "access_key_id must be at most 512 characters.");
    const secret = opt("secret_access_key", 512, "secret_access_key must be at most 512 characters.");
    if (access !== undefined) out.creds.access_key_id = access;
    if (secret !== undefined) out.creds.secret_access_key = secret;
    if (!partial && ((out.region ?? "") === "" || (access ?? "").trim() === "" || (secret ?? "").trim() === "")) {
      throw new HttpError(400, "invalid_request", "An ses or sesv2 provider needs region, access_key_id and secret_access_key.");
    }
    const host = strField(v, "host");
    if (host !== undefined) {
      const trimmed = host.trim();
      if ([...trimmed].length > 253 || /[ \t\r\n]/.test(trimmed)) throw new HttpError(400, "invalid_request", "host must be a SESv2 API base URL without spaces.");
      out.host = trimmed;
    }
  } else if (kind === "postmark") {
    const token = opt("server_token", 512, "server_token must be at most 512 characters.");
    const stream = opt("message_stream", 128, "message_stream must be at most 128 characters.");
    const whUser = opt("webhook_username", 512, "webhook_username must be at most 512 characters.");
    const whPass = opt("webhook_password", 512, "webhook_password must be at most 512 characters.");
    if (token !== undefined) out.creds.server_token = token;
    if (stream !== undefined) out.creds.message_stream = stream.trim();
    if (whUser !== undefined) out.creds.webhook_username = whUser;
    if (whPass !== undefined) out.creds.webhook_password = whPass;
    const host = strField(v, "host");
    if (host !== undefined) {
      const trimmed = host.trim();
      if ([...trimmed].length > 253 || /[ \t\r\n]/.test(trimmed)) throw new HttpError(400, "invalid_request", "host must be a Postmark API base URL without spaces.");
      out.host = trimmed;
    }
    if (!partial && ((token ?? "").trim() === "" || Boolean(whUser) !== Boolean(whPass))) {
      throw new HttpError(400, "invalid_request", "A postmark provider needs server_token; webhook_username and webhook_password must be sent together.");
    }
  } else if (kind === "mailgun") {
    const apiKey = opt("api_key", 512, "api_key must be at most 512 characters.");
    const signing = opt("signing_key", 512, "signing_key must be at most 512 characters.");
    const mgDomain = opt("domain", 253, "domain must be at most 253 characters.");
    if (apiKey !== undefined) out.creds.api_key = apiKey;
    if (signing !== undefined) out.creds.signing_key = signing;
    if (mgDomain !== undefined) {
      const trimmedDomain = mgDomain.trim();
      if (/[ \t\r\n/]/.test(trimmedDomain)) throw new HttpError(400, "invalid_request", "domain must be a domain name without spaces or slashes.");
      out.creds.domain = trimmedDomain;
    }
    const host = strField(v, "host");
    if (host !== undefined) {
      const trimmed = host.trim();
      if ([...trimmed].length > 253 || /[ \t\r\n]/.test(trimmed)) throw new HttpError(400, "invalid_request", "host must be a Mailgun API base URL without spaces.");
      out.host = trimmed;
    }
    if (!partial && (apiKey ?? "").trim() === "") {
      throw new HttpError(400, "invalid_request", "A mailgun provider needs api_key; signing_key is optional and domain must be a domain name.");
    }
  } else if (kind === "brevo") {
    const apiKey = opt("api_key", 512, "api_key must be at most 512 characters.");
    const whUser = opt("webhook_username", 512, "webhook_username must be at most 512 characters.");
    const whPass = opt("webhook_password", 512, "webhook_password must be at most 512 characters.");
    if (apiKey !== undefined) out.creds.api_key = apiKey;
    if (whUser !== undefined) out.creds.webhook_username = whUser;
    if (whPass !== undefined) out.creds.webhook_password = whPass;
    const host = strField(v, "host");
    if (host !== undefined) {
      const trimmed = host.trim();
      if ([...trimmed].length > 253 || /[ \t\r\n]/.test(trimmed)) throw new HttpError(400, "invalid_request", "host must be a Brevo API base URL without spaces.");
      out.host = trimmed;
    }
    if (!partial && ((apiKey ?? "").trim() === "" || Boolean(whUser) !== Boolean(whPass))) {
      throw new HttpError(400, "invalid_request", "A brevo provider needs api_key; webhook_username and webhook_password must be sent together.");
    }

  } else if (kind === "mailjet") {
    const apiKey = opt("api_key", 512, "api_key must be at most 512 characters.");
    const secretKey = opt("signing_key", 512, "signing_key must be at most 512 characters.");
    const whUser = opt("webhook_username", 512, "webhook_username must be at most 512 characters.");
    const whPass = opt("webhook_password", 512, "webhook_password must be at most 512 characters.");
    if (apiKey !== undefined) out.creds.api_key = apiKey;
    if (secretKey !== undefined) out.creds.signing_key = secretKey;
    if (whUser !== undefined) out.creds.webhook_username = whUser;
    if (whPass !== undefined) out.creds.webhook_password = whPass;
    const host = strField(v, "host");
    if (host !== undefined) {
      const trimmed = host.trim();
      if ([...trimmed].length > 253 || /[ \t\r\n]/.test(trimmed)) throw new HttpError(400, "invalid_request", "host must be a Mailjet API base URL without spaces.");
      out.host = trimmed;
    }
    if (!partial && ((apiKey ?? "").trim() === "" || (secretKey ?? "").trim() === "" || Boolean(whUser) !== Boolean(whPass))) {
      throw new HttpError(400, "invalid_request", "A mailjet provider needs api_key and signing_key (secret key); webhook_username and webhook_password must be sent together.");
    }
  } else if (kind === "sparkpost") {
    const apiKey = opt("api_key", 512, "api_key must be at most 512 characters.");
    const whUser = opt("webhook_username", 512, "webhook_username must be at most 512 characters.");
    const whPass = opt("webhook_password", 512, "webhook_password must be at most 512 characters.");
    if (apiKey !== undefined) out.creds.api_key = apiKey;
    if (whUser !== undefined) out.creds.webhook_username = whUser;
    if (whPass !== undefined) out.creds.webhook_password = whPass;
    const host = strField(v, "host");
    if (host !== undefined) {
      const trimmed = host.trim();
      if ([...trimmed].length > 253 || /[ \t\r\n]/.test(trimmed)) throw new HttpError(400, "invalid_request", "host must be a SparkPost API base URL without spaces.");
      out.host = trimmed;
    }
    if (!partial && ((apiKey ?? "").trim() === "" || Boolean(whUser) !== Boolean(whPass))) {
      throw new HttpError(400, "invalid_request", "A sparkpost provider needs api_key; webhook_username and webhook_password must be sent together.");
    }

  } else if (kind === "gmail" || kind === "msgraph") {
    const token = opt("access_token", 4096, "access_token must be at most 4096 characters.");
    const userId = opt("user_id", 253, "user_id must be at most 253 characters.");
    if (token !== undefined) out.creds.access_token = token;
    if (userId !== undefined) out.creds.user_id = userId.trim();
    const host = strField(v, "host");
    if (host !== undefined) {
      const trimmed = host.trim();
      if ([...trimmed].length > 253 || /[ \t\r\n]/.test(trimmed)) throw new HttpError(400, "invalid_request", "host must be an API base URL without spaces.");
      out.host = trimmed;
    }
    if (!partial && (token ?? "").trim() === "") {
      throw new HttpError(400, "invalid_request", "A gmail or msgraph provider needs access_token; user_id (the mailbox) and host (an API base-URL override) are optional.");
    }
  } else if (kind === "mailersend") {
    const apiKey = opt("api_key", 512, "api_key must be at most 512 characters.");
    if (apiKey !== undefined) out.creds.api_key = apiKey;
    const host = strField(v, "host");
    if (host !== undefined) {
      const trimmed = host.trim();
      if ([...trimmed].length > 253 || /[ \t\r\n]/.test(trimmed)) throw new HttpError(400, "invalid_request", "host must be a MailerSend API base URL without spaces.");
      out.host = trimmed;
    }
    if (!partial && (apiKey ?? "").trim() === "") {
      throw new HttpError(400, "invalid_request", "A mailersend provider needs api_key; host is an optional API base-URL override.");
    }
  } else if (kind === "acs") {
    const accessKey = opt("access_key", 512, "access_key must be at most 512 characters.");
    const senderAddress = opt("sender_address", 320, "sender_address must be at most 320 characters.");
    if (accessKey !== undefined) out.creds.access_key = accessKey;
    if (senderAddress !== undefined) out.creds.sender_address = senderAddress.trim();
    const host = strField(v, "host");
    if (host !== undefined) {
      const trimmed = host.trim();
      if ([...trimmed].length > 253 || /[ \t\r\n]/.test(trimmed)) throw new HttpError(400, "invalid_request", "host must be an Azure Communication Services resource endpoint without spaces.");
      out.host = trimmed;
    }
    if (!partial && ((accessKey ?? "").trim() === "" || (host ?? "").trim() === "")) {
      throw new HttpError(400, "invalid_request", "An acs provider needs access_key and host (the Azure Communication Services resource endpoint); sender_address is optional.");
    }
  } else if (kind === "sendgrid") {
    const apiKey = opt("api_key", 512, "api_key must be at most 512 characters.");
    const publicKey = opt("public_key", 1024, "public_key must be at most 1024 characters.");
    if (apiKey !== undefined) out.creds.api_key = apiKey;
    if (publicKey !== undefined) out.creds.public_key = publicKey;
    const host = strField(v, "host");
    if (host !== undefined) {
      const trimmed = host.trim();
      if ([...trimmed].length > 253 || /[ \t\r\n]/.test(trimmed)) throw new HttpError(400, "invalid_request", "host must be a SendGrid API base URL without spaces.");
      out.host = trimmed;
    }
    if (!partial && (apiKey ?? "").trim() === "") {
      throw new HttpError(400, "invalid_request", "A sendgrid provider needs api_key; public_key and host are optional.");
    }
  } else if (kind === "resend") {
    const apiKey = opt("api_key", 512, "api_key must be at most 512 characters.");
    const signingKey = opt("signing_key", 512, "signing_key must be at most 512 characters.");
    if (apiKey !== undefined) out.creds.api_key = apiKey;
    if (signingKey !== undefined) out.creds.signing_key = signingKey;
    const host = strField(v, "host");
    if (host !== undefined) {
      const trimmed = host.trim();
      if ([...trimmed].length > 253 || /[ \t\r\n]/.test(trimmed)) throw new HttpError(400, "invalid_request", "host must be a Resend API base URL without spaces.");
      out.host = trimmed;
    }
    if (!partial && (apiKey ?? "").trim() === "") {
      throw new HttpError(400, "invalid_request", "A resend provider needs api_key; signing_key and host are optional.");
    }
  } else if (kind === "direct") {
    const helo = strField(v, "helo");
    if (helo !== undefined) {
      if ([...helo.trim()].length > 255) throw new HttpError(400, "invalid_request", "helo must be at most 255 characters.");
      out.helo = helo.trim();
    }
  } else if (kind === "cloudflare") {
    const apiToken = opt("api_token", 512, "api_token must be at most 512 characters.");
    const accountId = opt("account_id", 128, "account_id must be at most 128 characters.");
    const whUser = opt("webhook_username", 512, "webhook_username must be at most 512 characters.");
    const whPass = opt("webhook_password", 512, "webhook_password must be at most 512 characters.");
    if (apiToken !== undefined) out.creds.api_token = apiToken;
    if (accountId !== undefined) out.creds.account_id = accountId.trim();
    if (whUser !== undefined) out.creds.webhook_username = whUser;
    if (whPass !== undefined) out.creds.webhook_password = whPass;
    const host = strField(v, "host");
    if (host !== undefined) {
      const trimmed = host.trim();
      if ([...trimmed].length > 253 || /[ \t\r\n]/.test(trimmed)) throw new HttpError(400, "invalid_request", "host must be a Cloudflare API base URL without spaces.");
      out.host = trimmed;
    }
    if (!partial && ((apiToken ?? "").trim() === "" || (accountId ?? "").trim() === "" || /[ \t\r\n/]/.test(accountId ?? "") || Boolean(whUser) !== Boolean(whPass))) {
      throw new HttpError(400, "invalid_request", "A cloudflare provider needs api_token and account_id; webhook_username and webhook_password must be sent together.");
    }
  } else if (kind === "scaleway") {
    const apiKey = opt("api_key", 512, "api_key must be at most 512 characters.");
    const whUser = opt("webhook_username", 512, "webhook_username must be at most 512 characters.");
    const whPass = opt("webhook_password", 512, "webhook_password must be at most 512 characters.");
    if (apiKey !== undefined) out.creds.api_key = apiKey;
    const projId = opt("project_id", 128, "project_id must be at most 128 characters.");
    if (projId !== undefined) out.creds.project_id = projId.trim();
    const region = strField(v, "region");
    if (region !== undefined) {
      if ([...region.trim()].length > 64 || /[ \t\r\n/]/.test(region.trim())) throw new HttpError(400, "invalid_request", "region must be a Scaleway region such as fr-par.");
      out.region = region.trim();
    }
    if (whUser !== undefined) out.creds.webhook_username = whUser;
    if (whPass !== undefined) out.creds.webhook_password = whPass;
    const host = strField(v, "host");
    if (host !== undefined) {
      const trimmed = host.trim();
      if ([...trimmed].length > 253 || /[ \t\r\n]/.test(trimmed)) throw new HttpError(400, "invalid_request", "host must be a Scaleway TEM API base URL without spaces.");
      out.host = trimmed;
    }
    if (!partial && ((apiKey ?? "").trim() === "" || (projId ?? "").trim() === "" || Boolean(whUser) !== Boolean(whPass))) {
      throw new HttpError(400, "invalid_request", "A scaleway provider needs api_key and project_id; webhook_username and webhook_password must be sent together.");
    }

  } else if (kind === "smtp") {
    const host = strField(v, "host");
    if (host !== undefined) {
      const trimmed = host.trim();
      if ([...trimmed].length > 253 || /[ \t\r\n]/.test(trimmed)) throw new HttpError(400, "invalid_request", "host must be a hostname or IP without spaces.");
      out.host = trimmed;
    }
    const port = field(v, "port");
    if (port !== undefined) {
      if (typeof port !== "number" || !Number.isInteger(port) || port < 1 || port > 65535) {
        throw new HttpError(400, "invalid_request", partial ? "port must be between 1 and 65535." : "An smtp provider needs a host; port must be 1-65535 and security one of starttls, tls or none.");
      }
      out.port = port;
    }
    const security = strField(v, "security");
    if (security !== undefined) {
      const sec = security.trim().toLowerCase();
      if (sec !== "starttls" && sec !== "tls" && sec !== "none") {
        throw new HttpError(400, "invalid_request", partial ? "security must be starttls, tls or none." : "An smtp provider needs a host; port must be 1-65535 and security one of starttls, tls or none.");
      }
      out.security = sec;
    }
    const helo = strField(v, "helo");
    if (helo !== undefined) {
      if ([...helo.trim()].length > 255) throw new HttpError(400, "invalid_request", "helo must be at most 255 characters.");
      out.helo = helo.trim();
    }
    const username = opt("username", 512, "username must be at most 512 characters.");
    const password = opt("password", 512, "password must be at most 512 characters.");
    if (username !== undefined) out.creds.username = username;
    if (password !== undefined) out.creds.password = password;
    if (!partial && (out.host ?? "") === "") {
      throw new HttpError(400, "invalid_request", "An smtp provider needs a host; port must be 1-65535 and security one of starttls, tls or none.");
    }
  }
  return out;
}

export interface ParsedInboundRoute {
  name?: string; position?: number; enabled?: boolean;
  conditions?: S["InboundRouteConditions"]; action?: S["InboundRouteAction"]; actionConfig?: S["InboundRouteActionConfig"];
}

export const ROUTE_CONDITION_KEYS = ["recipient", "sender", "sender_domain", "subject_contains", "header"];

/** Validates a create (existing undefined) or partial update the way the Go handler does. */
export function parseInboundRoute(s: ProjectStore, v: unknown, existing: S["InboundRoute"] | undefined): ParsedInboundRoute {
  if (!isObj(v)) throw new HttpError(400, "invalid_json", "The request body is not valid inbound route JSON.");
  const partial = existing !== undefined;
  const out: ParsedInboundRoute = {};
  const nameRaw = field(v, "name");
  if (nameRaw !== undefined) {
    if (typeof nameRaw !== "string" || nameRaw.trim() === "" || [...nameRaw.trim()].length > 120) throw new HttpError(400, "invalid_request", "name must be between 1 and 120 characters.");
    out.name = nameRaw.trim();
  }
  const posRaw = field(v, "position");
  if (posRaw !== undefined) {
    if (typeof posRaw !== "number" || !Number.isInteger(posRaw)) throw new HttpError(400, "invalid_request", "position must be an integer.");
    out.position = posRaw;
  }
  const enabledRaw = field(v, "enabled");
  if (enabledRaw !== undefined) {
    if (typeof enabledRaw !== "boolean") throw new HttpError(400, "invalid_request", "enabled must be a boolean.");
    out.enabled = enabledRaw;
  }
  const condRaw = field(v, "conditions");
  if (condRaw !== undefined) {
    if (!isObj(condRaw)) throw new HttpError(400, "invalid_request", "conditions must be a JSON object.");
    for (const k of Object.keys(condRaw)) {
      if (!ROUTE_CONDITION_KEYS.includes(k)) throw new HttpError(400, "invalid_request", `conditions has an unknown condition: ${k}.`);
    }
    const cond: S["InboundRouteConditions"] = {};
    for (const k of ["recipient", "sender"] as const) {
      const x = field(condRaw, k);
      if (x !== undefined) {
        if (typeof x !== "string" || !MAILBOX_RE.test(x.trim())) throw new HttpError(400, "invalid_request", `conditions.${k} must be an email address.`);
        cond[k] = x.trim().toLowerCase();
      }
    }
    const dom = field(condRaw, "sender_domain");
    if (dom !== undefined) {
      if (typeof dom !== "string" || !/^[a-z0-9.-]+$/i.test(dom.trim()) || dom.includes("@")) throw new HttpError(400, "invalid_request", "conditions.sender_domain must be a domain name.");
      cond.sender_domain = dom.trim().toLowerCase();
    }
    const subj = field(condRaw, "subject_contains");
    if (subj !== undefined) {
      if (typeof subj !== "string" || [...subj].length > 200) throw new HttpError(400, "invalid_request", "conditions.subject_contains must be at most 200 characters.");
      cond.subject_contains = subj;
    }
    const hdr = field(condRaw, "header");
    if (hdr !== undefined) {
      if (!isObj(hdr)) throw new HttpError(400, "invalid_request", "conditions.header must be an object.");
      for (const k of Object.keys(hdr)) {
        if (k !== "name" && k !== "value_contains") throw new HttpError(400, "invalid_request", `conditions.header has an unknown field: ${k}.`);
      }
      const hn = field(hdr, "name");
      const hv = field(hdr, "value_contains");
      if (typeof hn !== "string" || hn.trim() === "" || /[\s:]/.test(hn)) throw new HttpError(400, "invalid_request", "conditions.header.name is required.");
      if (hv !== undefined && typeof hv !== "string") throw new HttpError(400, "invalid_request", "conditions.header.value_contains must be a string.");
      cond.header = hv === undefined ? { name: hn.trim() } : { name: hn.trim(), value_contains: hv };
    }
    out.conditions = cond;
  }
  const actionRaw = field(v, "action");
  if (actionRaw !== undefined) {
    if (actionRaw !== "webhook" && actionRaw !== "store" && actionRaw !== "drop" && actionRaw !== "forward") throw new HttpError(400, "invalid_request", "action must be webhook, store, drop or forward.");
    out.action = actionRaw;
  }
  const cfgRaw = field(v, "action_config");
  if (cfgRaw !== undefined) {
    if (!isObj(cfgRaw)) throw new HttpError(400, "invalid_request", "action_config must be a JSON object.");
    for (const k of Object.keys(cfgRaw)) {
      if (k !== "endpoint_id" && k !== "forward_to") throw new HttpError(400, "invalid_request", `action_config has an unknown field: ${k}.`);
    }
    const eid = field(cfgRaw, "endpoint_id");
    if (eid !== undefined && typeof eid !== "string") throw new HttpError(400, "invalid_request", "action_config.endpoint_id must be a string.");
    const fwd = field(cfgRaw, "forward_to");
    if (fwd !== undefined && (typeof fwd !== "string" || !MAILBOX_RE.test(fwd.trim()))) throw new HttpError(400, "invalid_request", "action_config.forward_to must be an email address of at most 320 characters.");
    out.actionConfig = {};
    if (typeof eid === "string" && eid.trim() !== "") out.actionConfig.endpoint_id = eid.trim();
    if (typeof fwd === "string" && fwd.trim() !== "") out.actionConfig.forward_to = fwd.trim().toLowerCase();
  }
  const action = out.action ?? existing?.action;
  const cfg = out.actionConfig ?? existing?.action_config ?? {};
  if (!partial && action === undefined) throw new HttpError(400, "invalid_request", "action must be webhook, store, drop or forward.");
  if (!partial && out.name === undefined) throw new HttpError(400, "invalid_request", "name must be between 1 and 120 characters.");
  if (action === "webhook") {
    if (cfg.forward_to) throw new HttpError(400, "invalid_request", "action_config.forward_to is only valid for the forward action.");
    if (!cfg.endpoint_id) throw new HttpError(400, "invalid_request", "action_config.endpoint_id is required for the webhook action.");
    if (!s.endpoints.some((e) => e.id === cfg.endpoint_id)) throw new HttpError(400, "invalid_request", "action_config.endpoint_id must be a webhook endpoint in this project.");
  } else if (action === "forward") {
    if (cfg.endpoint_id) throw new HttpError(400, "invalid_request", "action_config.endpoint_id is only valid for the webhook action.");
    if (!cfg.forward_to) throw new HttpError(400, "invalid_request", "action_config.forward_to is required for the forward action.");
  } else if (action !== undefined) {
    if (cfg.endpoint_id) throw new HttpError(400, "invalid_request", "action_config.endpoint_id is only valid for the webhook action.");
    if (cfg.forward_to) throw new HttpError(400, "invalid_request", "action_config.forward_to is only valid for the forward action.");
  }
  return out;
}

export type InboundSourceCreds = { password?: string; oauth_client_id?: string; oauth_client_secret?: string; oauth_refresh_token?: string; oauth_provider?: string; api_key?: string; signing_secret?: string; access_key_id?: string; secret_access_key?: string; region?: string; topic_arn?: string; bucket_name?: string; signing_key?: string; public_key?: string; webhook_username?: string; webhook_password?: string; access_token?: string; mailbox_id?: string; account_id?: string; folder?: string; move_to_folder?: string; delete_after?: boolean; mapper_json?: string };

export function inboundSourceOut(s: ProjectStore, src: S["InboundSource"]): S["InboundSource"] {
  const c = s.inboundSourceCreds.get(src.id);
  const push = src.type === "push";
  return { ...src, credentials_set: push ? false : Boolean(c?.password || c?.api_key || c?.signing_secret || c?.access_key_id || c?.secret_access_key || c?.region || c?.signing_key || c?.public_key || c?.webhook_username || c?.webhook_password || c?.access_token || c?.mailbox_id || c?.account_id) };
}

export interface ParsedInboundSource {
  name?: string; type?: S["InboundSourceType"]; domainId?: string | null; enabled?: boolean;
  host?: string | null; port?: number; username?: string | null; creds: InboundSourceCreds | null;
}

export const SOURCE_TYPES: readonly string[] = ["push", "smtp", "provider", "imap", "ses", "mailgun", "postmark", "sendgrid", "jmap", "graph", "gmail", "webhook"];

/** Validates a create (existing undefined) or partial update the way the Go handler does. */
export function parseInboundSource(s: ProjectStore, v: unknown, existing: S["InboundSource"] | undefined): ParsedInboundSource {
  if (!isObj(v)) throw new HttpError(400, "invalid_json", "The request body is not valid inbound source JSON.");
  const partial = existing !== undefined;
  const nameRaw = field(v, "name");
  if (nameRaw !== undefined && typeof nameRaw !== "string") throw new HttpError(400, "invalid_json", "The request body is not valid inbound source JSON.");
  const name = typeof nameRaw === "string" ? nameRaw.trim() : undefined;
  const typeRaw = field(v, "type");
  if (typeRaw !== undefined && typeof typeRaw !== "string") throw new HttpError(400, "invalid_json", "The request body is not valid inbound source JSON.");
  const type = typeof typeRaw === "string" ? typeRaw.trim().toLowerCase() : undefined;
  if (type !== undefined && !SOURCE_TYPES.includes(type)) throw new HttpError(400, "invalid_request", "name and a type of push, smtp, provider, imap, ses, mailgun, postmark, sendgrid, jmap, graph, gmail or webhook are required.");
  if (!partial && (name === undefined || name === "" || [...(name ?? "")].length > 120 || type === undefined)) {
    throw new HttpError(400, "invalid_request", "name and a type of push, smtp, provider, imap, ses, mailgun, postmark, sendgrid, jmap, graph, gmail or webhook are required.");
  }
  if (partial && name !== undefined && (name === "" || [...name].length > 120)) {
    throw new HttpError(400, "invalid_request", "name must be non-blank and at most 120 characters.");
  }
  const checkedType: S["InboundSourceType"] | undefined =
    type === "push" || type === "smtp" || type === "provider" || type === "imap" || type === "ses" || type === "mailgun" || type === "postmark" || type === "sendgrid" || type === "jmap" || type === "graph" || type === "gmail" || type === "webhook" ? type : undefined;
  const kind = existing?.type ?? checkedType;
  const out: ParsedInboundSource = { creds: null };
  if (name !== undefined) out.name = name;
  if (checkedType !== undefined) out.type = checkedType;
  // Domain: absent keeps, "" unbinds, anything else must name a domain in this project.
  const domainRaw = field(v, "domain_id");
  if (domainRaw !== undefined) {
    if (typeof domainRaw !== "string") throw new HttpError(400, "invalid_json", "The request body is not valid inbound source JSON.");
    const domainId = domainRaw.trim();
    if (domainId !== "" && !s.domains.some((d) => d.id === domainId)) throw new HttpError(400, "invalid_request", "domain_id must name a domain in this project.");
    out.domainId = domainId === "" ? null : domainId;
  }
  const enabled = field(v, "enabled");
  if (enabled !== undefined) {
    if (typeof enabled !== "boolean") throw new HttpError(400, "invalid_json", "The request body is not valid inbound source JSON.");
    out.enabled = enabled;
  }
  const hostRaw = field(v, "host");
  if (hostRaw !== undefined) {
    if (typeof hostRaw !== "string") throw new HttpError(400, "invalid_json", "The request body is not valid inbound source JSON.");
    const host = hostRaw.trim();
    if ([...host].length > 253) throw new HttpError(400, "invalid_request", partial ? "host must be a hostname or IP without spaces." : "host and username are too long.");
    if (/[ \t\r\n]/.test(host)) throw new HttpError(400, "invalid_request", "host must be a hostname or IP without spaces.");
    out.host = host === "" ? null : host;
  }
  const mergedHost = hostRaw !== undefined ? out.host : (existing?.host ?? null);
  if (kind === "imap" && !mergedHost) {
    throw new HttpError(400, "invalid_request", "An imap source needs a host.");
  }
  const port = field(v, "port");
  if (port !== undefined) {
    if (typeof port !== "number" || !Number.isInteger(port) || port < 1 || port > 65535) throw new HttpError(400, "invalid_request", "port must be between 1 and 65535.");
    out.port = port;
  }
  const usernameRaw = field(v, "username");
  if (usernameRaw !== undefined) {
    if (typeof usernameRaw !== "string") throw new HttpError(400, "invalid_json", "The request body is not valid inbound source JSON.");
    const username = usernameRaw.trim();
    if ([...username].length > 512) throw new HttpError(400, "invalid_request", partial ? "username must be at most 512 characters." : "host and username are too long.");
    out.username = username === "" ? null : username;
  }
  const credsRaw = field(v, "credentials");
  if (credsRaw !== undefined) {
    if (kind === "push") throw new HttpError(400, "invalid_request", "A push source authenticates with its generated token; credentials do not apply.");
    if (!isObj(credsRaw)) throw new HttpError(400, "invalid_json", "The request body is not valid inbound source JSON.");
    const creds: InboundSourceCreds = {};
    for (const k of ["password", "oauth_client_id", "oauth_client_secret", "oauth_refresh_token", "oauth_provider", "api_key", "signing_secret", "access_key_id", "secret_access_key", "region", "topic_arn", "bucket_name", "signing_key", "public_key", "webhook_username", "webhook_password", "access_token", "mailbox_id", "account_id", "folder", "move_to_folder", "mapper_json"] as const) {
      const raw = field(credsRaw, k);
      if (raw === undefined) continue;
      const cap = k === "oauth_refresh_token" || k === "access_token" ? 4096 : k === "mapper_json" ? 8192 : k === "public_key" ? 1024 : 512;
      if (typeof raw !== "string" || [...raw].length > cap) throw new HttpError(400, "invalid_request", "Each credential must be at most 512 characters.");
      creds[k] = k === "oauth_provider" ? raw.trim().toLowerCase() : raw;
    }
    const delAfter = field(credsRaw, "delete_after");
    if (delAfter !== undefined) {
      if (typeof delAfter !== "boolean") throw new HttpError(400, "invalid_request", "delete_after must be a boolean.");
      creds.delete_after = delAfter;
    }
    out.creds = creds;
  }
  if (kind === "ses" && (!partial || credsRaw !== undefined)) {
    const merged = { ...(existing ? s.inboundSourceCreds.get(existing.id) : {}), ...out.creds };
    const bucket = merged.bucket_name?.trim();
    const topic = merged.topic_arn?.trim();
    if (!merged.access_key_id || !merged.secret_access_key ||
      (merged.region && (!/^[a-z0-9][a-z0-9-]{0,30}$/.test(merged.region) || merged.region.endsWith("-"))) ||
      (bucket && (!/^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$/.test(bucket) || bucket.includes("..") || /^\d+\.\d+\.\d+\.\d+$/.test(bucket))) ||
      (topic && !/^arn:aws(-[a-z-]+)?:sns:[a-z0-9-]+:[0-9]{12}:[a-zA-Z0-9_-]+(\.fifo)?$/.test(topic))) {
      throw new HttpError(400, "invalid_request", "Check the SES credentials, region, SNS topic ARN and S3 bucket name.");
    }
    out.creds = merged;
  }
  if (kind === "imap") {
    const mergedUsername = usernameRaw !== undefined ? out.username : (existing?.username ?? null);
    if (!mergedUsername) {
      throw new HttpError(400, "invalid_request", "An imap source needs a username (the mailbox address to sign in as).");
    }
    const imapCredsValid = (c: InboundSourceCreds | undefined) =>
      !!c && (c.oauth_provider === undefined || c.oauth_provider === "" || c.oauth_provider === "google" || c.oauth_provider === "microsoft") &&
      (c.oauth_refresh_token ? !!(c.oauth_client_id && c.oauth_client_secret) : !!c.password);
    if (!partial) {
      if (!imapCredsValid(out.creds ?? undefined)) {
        throw new HttpError(400, "invalid_request", "An imap source needs a non-empty credentials.password, or oauth_client_id, oauth_client_secret and oauth_refresh_token (password/client fields at most 512 characters, refresh token at most 4096).");
      }
    } else if (credsRaw !== undefined) {
      // Merge onto the stored blob like the Go handler: omitted
      // fields keep their current values.
      const stored = existing ? (s.inboundSourceCreds.get(existing.id) ?? {}) : {};
      const merged = { ...stored, ...out.creds };
      if (!imapCredsValid(merged)) {
        throw new HttpError(400, "invalid_request", "An imap source needs a non-empty credentials.password, or oauth_client_id, oauth_client_secret and oauth_refresh_token (password/client fields at most 512 characters, refresh token at most 4096).");
      }
      out.creds = merged;
    }
  }
  if (kind === "jmap") {
    if (!mergedHost) {
      throw new HttpError(400, "invalid_request", "A jmap source needs a host (the JMAP server base URL, e.g. https://mail.example.com).");
    }
    if (!/^https:\/\//i.test(mergedHost)) {
      throw new HttpError(400, "invalid_request", "A jmap source host must be an https:// base URL; cleartext JMAP is refused.");
    }
    const mergedUsername = usernameRaw !== undefined ? out.username : (existing?.username ?? null);
    const jmapCredsValid = (c: InboundSourceCreds | undefined) =>
      !!c && (!!c.access_token || (!!c.password && !!mergedUsername)) && !/[ \t\r\n]/.test(c.mailbox_id ?? "") && !/[ \t\r\n]/.test(c.account_id ?? "");
    if (!partial) {
      if (!jmapCredsValid(out.creds ?? undefined)) {
        throw new HttpError(400, "invalid_request", "A jmap source needs a non-empty credentials.access_token, or credentials.password together with a username (token at most 4096 characters, password at most 512).");
      }
    } else if (credsRaw !== undefined) {
      const stored = existing ? (s.inboundSourceCreds.get(existing.id) ?? {}) : {};
      const merged = { ...stored, ...out.creds };
      if (!jmapCredsValid(merged)) {
        throw new HttpError(400, "invalid_request", "A jmap source needs a non-empty credentials.access_token, or credentials.password together with a username (token at most 4096 characters, password at most 512).");
      }
      out.creds = merged;
    }
  }
  if (kind === "graph") {
    if (mergedHost && !/^https:\/\//i.test(mergedHost)) {
      throw new HttpError(400, "invalid_request", "A graph source host must be an https:// base URL when set; cleartext Graph endpoints are refused.");
    }
    const graphValid = (c: InboundSourceCreds | undefined) => !!c && !!c.access_token;
    if (!partial) {
      if (!graphValid(out.creds ?? undefined)) {
        throw new HttpError(400, "invalid_request", "A graph source needs a non-empty credentials.access_token (at most 4096 characters).");
      }
    } else if (credsRaw !== undefined) {
      const stored = existing ? (s.inboundSourceCreds.get(existing.id) ?? {}) : {};
      const merged = { ...stored, ...out.creds };
      if (!graphValid(merged)) {
        throw new HttpError(400, "invalid_request", "A graph source needs a non-empty credentials.access_token (at most 4096 characters).");
      }
      out.creds = merged;
    }
  }
  if (kind === "gmail") {
    if (mergedHost && !/^https:\/\//i.test(mergedHost)) {
      throw new HttpError(400, "invalid_request", "A gmail source host must be an https:// base URL when set; cleartext Gmail endpoints are refused.");
    }
    const gmailValid = (c: InboundSourceCreds | undefined) => !!c && !!c.access_token;
    if (!partial) {
      if (!gmailValid(out.creds ?? undefined)) {
        throw new HttpError(400, "invalid_request", "A gmail source needs a non-empty credentials.access_token (at most 4096 characters).");
      }
    } else if (credsRaw !== undefined) {
      const stored = existing ? (s.inboundSourceCreds.get(existing.id) ?? {}) : {};
      const merged = { ...stored, ...out.creds };
      if (!gmailValid(merged)) {
        throw new HttpError(400, "invalid_request", "A gmail source needs a non-empty credentials.access_token (at most 4096 characters).");
      }
      out.creds = merged;
    }
  }
  if (kind === "webhook") {
    const mapperValid = (c: InboundSourceCreds | undefined) => {
      if (!c?.mapper_json) return false;
      try {
        const parsed: unknown = JSON.parse(c.mapper_json);
        if (typeof parsed !== "object" || parsed === null || Array.isArray(parsed)) return false;
        // SAFETY: parsed is a non-array object checked above; only raw/from/to are read, defensively.
        const m = parsed as { raw?: unknown; from?: unknown; to?: unknown };
        return typeof m === "object" && m !== null && !Array.isArray(m) && (typeof m.raw === "string" ? m.raw !== "" : typeof m.from === "string" && typeof m.to === "string");
      } catch {
        return false;
      }
    };
    if (!partial) {
      if (!mapperValid(out.creds ?? undefined)) {
        throw new HttpError(400, "invalid_request", "A webhook source needs a valid credentials.mapper_json mapping (raw, or from+to paths).");
      }
    } else if (credsRaw !== undefined) {
      const stored = existing ? (s.inboundSourceCreds.get(existing.id) ?? {}) : {};
      const merged = { ...stored, ...out.creds };
      if (!mapperValid(merged)) {
        throw new HttpError(400, "invalid_request", "A webhook source needs a valid credentials.mapper_json mapping (raw, or from+to paths).");
      }
      out.creds = merged;
    }
  }
  if (kind === "mailgun") {
    if (!partial) {
      if (!out.creds?.signing_key) {
        throw new HttpError(400, "invalid_request", "A mailgun source needs a non-empty signing_key (at most 512 characters).");
      }
    } else if (credsRaw !== undefined) {
      // Merge onto the stored blob like the Go handler.
      const stored = existing ? (s.inboundSourceCreds.get(existing.id) ?? {}) : {};
      const merged = { ...stored, ...out.creds };
      if (!merged.signing_key) {
        throw new HttpError(400, "invalid_request", "A mailgun source needs a non-empty signing_key (at most 512 characters).");
      }
      out.creds = merged;
    }
  }
  if (kind === "postmark") {
    const pairValid = (c: InboundSourceCreds | undefined) => !c || ((!c.webhook_username) === (!c.webhook_password));
    if (!partial) {
      if (!pairValid(out.creds ?? undefined)) {
        throw new HttpError(400, "invalid_request", "A postmark source's webhook_username and webhook_password must be sent together (each at most 512 characters), or both omitted for no Basic Auth.");
      }
    } else if (credsRaw !== undefined) {
      const stored = existing ? (s.inboundSourceCreds.get(existing.id) ?? {}) : {};
      const merged = { ...stored, ...out.creds };
      if (!pairValid(merged)) {
        throw new HttpError(400, "invalid_request", "A postmark source's webhook_username and webhook_password must be sent together (each at most 512 characters), or both empty for no Basic Auth.");
      }
      out.creds = merged;
    }
  }
  if (kind === "sendgrid") {
    // Mirrors the Go merge: public_key merges onto the stored blob and a
    // non-empty value must parse as an ECDSA P-256 public key.
    const validKey = isValidSendgridKey;
    if (!partial) {
      if (out.creds?.public_key && !validKey(out.creds.public_key)) {
        throw new HttpError(400, "invalid_request", "A sendgrid source's public_key must be an ECDSA P-256 public key (base64 DER or PEM) of at most 1024 characters.");
      }
    } else if (credsRaw !== undefined) {
      const stored = existing ? (s.inboundSourceCreds.get(existing.id) ?? {}) : {};
      const merged = { ...stored, ...out.creds };
      if (merged.public_key && !validKey(merged.public_key)) {
        throw new HttpError(400, "invalid_request", "A sendgrid source's public_key must be an ECDSA P-256 public key (base64 DER or PEM) of at most 1024 characters.");
      }
      out.creds = merged;
    }
  }
  return out;
}

export const isValidSendgridKey = (raw: string) => {
  try {
    const pem = raw.trim().startsWith("-----BEGIN")
      ? raw
      : `-----BEGIN PUBLIC KEY-----\n${(raw.match(/.{1,64}/g) ?? []).join("\n")}\n-----END PUBLIC KEY-----`;
    const key = createPublicKey(pem);
    // SAFETY: asymmetricKeyDetails is curve info only for EC keys; the
    // asymmetricKeyType check short-circuits non-EC keys first.
    return key.asymmetricKeyType === "ec" && (key.asymmetricKeyDetails as { namedCurve?: string } | undefined)?.namedCurve === "prime256v1";
  } catch {
    return false;
  }
};

export const invalidBlocks = (msg: string): never => {
  throw new HttpError(400, "invalid_blocks", msg);
};

export const parseVerdict = (v: string) => (v.toUpperCase() === "PASS" ? "pass" : v.toUpperCase() === "FAIL" ? "fail" : "none");

export const stripSpaces = (v: string) => v.replaceAll(" ", "");

export const normSmsPeer = (x: string) => x.replace(/[\s\-().]/g, "").toLowerCase();

export const postureStateOf = (self: boolean, ext: boolean): S["PostureStatus"] => (self && ext ? "hybrid" : ext ? "external" : self ? "self_hosted" : "disabled");

export function newSourceToken() {
  const token = `ins_${randomBytes(24).toString("base64url")}`;
  return { token, prefix: token.slice(0, 8) };
}

export const runes = (s: string) => [...s].length;
export const MIB = 1024 * 1024;

export function templateSubject(v: unknown, msg: string): string {
  if (typeof v !== "string" || v.trim() === "" || runes(v) > 998 || v.includes("\n") || v.includes("\r")) {
    throw new HttpError(400, "invalid_request", msg);
  }
  return v;
}

export function templatePart(v: unknown, presentMsg: string): string | undefined {
  if (v === undefined || v === null) return undefined;
  if (typeof v !== "string") throw new HttpError(400, "invalid_json", presentMsg);
  if (Buffer.byteLength(v) > MIB) throw new HttpError(400, "invalid_request", "html and text may each be at most 1 MiB.");
  return v;
}

/** A template body after create/update validation: null parts are absent. */
export interface TemplateParts {
  subject: string;
  html: string | null;
  text: string | null;
  blocks: S["TemplateBlock"][] | null;
}

export const BLOCK_TYPES = new Set(["heading", "paragraph", "button", "image", "divider", "spacer", "columns"]);

/** Mirrors the server's blocks shape check (known types/props, 200 entries,
 *  256 KiB). Returns the blocks to store, or null for null/empty. */
export function templateBlocks(v: unknown): S["TemplateBlock"][] | null {
  if (v === undefined || v === null) return null;
  const bad = invalidBlocks;
  if (!Array.isArray(v)) return bad("blocks must be an array of {type, props} objects.");
  if (v.length > 200) return bad("blocks may have at most 200 entries.");
  if (Buffer.byteLength(JSON.stringify(v)) > 256 * 1024) return bad("blocks may be at most 256 KiB of JSON.");
  const out: S["TemplateBlock"][] = [];
  for (const item of v) {
    if (!isObj(item)) return bad("blocks must be an array of {type, props} objects.");
    for (const k of Object.keys(item)) {
      if (k !== "type" && k !== "props") return bad("blocks entries carry only type and props.");
    }
    const type = field(item, "type");
    if (typeof type !== "string" || !BLOCK_TYPES.has(type)) return bad("block type must be one of heading, paragraph, button, image, divider, spacer, columns.");
    const props = field(item, "props");
    if (props !== undefined && props !== null && !isObj(props)) return bad("block props must be an object.");
    const clean: S["TemplateBlockProps"] = {};
    for (const [k, val] of Object.entries(isObj(props) ? props : {})) {
      if (k === "text" || k === "url" || k === "alt" || k === "left" || k === "right") {
        if (typeof val !== "string") return bad(`block ${k} must be a string.`);
        clean[k] = val;
      } else if (k === "align") {
        if (val !== "left" && val !== "center" && val !== "right") return bad("block align must be left, center, or right.");
        clean.align = val;
      } else if (k === "level") {
        if (val !== 1 && val !== 2) return bad("block level must be 1 or 2.");
        clean.level = val;
      } else if (k === "height") {
        if (typeof val !== "number" || !Number.isInteger(val) || val < 8 || val > 80) return bad("block height must be an integer from 8 to 80.");
        clean.height = val;
      } else {
        return bad(`unknown block property ${k}.`);
      }
    }
    // SAFETY: type was checked against BLOCK_TYPES above, which is exactly the generated enum.
    out.push({ type: type as S["TemplateBlock"]["type"], props: clean });
  }
  return out.length > 0 ? out : null;
}

export function createTemplateParts(body: unknown): TemplateParts & { name: string } {
  if (!isObj(body)) throw new HttpError(400, "invalid_json", "The request body is not valid template JSON.");
  const name = field(body, "name");
  if (typeof name !== "string" || runes(name) < 1 || runes(name) > 120) throw new HttpError(400, "invalid_request", "name must be 1 to 120 characters.");
  const subject = templateSubject(field(body, "subject"), "subject is required, one line, at most 998 characters.");
  const html = templatePart(field(body, "html"), "The request body is not valid template JSON.");
  const text = templatePart(field(body, "text"), "The request body is not valid template JSON.");
  if (!html && !text) throw new HttpError(400, "invalid_template", "Send html, text, or both.");
  if (malformedTemplate([subject, html, text])) throw new HttpError(400, "invalid_template", "The subject or a body contains a malformed {{placeholder}}.");
  return { name, subject, html: html || null, text: text || null, blocks: templateBlocks(field(body, "blocks")) };
}

/** Merge a PATCH body over the current version; omitted fields inherit, "" clears a part. */
export function updateTemplateParts(body: unknown, cur: TemplateVersionRecord): TemplateParts {
  if (!isObj(body)) throw new HttpError(400, "invalid_json", "The request body is not valid template JSON.");
  const has = (k: string) => field(body, k) !== undefined;
  if (!has("subject") && !has("html") && !has("text") && !has("blocks")) throw new HttpError(400, "invalid_request", "Send at least one of subject, html, text or blocks.");
  const subject = has("subject") ? templateSubject(field(body, "subject"), "subject must be one line, at most 998 characters, and not empty.") : cur.subject;
  const htmlRaw = templatePart(field(body, "html"), "The request body is not valid template JSON.");
  const textRaw = templatePart(field(body, "text"), "The request body is not valid template JSON.");
  const next: TemplateParts = {
    subject,
    html: has("html") ? (htmlRaw || null) : cur.html,
    text: has("text") ? (textRaw || null) : cur.text,
    // Omitted keeps, explicit null/[] clears, an array replaces.
    blocks: has("blocks") ? templateBlocks(field(body, "blocks")) : (cur.blocks ?? null),
  };
  if (malformedTemplate([next.subject, next.html, next.text])) throw new HttpError(400, "invalid_template", "The subject or a body contains a malformed {{placeholder}}.");
  if (next.subject.trim() === "" || (!next.html && !next.text)) {
    throw new HttpError(400, "invalid_template", "The update would leave the template without a subject or any body. Send html, text, or both.");
  }
  return next;
}

export function newVersion(parts: TemplateParts, version: number): TemplateVersionRecord {
  return {
    version,
    subject: parts.subject,
    format: "html",
    html: parts.html,
    text: parts.text,
    blocks: parts.blocks,
    variables: templateVariables([parts.subject, parts.html, parts.text]),
    created_at: iso(Date.now()),
  };
}

export function versionNumber(body: unknown): number {
  const v = isObj(body) ? field(body, "version") : undefined;
  if (v === undefined || v === null) return 0;
  if (typeof v !== "number" || !Number.isInteger(v) || v < 0) throw new HttpError(400, "invalid_request", "version must be a positive version number.");
  return v;
}

/** Mirrors GET/PUT /v1/me/preferences: closed key set, partial merge. */
// Preferences are bucketed by the herald_mock_prefs cookie (default
// bucket when absent) so a test that flips locale/theme/density cannot
// leak them into parallel workers sharing the default signed-in bucket.
export const prefsBuckets = new Map<string, S["Preferences"]>();
export function prefsFor(req: IncomingMessage): S["Preferences"] {
  const key = cookieValue(req, "herald_mock_prefs") ?? "";
  let prefs = prefsBuckets.get(key);
  if (!prefs) {
    prefs = { theme: "system", density: "comfortable", timezone: "", locale: "", ui_prefs: {} };
    prefsBuckets.set(key, prefs);
  }
  return prefs;
}

const ALLOWED_UI_PREF_KEYS = new Set([
  "overview_sections",
  "pinned_nav",
  "hidden_nav",
  "accent",
  "default_range",
  "saved_email_filters",
]);

export function preferencesUpdate(body: unknown, myPreferences: S["Preferences"]): S["Preferences"] {
  if (!isObj(body)) throw new HttpError(400, "invalid_request", "Preferences must be a JSON object.");
  const theme = field(body, "theme");
  const density = field(body, "density");
  const timezone = field(body, "timezone");
  if (theme !== undefined && theme !== "system" && theme !== "light" && theme !== "dark") {
    throw new HttpError(400, "invalid_request", "theme must be system, light or dark.");
  }
  if (density !== undefined && density !== "comfortable" && density !== "compact") {
    throw new HttpError(400, "invalid_request", "density must be comfortable or compact.");
  }
  if (timezone !== undefined) {
    if (typeof timezone !== "string") throw new HttpError(400, "invalid_request", "timezone must be an IANA name such as Europe/Prague, or empty.");
    if (timezone !== "") {
      try {
        const probe = new Intl.DateTimeFormat("en-US", { timeZone: timezone });
        void probe;
      } catch {
        throw new HttpError(400, "invalid_request", "timezone must be an IANA name such as Europe/Prague, or empty.");
      }
    }
    myPreferences.timezone = timezone;
  }
  const locale = field(body, "locale");
  if (locale !== undefined && locale !== "" && locale !== "en" && locale !== "cs") {
    throw new HttpError(400, "invalid_request", "locale must be en or cs, or empty.");
  }
  if (theme === "system" || theme === "light" || theme === "dark") myPreferences.theme = theme;
  if (density === "comfortable" || density === "compact") myPreferences.density = density;
  if (locale === "" || locale === "en" || locale === "cs") myPreferences.locale = locale;
  const uiPrefs = field(body, "ui_prefs");
  if (uiPrefs !== undefined) {
    if (!isObj(uiPrefs)) throw new HttpError(400, "invalid_request", "ui_prefs must be a JSON object.");
    const merged = new Map<string, unknown>(Object.entries(myPreferences.ui_prefs ?? {}));
    for (const [k, v] of Object.entries(uiPrefs)) {
      if (!ALLOWED_UI_PREF_KEYS.has(k)) throw new HttpError(400, "invalid_request", `unknown ui_prefs key: ${k}`);
      merged.set(k, v);
    }
    const nextPrefs = Object.fromEntries(merged);
    if (new TextEncoder().encode(JSON.stringify(nextPrefs)).byteLength > 32768) {
      throw new HttpError(400, "invalid_request", "ui_prefs exceeds the 32 KiB limit.");
    }
    myPreferences.ui_prefs = nextPrefs;
  }
  return myPreferences;
}


export const EMAIL_RE = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;
export const validRate = (v: unknown) => v === undefined || (typeof v === "number" && v > 0 && v <= 1);
/** The signed-in user the auth endpoints return, with the projects this browser session can open. */
export const authMe = (user: S["Me"]["user"], req: IncomingMessage): S["Me"] => ({ user, projects: projectsForSession(req) });

// Personal projects are per-browser-session in the mock, even though their
// stores necessarily live in the dev server's one process. The cookie keeps
// a bootstrap e2e context in its own fresh-instance world instead of leaking
// the project into every parallel fixture session.
export function ensurePersonalProject(name: string): ProjectStore {
  // The server caps the implicit base at 48 so numeric suffixes stay inside
  // the API's 63-character slug rule, and the display name at 120 runes.
  const base = (slugifyProjectName(name) || "personal").slice(0, 48).replace(/-+$/g, "");
  const suffix = "'s project";
  const keep = Math.max(0, 120 - [...suffix].length);
  const trimmed = name.trim();
  const projectName = trimmed === "" ? "Personal project" : [...trimmed].slice(0, keep).join("").trimEnd() + suffix;
  for (let i = 1; i <= 20; i++) {
    const slug = i === 1 ? base : `${base}-${i}`;
    if (stores.has(slug)) continue;
    return addProject(slug, projectName, { member: false, role: "owner" });
  }
  throw new HttpError(503, "unavailable", "Could not provision the personal project.");
}

export function personalProjectFor(req: IncomingMessage): ProjectStore | undefined {
  const slug = cookieValue(req, "herald_mock_personal");
  return slug === undefined ? undefined : stores.get(slug);
}

// Projects explicitly created inside a personal-project session belong to
// that session's fresh-instance world too, without becoming part of the
// default fixture every other browser context sees.
export const personalExtraProjects = new Map<string, Set<string>>();
export function personalSessionSlugs(personal: ProjectStore): Set<string> {
  const out = new Set([personal.project.slug]);
  for (const slug of personalExtraProjects.get(personal.project.slug) ?? []) {
    if (stores.has(slug)) out.add(slug);
  }
  return out;
}

export function projectsForSession(req: IncomingMessage): S["Project"][] {
  const personal = personalProjectFor(req);
  if (!personal) return me.projects;
  return [...personalSessionSlugs(personal)].map((slug) => stores.get(slug)?.project).filter((p) => p !== undefined);
}

export function canOpenProject(req: IncomingMessage, slug: string): boolean {
  const personal = personalProjectFor(req);
  if (personal) return personalSessionSlugs(personal).has(slug);
  return me.projects.some((p) => p.slug === slug);
}

export function canAdminProject(req: IncomingMessage, slug: string): boolean {
  const personal = personalProjectFor(req);
  if (personal) return personalSessionSlugs(personal).has(slug);
  const role = me.projects.find((p) => p.slug === slug)?.role;
  return role === "owner" || role === "admin";
}

export function assertProjectAdmin(req: IncomingMessage, slug: string) {
  if (!canOpenProject(req, slug)) throw new HttpError(404, "not_found", "There is no project with that slug.");
  if (!canAdminProject(req, slug)) throw new HttpError(403, "forbidden", "Your membership in that project does not have the admin role.");
}

export function requireCurrentProjectAdmin(req: IncomingMessage): ProjectStore {
  const current = storeFor(req);
  if (!canAdminProject(req, current.project.slug)) throw new HttpError(403, "forbidden", "This API key does not have the projects:admin scope.");
  return current;
}

export function personalCookie(slug: string) {
  return `herald_mock_personal=${slug}; Path=/; SameSite=Lax`;
}

export type Route = [
  method: string,
  pattern: RegExp,
  handler: (
    m: string[],
    req: IncomingMessage,
    url: URL,
  ) => Promise<[number, unknown, string?, Record<string, string | string[]>?]> | [number, unknown, string?, Record<string, string | string[]>?],
];

/** Mock TOTP fixtures: the confirm code and recovery codes the dialog flow expects. */
export const MOCK_TOTP_SECRET = "JBSWY3DPEHPK3PXQ";
export const MOCK_TOTP_CODE = "123456";
export const MOCK_RECOVERY_CODES = ["K7P2Q-9X4MR", "M3T8W-5K6JN", "P9X4M-R7K2Q", "W5K6J-N3T8M", "X4MRK-7P2Q9", "5K6JNM-3T8W", "7P2Q9K-4MRX4", "3T8WM5-K6JN9"];
export const mockTotpEnabled = (req: IncomingMessage) => cookieValue(req, "herald_mock_state") === "totp";
// totpout is the pre-login twin of totp: the account has TOTP on but no session yet.
export const mockTotpAccount = (req: IncomingMessage) => mockTotpEnabled(req) || cookieValue(req, "herald_mock_state") === "totpout";
export const mockTotpCodeOK = (code: string) => code === MOCK_TOTP_CODE || MOCK_RECOVERY_CODES.includes(code.trim().toUpperCase());
// The signed-in fixture carries no CSRF cookie; only enforce the echo once one exists.
export const mockCsrfOK = (req: IncomingMessage) => {
  const cookie = cookieValue(req, "herald_csrf");
  return !cookie || req.headers["x-herald-csrf"] === cookie;
};
export const mockTotpStateHeaders = (enabled: boolean) => ({
  "set-cookie": [
    "herald_session=mock-session; Path=/; HttpOnly; SameSite=Lax",
    "herald_csrf=mock-csrf; Path=/; SameSite=Strict",
    enabled ? "herald_mock_state=totp; Path=/; SameSite=Lax" : "herald_mock_state=; Path=/; Max-Age=0",
  ],
});
/** Mock sessions for the Security dialog; revoking mutates this list like the other stores. */
export const MOCK_CURRENT_SESSION = "ses_mockCurrent1";
export const mockSessions = {
  current: [
    { id: MOCK_CURRENT_SESSION, created_at: iso(Date.now() - 2 * 60 * 60_000), last_seen_at: iso(Date.now() - 5 * 60_000), expires_at: iso(Date.now() + 29 * 24 * 60 * 60_000), current: true, ip_address: "203.0.113.7", user_agent: "Mock browser" },
    { id: "ses_mockOther12", created_at: iso(Date.now() - 2 * 24 * 60 * 60_000), last_seen_at: iso(Date.now() - 26 * 60 * 60_000), expires_at: iso(Date.now() + 27 * 24 * 60 * 60_000), current: false, ip_address: null, user_agent: null },
  ] satisfies S["SessionInfo"][],
};
export const mockRequireSignedIn = (req: IncomingMessage) => {
  const state = cookieValue(req, "herald_mock_state");
  if (state === "bootstrap") throw new HttpError(401, "bootstrap_required", "This instance has no users yet; create the first account.");
  if (state === "out" || state === "totpout") throw new HttpError(401, "unauthorized", "Sign in to continue.");
};

/** validTopicName in internal/api/audience.go, messages included. */
export function namedField(v: unknown, key: string): string {
  const raw = isObj(v) ? field(v, key) : undefined;
  const name = typeof raw === "string" ? raw.trim() : "";
  if ([...name].length === 0 || [...name].length > 120) throw new HttpError(400, "invalid_request", "name must be between 1 and 120 characters.");
  return name;
}

/** parseSegmentDefinition in internal/api/audience.go. */
export function segmentDefinition(v: unknown): S["SegmentDefinition"] {
  if (v === undefined || v === null) throw new HttpError(400, "invalid_request", "definition is required.");
  if (!isObj(v) || Array.isArray(v)) throw new HttpError(400, "invalid_request", "definition must be a JSON object.");
  for (const key of Object.keys(v)) {
    if (key !== "email_contains" && key !== "properties" && key !== "topic" && key !== "event") {
      throw new HttpError(400, "invalid_request", `definition has an unknown condition: ${key}.`);
    }
  }
  const emailContains = field(v, "email_contains");
  if (emailContains !== undefined && emailContains !== null && typeof emailContains !== "string") {
    throw new HttpError(400, "invalid_request", "definition is not valid.");
  }
  if (typeof emailContains === "string" && [...emailContains].length > 200) {
    throw new HttpError(400, "invalid_request", "definition.email_contains must be at most 200 characters.");
  }
  const properties: S["SegmentDefinition"]["properties"] = {};
  const rawProps = field(v, "properties");
  if (rawProps !== undefined && rawProps !== null) {
    if (!isObj(rawProps) || Array.isArray(rawProps)) throw new HttpError(400, "invalid_request", "definition.properties must be an object of conditions.");
    for (const [key, cond] of Object.entries(rawProps)) {
      if (!isObj(cond) || Array.isArray(cond)) throw new HttpError(400, "invalid_request", `definition.properties.${key} needs exactly one of equals or exists.`);
      let hasEquals = false;
      let hasExists = false;
      const out: NonNullable<NonNullable<S["SegmentDefinition"]["properties"]>[string]> = {};
      for (const [op, val] of Object.entries(cond)) {
        if (op === "equals") {
          hasEquals = true;
          if (val === null) throw new HttpError(400, "invalid_request", `definition.properties.${key}.equals must not be null.`);
          out.equals = val;
        } else if (op === "exists") {
          hasExists = true;
          if (typeof val !== "boolean") throw new HttpError(400, "invalid_request", `definition.properties.${key}.exists must be true or false.`);
          out.exists = val;
        } else {
          throw new HttpError(400, "invalid_request", `definition.properties.${key} has an unknown operator: ${op}.`);
        }
      }
      if (hasEquals === hasExists) throw new HttpError(400, "invalid_request", `definition.properties.${key} needs exactly one of equals or exists.`);
      properties[key] = out;
    }
  }
  let topic: S["SegmentDefinition"]["topic"];
  const rawTopic = field(v, "topic");
  if (rawTopic !== undefined && rawTopic !== null) {
    if (!isObj(rawTopic)) throw new HttpError(400, "invalid_request", "definition.topic.topic_id is required.");
    const topicId = field(rawTopic, "topic_id");
    if (typeof topicId !== "string" || topicId.trim() === "") throw new HttpError(400, "invalid_request", "definition.topic.topic_id is required.");
    const status = field(rawTopic, "status");
    if (status !== "subscribed" && status !== "unsubscribed") {
      throw new HttpError(400, "invalid_request", "definition.topic.status must be subscribed or unsubscribed.");
    }
    topic = { topic_id: topicId, status };
  }
  let event: NonNullable<S["SegmentDefinition"]["event"]> | undefined;
  const rawEvent = field(v, "event");
  if (rawEvent !== undefined && rawEvent !== null) {
    if (!isObj(rawEvent)) throw new HttpError(400, "invalid_request", "definition.event.type is required (at most 100 characters).");
    const eventType = field(rawEvent, "type");
    if (typeof eventType !== "string" || eventType.trim() === "" || [...eventType].length > 100) {
      throw new HttpError(400, "invalid_request", "definition.event.type is required (at most 100 characters).");
    }
    const withinDays = field(rawEvent, "within_days");
    if (withinDays !== undefined && withinDays !== null) {
      if (typeof withinDays !== "number" || !Number.isInteger(withinDays) || withinDays < 1 || withinDays > 3650) {
        throw new HttpError(400, "invalid_request", "definition.event.within_days must be between 1 and 3650.");
      }
      event = { type: eventType, within_days: withinDays };
    } else {
      event = { type: eventType };
    }
  }
  return {
    ...(typeof emailContains === "string" && emailContains !== "" ? { email_contains: emailContains } : {}),
    ...(Object.keys(properties).length > 0 ? { properties } : {}),
    ...(topic ? { topic } : {}),
    ...(event ? { event } : {}),
  };
}

export const appEventName = /^[a-z][a-z0-9_]*(\.[a-z0-9_]+)+$/;
export function validAppEventName(name: string): boolean {
  if ([...name].length < 3 || [...name].length > 100 || !appEventName.test(name)) return false;
  return !["email.", "inbound.", "contact.", "broadcast.", "webhook.", "domain."].some((p) => name.startsWith(p));
}

export function mailbox(v: unknown): string | null {
  if (typeof v !== "string") return null;
  const box = v.trim().toLowerCase();
  if (box === "" || [...box].length > 320) return null;
  const inner = box.replace(/^.*<([^<>]+)>$/, "$1").trim();
  return /^[^@\s]+@[^@\s]+$/.test(inner) ? inner : null;
}

export function triggerFilter(v: unknown) {
  if (v === undefined || v === null) return {};
  if (!isObj(v) || Array.isArray(v)) throw new HttpError(400, "invalid_request", "filter must be a JSON object.");
  return v;
}


export type MockOrg = { id: string; name: string; role: "owner" | "admin" | "member"; created_at: string; monthly_message_limit?: number; personal?: string; members: { user_id: string; name: string; email: string; role: "owner" | "admin" | "member"; joined_at: string }[]; projects: { id: string; slug: string; name: string; created_at: string }[] };

/** Organizations created inside a personal-project session stay in that session world, like its projects. */
export function orgsForSession(req: IncomingMessage): MockOrg[] {
  const personal = personalProjectFor(req);
  if (personal) return mockOrgs.filter((o) => o.personal === personal.project.slug);
  return mockOrgs.filter((o) => o.personal === undefined);
}

export function orgForSession(req: IncomingMessage, id: string): MockOrg {
  const org = orgsForSession(req).find((o) => o.id === id);
  if (!org) throw new HttpError(404, "organization_not_found", "No such organization.");
  return org;
}

export function orgDetail(org: MockOrg) {
  const { personal: _personal, ...rest } = org;
  return rest;
}

/** A known account by email, across the seeded project stores — the mock's UserByEmail. */
export function knownUser(email: string): { user_id: string; name: string; email: string } | null {
  if (email === me.user.email.toLowerCase()) return { user_id: me.user.id, name: me.user.name, email: me.user.email };
  for (const s of stores.values()) {
    const m = s.members.find((x) => x.email.toLowerCase() === email);
    if (m) return { user_id: m.id, name: m.name, email: m.email };
  }
  return null;
}

export const seedStamp = iso(Date.now() - 200 * 86_400_000);
export const orgMember = (email: string, role: MockOrg["role"]): MockOrg["members"][number] => {
  const u = knownUser(email);
  if (!u) throw new Error(`seeded org member ${email} is not a known mock user`);
  return { ...u, role, joined_at: seedStamp };
};
// Seeded organization grouping both fixture projects (mirrors the real API's detail shape).
export const mockOrgs: MockOrg[] = [
  {
    id: "org_SeedAcmeOrg1",
    name: "Acme Agency",
    role: "owner",
    created_at: seedStamp,
    members: [orgMember("sam.ortiz@example.com", "owner"), orgMember("priya.nair@example.com", "admin"), orgMember("tom.becker@example.net", "member")],
    projects: me.projects.map((p) => ({ id: p.id, slug: p.slug, name: p.name, created_at: p.created_at })),
  },
];
