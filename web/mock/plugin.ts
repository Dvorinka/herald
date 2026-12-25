// Dev-only mock of the herald API, served by Vite on /v1 so the dashboard runs
// without the Go server. Implements api/openapi.yaml over the fixtures in
// data.ts; mutations change the in-memory store until the dev server restarts.
// Not part of the production build (vite.config.ts only adds it to `serve`,
// and to `preview` when HERALD_MOCK=1 for the e2e smoke).
import { createPublicKey, randomBytes } from "node:crypto";
import type { IncomingMessage, ServerResponse } from "node:http";
import { isIP } from "node:net";

import type { Connect, Plugin } from "vite";

import type { components } from "../src/api/schema";

import { asJsonObject, asJsonValue, type ContactProperties } from "../src/lib/contacts.ts";
import { slugifyProjectName } from "../src/lib/project.ts";

import { acceptInbound, addDomain, addEmail, addProject, attempt, broadcastOut, checkDns, dmarcReports, dmarcSummary, domainInstructions, evaluateInboundRoutes, fanOut, iso, malformedTemplate, me, MissingVariables, newId, projectRecord, removeProject, renderTemplateParts, PUSH_VAPID_PUBLIC_KEY, reprocess, segmentMatches, segmentOut, SES_PROVIDER_ID, settle, SMTP_PROVIDER_ID, stats, stores, templateOut, templateSummary, templateVariables, templateVersion, testDelivery, tlsrptReports, simulateSandboxEmail, type MockVoiceCall, type ProjectStore, type TemplateRecord, type TemplateVersionRecord } from "./data.ts";
import type { SmsBroadcast, SmsMessage, SmsSender, SmsTemplate } from "../src/lib/sms.ts";
import { createVoiceRoutes, normalizeE164 } from "./voice.ts";

type S = components["schemas"];

function digitsOnly(x: string): string {
  return x.replaceAll(" ", "").replaceAll("-", "").replace(/[().]/g, "");
}

function renderSmsMock(body: string, variables: unknown): string {
  const root: object = isObj(variables) ? variables : {};
  return body.replace(/\{\{\s*([A-Za-z_][A-Za-z0-9_]*)\s*\}\}/g, (_m, k: string) => {
    const value = k in root ? Reflect.get(root, k) : undefined;
    if (value === undefined) throw new HttpError(400, "missing_variables", `Send values for: ${k}.`);
    return typeof value === "string" ? value : String(value);
  });
}

const strValue = (v: object, k: string): string => {
  const x = field(v, k);
  return typeof x === "string" ? x : "";
};

const mockE164 = (raw: string): string => raw.replace(/[\s().-]/g, "").replace(/^00/, "+");

class HttpError extends Error {
  readonly status: number;
  readonly code: string;
  constructor(status: number, code: string, message: string) {
    super(message);
    this.status = status;
    this.code = code;
  }
}

function addressView(a: S["InboundAddress"]): S["InboundAddress"] {
  return { ...a, expired: a.expires_at !== null && Date.parse(a.expires_at) <= Date.now() };
}

function send(res: ServerResponse, status: number, body: unknown, type = "application/json", headers?: Record<string, string | string[]>) {
  res.statusCode = status;
  res.setHeader("content-type", type);
  res.setHeader("x-request-id", `req_mock_${Math.random().toString(36).slice(2, 10)}`);
  for (const [name, value] of Object.entries(headers ?? {})) res.setHeader(name, value);
  res.end(type === "application/json" ? JSON.stringify(body) : String(body));
}

function cookieValue(req: IncomingMessage, name: string): string | undefined {
  for (const part of (req.headers.cookie ?? "").split(";")) {
    const [k, ...rest] = part.trim().split("=");
    if (k === name) return rest.join("=");
  }
  return undefined;
}

/** Session cookies the real server sets on bootstrap/login, minus Secure (the mock is http). */
function sessionHeaders() {
  return {
    "set-cookie": [
      "herald_session=mock-session; Path=/; HttpOnly; SameSite=Lax",
      "herald_csrf=mock-csrf; Path=/; SameSite=Strict",
      "herald_mock_state=; Path=/; Max-Age=0",
    ],
  };
}

async function readText(req: IncomingMessage): Promise<string> {
  const chunks: Buffer[] = [];
  for await (const c of req) chunks.push(Buffer.isBuffer(c) ? c : Buffer.from(String(c)));
  return Buffer.concat(chunks).toString("utf8");
}

async function readJson(req: IncomingMessage): Promise<unknown> {
  const text = await readText(req);
  if (text.length === 0) return {};
  try {
    return JSON.parse(text);
  } catch {
    throw new HttpError(400, "invalid_json", "The request body is not valid JSON.");
  }
}

/** Stream cursor key: mock event ids are random, so order by time then id. */
type SandboxOutcome = "delivered" | "delayed" | "bounced" | "complained" | "failed" | "suppressed";
function isSandboxOutcome(v: unknown): v is SandboxOutcome {
  return v === "delivered" || v === "delayed" || v === "bounced" || v === "complained" || v === "failed" || v === "suppressed";
}

const keyOfEvent = (e: S["Event"]) => `${e.created_at}\0${e.id}`;

/** Stable event signature for stream diffing: survives settle regeneration (new ids). */
const sigOfEvent = (e: S["Event"]) => `${e.subject_id}|${e.type}|${e.created_at}`;

function page<T extends { id: string }>(items: T[], url: URL) {
  const limit = Math.min(200, Math.max(1, Number(url.searchParams.get("limit") ?? 50)));
  const cursor = url.searchParams.get("cursor");
  const start = cursor ? items.findIndex((i) => i.id === cursor) + 1 : 0;
  if (cursor && start === 0) throw new HttpError(400, "invalid_cursor", "That cursor does not match a page. Start again without one.");
  const data = items.slice(start, start + limit);
  const last = data.at(-1);
  return { data, next_cursor: start + limit < items.length && last ? last.id : null };
}

const SMS_OPT_OUT = new Set(["STOP", "STOPALL", "UNSUBSCRIBE", "CANCEL", "END", "QUIT"]);
const SMS_OPT_IN = new Set(["START", "UNSTOP", "YES", "SUBSCRIBE"]);

interface SmsInboundKeyword {
  keyword: string | null;
  action: "opt_out" | "opt_in" | "ignored";
}

/** First-token keyword rule, mirroring store.SMSKeywordFor. */
function smsInboundKeyword(body: string): SmsInboundKeyword {
  const first = (body.trim().split(/\s+/)[0] ?? "").replace(/^[^A-Za-z0-9]+|[^A-Za-z0-9]+$/g, "").toUpperCase();
  if (SMS_OPT_OUT.has(first)) return { keyword: first, action: "opt_out" };
  if (SMS_OPT_IN.has(first)) return { keyword: first, action: "opt_in" };
  return { keyword: null, action: "ignored" };
}

function storeFor(req: IncomingMessage): ProjectStore {
  const slug = req.headers["herald-project"];
  if (typeof slug === "string") {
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
function signedOut(req: IncomingMessage): boolean {
  return (req.headers.cookie ?? "").split(";").some((p) => p.trim() === "herald_mock_state=out");
}

const MEMBER_ROLES: readonly string[] = ["owner", "admin", "developer", "viewer"];
const isAdminRole = (role: string): boolean => role === "admin" || role === "owner";

function find<T extends { id: string }>(items: T[], id: string, what: string): T {
  const x = items.find((i) => i.id === id);
  if (!x) throw new HttpError(404, "not_found", `No ${what} with id ${id}.`);
  return x;
}

/** The mailbox inside a stored From value: "Acme <billing@mail.acme.test>" -> "billing@mail.acme.test". */
const mailboxOf = (from: string): string => /<([^<>]+)>\s*$/.exec(from)?.[1]?.trim().toLowerCase() ?? from.trim().toLowerCase();

const domainOf = (from: string): string => {
  const m = mailboxOf(from);
  return m.slice(m.lastIndexOf("@") + 1);
};

const MAILBOX_RE = /^[^@\s]+@[^@\s]+\.[^@\s]+$/;

function mailboxFilter(url: URL, name: "from" | "to"): string | null {
  const raw = url.searchParams.get(name);
  if (raw === null) return null;
  if (!MAILBOX_RE.test(raw)) throw new HttpError(400, "invalid_filter", `${name} must be one valid email address.`);
  return raw.toLowerCase();
}

function domainFilter(url: URL): string | null {
  const raw = url.searchParams.get("domain");
  if (raw === null) return null;
  const domain = raw.trim().toLowerCase().replace(/\.$/, "");
  if (domain === "" || domain.length > 253 || /[\s@/\\<>]/.test(domain)) throw new HttpError(400, "invalid_filter", "domain must be a plain domain name like mail.example.com.");
  return domain;
}

/** The domain part of a stored sender, display name and all. */
function senderDomain(from: string): string {
  const at = from.lastIndexOf("@");
  return at < 0 ? "" : from.slice(at + 1).replace(/>\s*$/, "").trim().toLowerCase();
}

function createdBound(url: URL, name: "after" | "before"): number | null {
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

function dmarcBound(url: URL, name: "from" | "to"): number | null {
  const raw = url.searchParams.get(name);
  if (raw === null) return null;
  const dateOnly = /^\d{4}-\d{2}-\d{2}$/.test(raw);
  const ms = Date.parse(dateOnly ? `${raw}T00:00:00Z` : raw);
  const ok = !Number.isNaN(ms) && (dateOnly ? new Date(ms).toISOString().slice(0, 10) === raw : /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}/.test(raw));
  if (!ok) throw new HttpError(400, "invalid_filter", `${name} must be an RFC 3339 timestamp or YYYY-MM-DD.`);
  return ms;
}

const isObj = (v: unknown): v is object => typeof v === "object" && v !== null;
/** One field of a parsed JSON body, still unchecked. */
const field = (v: object, k: string): unknown => (k in v ? Reflect.get(v, k) : undefined);

const controlledHeaders = new Set(["from", "to", "cc", "bcc", "subject", "date", "message-id", "reply-to", "mime-version", "content-type", "content-transfer-encoding", "dkim-signature"]);

/** SMS from_number rules per kind, mirroring internal/api/sms.go messages. Returns the rejection, or null when valid. */
function smsFromMockError(kind: string, raw: string): string | null {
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
function smsConfigMap(v: unknown): SmsSender["config"] | undefined {
  if (v === undefined || v === null) return undefined;
  if (!isObj(v) || Array.isArray(v)) throw new HttpError(400, "invalid_request", "config must be a JSON object.");
  const out: SmsSender["config"] = {};
  for (const [key, value] of Object.entries(v)) {
    if (value === null || typeof value === "string" || typeof value === "number" || typeof value === "boolean") out[key] = value;
    else throw new HttpError(400, "invalid_request", "config values must be strings, numbers, booleans or null.");
  }
  return out;
}

function smsSenderView(sender: SmsSender): SmsSender {
  const config = { ...sender.config };
  delete config.callback_secret;
  return { ...sender, config, token: undefined };
}

function stringMap(v: unknown): Record<string, string> | undefined {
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
function variablesMap(v: unknown): S["TemplateVariables"] {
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

function parseSend(v: unknown): S["SendEmailRequest"] {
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

function canonicalSend(body: S["SendEmailRequest"]): string {
  return JSON.stringify({
    from: body.from,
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
function renderForSend(s: ProjectStore, id: string, version: number, vars: Record<string, string>, subjectOverride?: string) {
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
function applyTemplate(s: ProjectStore, body: S["SendEmailRequest"]) {
  const r = renderForSend(s, body.template_id ?? "", body.template_version ?? 0, body.variables ?? {}, body.subject);
  if (r.subject.includes("\n") || r.subject.includes("\r") || [...r.subject].length > 998) {
    throw new HttpError(400, "invalid_subject", "The rendered subject must be one line of at most 998 characters.");
  }
  body.subject = r.subject;
  if (r.html !== null) body.html = r.html;
  if (r.text !== null) body.text = r.text;
  body.template_version = r.version;
}

const webhookSecret = () => `whsec_${randomBytes(32).toString("base64")}`;
const apiKeySecret = (mode: S["Mode"] = "live") =>
  `hk_${mode}_${Array.from(randomBytes(32), (b) => "abcdefghijklmnopqrstuvwxyz234567"[b % 32]).join("")}`;

function apiKeyFields(v: unknown): S["CreateApiKeyRequest"] {
  if (!isObj(v)) throw new HttpError(400, "invalid_json", "The request body is not valid API key JSON.");
  const name = field(v, "name");
  const scopes = field(v, "scopes");
  if (typeof name !== "string" || name.trim() === "" || [...name].length > 120) throw new HttpError(400, "invalid_request", "name must be non-blank and at most 120 characters.");
  const valid = ["send", "read", "inbound", "admin", "emails:read", "emails:send", "emails:admin", "domains:read", "domains:write", "providers:read", "providers:admin", "webhooks:read", "webhooks:write", "inbound:read", "inbound:write", "inbound:admin", "contacts:read", "contacts:write", "suppressions:read", "suppressions:write", "templates:read", "templates:write", "templates:send", "events:read", "events:send", "triggers:read", "triggers:write", "broadcasts:read", "broadcasts:write", "stats:read", "search:read", "dmarc:read", "tlsrpt:read", "instance:read", "audit:admin", "settings:admin", "projects:admin", "members:admin", "apikeys:admin", "sms:read", "sms:send", "sms:admin", "push:read", "push:send", "push:write", "verifications:read", "verifications:write", "voice:read", "voice:send", "voice:admin"];
  if (!Array.isArray(scopes) || scopes.length === 0 || scopes.some((s) => typeof s !== "string" || !valid.includes(s))) {
    throw new HttpError(400, "invalid_request", "scopes must be a non-empty list of known legacy or granular scopes.");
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
function suppressionFields(v: unknown): S["CreateSuppressionRequest"] {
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

function addSuppression(store: ProjectStore, body: S["CreateSuppressionRequest"]): S["Suppression"] {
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
function csvRecords(text: string): string[][] {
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

const csvCell = (v: string) => (/[",\n\r]/.test(v) ? `"${v.replaceAll('"', '""')}"` : v);

/** Normalize one contact address the way the Go handler does; null when invalid. */
function contactMailbox(raw: unknown): string | null {
  if (typeof raw !== "string") return null;
  const v = raw.trim().toLowerCase();
  if (v === "" || [...v].length > 320) return null;
  const box = v.replace(/^.*<([^<>]+)>$/, "$1").trim();
  return /^[^@\s]+@[^@\s]+$/.test(box) ? box : null;
}

function contactProperties(v: unknown): ContactProperties {
  if (v === undefined || v === null) return {};
  if (!isObj(v) || Array.isArray(v)) throw new HttpError(400, "invalid_request", "properties must be a JSON object.");
  return asJsonObject(v);
}

/** Validate one contact entry the way the Go handler does; throws HttpError. */
function contactFields(v: unknown) {
  if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
  const email = contactMailbox(field(v, "email_address"));
  if (!email) throw new HttpError(400, "invalid_request", "email_address must be a valid email address.");
  return { email_address: email, properties: contactProperties(field(v, "properties")) };
}

// SAFETY: the generated schema types free-form properties as Record<string, never>; at runtime p is that JSON object.
const asProps = (p: ContactProperties): S["Contact"]["properties"] => p as S["Contact"]["properties"];

function addContact(store: ProjectStore, email: string, properties: ContactProperties): S["Contact"] {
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

function contactEvent(store: ProjectStore, c: S["Contact"], type: string, detail: string) {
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

const suppressionTarget = (s: { address?: string | null; domain?: string | null; type?: string | null }) => {
  if (s.address) {
    if (s.type === "sms" || s.type === "voice" || /^[+\d]/.test(s.address.trim())) {
      return `a:${normalizeE164(s.address) ?? s.address.trim().toLowerCase()}`;
    }
    return `a:${s.address.trim().toLowerCase()}`;
  }
  return `d:${(s.domain ?? "").trim().toLowerCase()}`;
};

function suppressedFor(s: ProjectStore, channel: "email" | "sms" | "voice", target: string): boolean {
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

const suppressionCsvCell = (v: string) => (/[",\n]/.test(v) ? `"${v.replaceAll('"', '""')}"` : v);

function validEventFilter(v: string) {
  if (v === "*" || v === "webhook.test" || v === "webhook.endpoint_disabled") return true;
  const parts = v.split(".");
  if (parts.length !== 2) return false;
  const group = parts[0] ?? "";
  const action = parts[1] ?? "";
  if (group !== "email" && group !== "inbound" && group !== "webhook") return false;
  if (action === "*") return true;
  if (group === "email") return ["scheduled", "queued", "suppression_checked", "sent", "delayed", "delivered", "bounced", "complained", "failed", "suppressed"].includes(action);
  if (group === "inbound") return ["received", "stored", "parsed", "parse_failed", "routed", "route_failed"].includes(action);
  return ["test", "endpoint_disabled"].includes(action);
}

function webhookURL(raw: string): string | null {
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

function endpointOut(ep: S["WebhookEndpoint"]) {
  if (ep.old_secret_expires_at != null && Date.parse(ep.old_secret_expires_at) <= Date.now()) {
    ep.old_secret_expires_at = null;
  }
  ep.inbound_include ??= [];
  return ep;
}

const inboundIncludeValues = ["raw", "parsed", "attachments"];

function endpointFields(v: unknown, partial: boolean): S["UpdateWebhookEndpointRequest"] {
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
  if (!present && partial) throw new HttpError(400, "invalid_request", "At least one of url, events, description or inbound_include is required.");
  if (!partial && (out.url === undefined || out.events === undefined)) throw new HttpError(400, "invalid_request", "url must be http or https and events must not be empty.");
  return out;
}

type ProviderCreds = { access_key_id?: string; secret_access_key?: string; username?: string; password?: string; server_token?: string; message_stream?: string; webhook_username?: string; webhook_password?: string; api_key?: string; signing_key?: string; domain?: string; project_id?: string ; api_token?: string; account_id?: string; access_token?: string; user_id?: string; access_key?: string; sender_address?: string; public_key?: string };

function warmupCap(s: S["DirectWarmupSchedule"]): number {
  const today = new Date().toISOString().slice(0, 10);
  if (today < s.start_date) return 0;
  const days = Math.floor((Date.parse(`${today}T00:00:00Z`) - Date.parse(`${s.start_date}T00:00:00Z`)) / 86_400_000);
  return Math.max(0, Math.min(s.max_cap, s.initial_cap + days * s.daily_increment));
}

function warmupOut(s: S["DirectWarmupSchedule"]): S["DirectWarmupSchedule"] {
  return { ...s, today_cap: warmupCap(s) };
}

const warmupTargetDomain = /^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/;

function parseWarmupFields(v: unknown, existing?: S["DirectWarmupSchedule"]): Partial<S["DirectWarmupSchedule"]> {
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

function warmupValues(initialCap: number, dailyIncrement: number, maxCap: number) {
  if (maxCap < initialCap) throw new HttpError(400, "invalid_request", "max_cap must be at least initial_cap.");
  return { initialCap, dailyIncrement, maxCap };
}

function providerOut(s: ProjectStore, p: S["Provider"]): S["Provider"] {
  const c = s.providerCreds.get(p.id);
  return { ...p, credentials_set: Boolean(c?.access_key_id || c?.secret_access_key || c?.username || c?.password || c?.server_token || c?.webhook_password || c?.api_key || c?.signing_key || c?.project_id || c?.api_token || c?.account_id || c?.access_token || c?.access_key) };
}

function strField(v: object, k: string): string | undefined {
  const raw = field(v, k);
  if (raw === undefined) return undefined;
  if (typeof raw !== "string") throw new HttpError(400, "invalid_json", "The request body is not valid provider JSON.");
  return raw;
}

interface ParsedProvider {
  name?: string; type?: S["ProviderType"]; region?: string; host?: string; port?: number;
  security?: "starttls" | "tls" | "none"; helo?: string; creds: ProviderCreds;
}

/** Validates a create (existing undefined) or partial update the way the Go handler does. */
function parseProvider(v: unknown, existing: S["Provider"] | undefined): ParsedProvider {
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

interface ParsedInboundRoute {
  name?: string; position?: number; enabled?: boolean;
  conditions?: S["InboundRouteConditions"]; action?: S["InboundRouteAction"]; actionConfig?: S["InboundRouteActionConfig"];
}

const ROUTE_CONDITION_KEYS = ["recipient", "sender", "sender_domain", "subject_contains", "header"];

/** Validates a create (existing undefined) or partial update the way the Go handler does. */
function parseInboundRoute(s: ProjectStore, v: unknown, existing: S["InboundRoute"] | undefined): ParsedInboundRoute {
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

type InboundSourceCreds = { password?: string; oauth_client_id?: string; oauth_client_secret?: string; oauth_refresh_token?: string; oauth_provider?: string; api_key?: string; signing_secret?: string; access_key_id?: string; secret_access_key?: string; region?: string; signing_key?: string; public_key?: string; webhook_username?: string; webhook_password?: string; access_token?: string; mailbox_id?: string; account_id?: string; folder?: string; move_to_folder?: string; delete_after?: boolean; mapper_json?: string };

function inboundSourceOut(s: ProjectStore, src: S["InboundSource"]): S["InboundSource"] {
  const c = s.inboundSourceCreds.get(src.id);
  const push = src.type === "push";
  return { ...src, credentials_set: push ? false : Boolean(c?.password || c?.api_key || c?.signing_secret || c?.access_key_id || c?.secret_access_key || c?.region || c?.signing_key || c?.public_key || c?.webhook_username || c?.webhook_password || c?.access_token || c?.mailbox_id || c?.account_id) };
}

interface ParsedInboundSource {
  name?: string; type?: S["InboundSourceType"]; domainId?: string | null; enabled?: boolean;
  host?: string | null; port?: number; username?: string | null; creds: InboundSourceCreds | null;
}

const SOURCE_TYPES: readonly string[] = ["push", "smtp", "provider", "imap", "ses", "mailgun", "postmark", "sendgrid", "jmap", "graph", "gmail", "webhook"];

/** Validates a create (existing undefined) or partial update the way the Go handler does. */
function parseInboundSource(s: ProjectStore, v: unknown, existing: S["InboundSource"] | undefined): ParsedInboundSource {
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
    type === "push" || type === "smtp" || type === "provider" || type === "imap" || type === "ses" || type === "mailgun" || type === "postmark" || type === "sendgrid" || type === "jmap" || type === "graph" || type === "gmail" ? type : undefined;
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
    for (const k of ["password", "oauth_client_id", "oauth_client_secret", "oauth_refresh_token", "oauth_provider", "api_key", "signing_secret", "access_key_id", "secret_access_key", "region", "signing_key", "public_key", "webhook_username", "webhook_password", "access_token", "mailbox_id", "account_id", "folder", "move_to_folder", "mapper_json"] as const) {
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

const isValidSendgridKey = (raw: string) => {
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

const invalidBlocks = (msg: string): never => {
  throw new HttpError(400, "invalid_blocks", msg);
};

const parseVerdict = (v: string) => (v.toUpperCase() === "PASS" ? "pass" : v.toUpperCase() === "FAIL" ? "fail" : "none");

const stripSpaces = (v: string) => v.replaceAll(" ", "");

const normSmsPeer = (x: string) => x.replace(/[\s\-().]/g, "").toLowerCase();

const postureStateOf = (self: boolean, ext: boolean): S["PostureStatus"] => (self && ext ? "hybrid" : ext ? "external" : self ? "self_hosted" : "disabled");

function newSourceToken() {
  const token = `ins_${randomBytes(24).toString("base64url")}`;
  return { token, prefix: token.slice(0, 8) };
}

const runes = (s: string) => [...s].length;
const MIB = 1024 * 1024;

function templateSubject(v: unknown, msg: string): string {
  if (typeof v !== "string" || v.trim() === "" || runes(v) > 998 || v.includes("\n") || v.includes("\r")) {
    throw new HttpError(400, "invalid_request", msg);
  }
  return v;
}

function templatePart(v: unknown, presentMsg: string): string | undefined {
  if (v === undefined || v === null) return undefined;
  if (typeof v !== "string") throw new HttpError(400, "invalid_json", presentMsg);
  if (Buffer.byteLength(v) > MIB) throw new HttpError(400, "invalid_request", "html and text may each be at most 1 MiB.");
  return v;
}

/** A template body after create/update validation: null parts are absent. */
interface TemplateParts {
  subject: string;
  html: string | null;
  text: string | null;
  blocks: S["TemplateBlock"][] | null;
}

const BLOCK_TYPES = new Set(["heading", "paragraph", "button", "image", "divider", "spacer", "columns"]);

/** Mirrors the server's blocks shape check (known types/props, 200 entries,
 *  256 KiB). Returns the blocks to store, or null for null/empty. */
function templateBlocks(v: unknown): S["TemplateBlock"][] | null {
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

function createTemplateParts(body: unknown): TemplateParts & { name: string } {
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
function updateTemplateParts(body: unknown, cur: TemplateVersionRecord): TemplateParts {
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

function newVersion(parts: TemplateParts, version: number): TemplateVersionRecord {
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

function versionNumber(body: unknown): number {
  const v = isObj(body) ? field(body, "version") : undefined;
  if (v === undefined || v === null) return 0;
  if (typeof v !== "number" || !Number.isInteger(v) || v < 0) throw new HttpError(400, "invalid_request", "version must be a positive version number.");
  return v;
}

/** Mirrors GET/PUT /v1/me/preferences: closed key set, partial merge. */
// Preferences are bucketed by the herald_mock_prefs cookie (default
// bucket when absent) so a test that flips locale/theme/density cannot
// leak them into parallel workers sharing the default signed-in bucket.
const prefsBuckets = new Map<string, S["Preferences"]>();
function prefsFor(req: IncomingMessage): S["Preferences"] {
  const key = cookieValue(req, "herald_mock_prefs") ?? "";
  let prefs = prefsBuckets.get(key);
  if (!prefs) {
    prefs = { theme: "system", density: "comfortable", timezone: "", locale: "" };
    prefsBuckets.set(key, prefs);
  }
  return prefs;
}

function preferencesUpdate(body: unknown, myPreferences: S["Preferences"]): S["Preferences"] {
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
  return myPreferences;
}


const EMAIL_RE = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;
const validRate = (v: unknown) => v === undefined || (typeof v === "number" && v > 0 && v <= 1);
/** The signed-in user the auth endpoints return, with the projects this browser session can open. */
const authMe = (user: S["Me"]["user"], req: IncomingMessage): S["Me"] => ({ user, projects: projectsForSession(req) });

// Personal projects are per-browser-session in the mock, even though their
// stores necessarily live in the dev server's one process. The cookie keeps
// a bootstrap e2e context in its own fresh-instance world instead of leaking
// the project into every parallel fixture session.
function ensurePersonalProject(name: string): ProjectStore {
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

function personalProjectFor(req: IncomingMessage): ProjectStore | undefined {
  const slug = cookieValue(req, "herald_mock_personal");
  return slug === undefined ? undefined : stores.get(slug);
}

// Projects explicitly created inside a personal-project session belong to
// that session's fresh-instance world too, without becoming part of the
// default fixture every other browser context sees.
const personalExtraProjects = new Map<string, Set<string>>();
function personalSessionSlugs(personal: ProjectStore): Set<string> {
  const out = new Set([personal.project.slug]);
  for (const slug of personalExtraProjects.get(personal.project.slug) ?? []) {
    if (stores.has(slug)) out.add(slug);
  }
  return out;
}

function projectsForSession(req: IncomingMessage): S["Project"][] {
  const personal = personalProjectFor(req);
  if (!personal) return me.projects;
  return [...personalSessionSlugs(personal)].map((slug) => stores.get(slug)?.project).filter((p) => p !== undefined);
}

function canOpenProject(req: IncomingMessage, slug: string): boolean {
  const personal = personalProjectFor(req);
  if (personal) return personalSessionSlugs(personal).has(slug);
  return me.projects.some((p) => p.slug === slug);
}

function canAdminProject(req: IncomingMessage, slug: string): boolean {
  const personal = personalProjectFor(req);
  if (personal) return personalSessionSlugs(personal).has(slug);
  const role = me.projects.find((p) => p.slug === slug)?.role;
  return role === "owner" || role === "admin";
}

function assertProjectAdmin(req: IncomingMessage, slug: string) {
  if (!canOpenProject(req, slug)) throw new HttpError(404, "not_found", "There is no project with that slug.");
  if (!canAdminProject(req, slug)) throw new HttpError(403, "forbidden", "Your membership in that project does not have the admin role.");
}

function requireCurrentProjectAdmin(req: IncomingMessage): ProjectStore {
  const current = storeFor(req);
  if (!canAdminProject(req, current.project.slug)) throw new HttpError(403, "forbidden", "This API key does not have the projects:admin scope.");
  return current;
}

function personalCookie(slug: string) {
  return `herald_mock_personal=${slug}; Path=/; SameSite=Lax`;
}

type Route = [
  method: string,
  pattern: RegExp,
  handler: (
    m: string[],
    req: IncomingMessage,
    url: URL,
  ) => Promise<[number, unknown, string?, Record<string, string | string[]>?]> | [number, unknown, string?, Record<string, string | string[]>?],
];

/** Mock TOTP fixtures: the confirm code and recovery codes the dialog flow expects. */
const MOCK_TOTP_SECRET = "JBSWY3DPEHPK3PXQ";
const MOCK_TOTP_CODE = "123456";
const MOCK_RECOVERY_CODES = ["K7P2Q-9X4MR", "M3T8W-5K6JN", "P9X4M-R7K2Q", "W5K6J-N3T8M", "X4MRK-7P2Q9", "5K6JNM-3T8W", "7P2Q9K-4MRX4", "3T8WM5-K6JN9"];
const mockTotpEnabled = (req: IncomingMessage) => cookieValue(req, "herald_mock_state") === "totp";
// totpout is the pre-login twin of totp: the account has TOTP on but no session yet.
const mockTotpAccount = (req: IncomingMessage) => mockTotpEnabled(req) || cookieValue(req, "herald_mock_state") === "totpout";
const mockTotpCodeOK = (code: string) => code === MOCK_TOTP_CODE || MOCK_RECOVERY_CODES.includes(code.trim().toUpperCase());
// The signed-in fixture carries no CSRF cookie; only enforce the echo once one exists.
const mockCsrfOK = (req: IncomingMessage) => {
  const cookie = cookieValue(req, "herald_csrf");
  return !cookie || req.headers["x-herald-csrf"] === cookie;
};
const mockTotpStateHeaders = (enabled: boolean) => ({
  "set-cookie": [
    "herald_session=mock-session; Path=/; HttpOnly; SameSite=Lax",
    "herald_csrf=mock-csrf; Path=/; SameSite=Strict",
    enabled ? "herald_mock_state=totp; Path=/; SameSite=Lax" : "herald_mock_state=; Path=/; Max-Age=0",
  ],
});
/** Mock sessions for the Security dialog; revoking mutates this list like the other stores. */
const MOCK_CURRENT_SESSION = "ses_mockCurrent1";
let mockSessions: S["SessionInfo"][] = [
  { id: MOCK_CURRENT_SESSION, created_at: iso(Date.now() - 2 * 60 * 60_000), last_seen_at: iso(Date.now() - 5 * 60_000), expires_at: iso(Date.now() + 29 * 24 * 60 * 60_000), current: true, ip_address: "203.0.113.7", user_agent: "Mock browser" },
  { id: "ses_mockOther12", created_at: iso(Date.now() - 2 * 24 * 60 * 60_000), last_seen_at: iso(Date.now() - 26 * 60 * 60_000), expires_at: iso(Date.now() + 27 * 24 * 60 * 60_000), current: false, ip_address: null, user_agent: null },
];
const mockRequireSignedIn = (req: IncomingMessage) => {
  const state = cookieValue(req, "herald_mock_state");
  if (state === "bootstrap") throw new HttpError(401, "bootstrap_required", "This instance has no users yet; create the first account.");
  if (state === "out" || state === "totpout") throw new HttpError(401, "unauthorized", "Sign in to continue.");
};

/** validTopicName in internal/api/audience.go, messages included. */
function namedField(v: unknown, key: string): string {
  const raw = isObj(v) ? field(v, key) : undefined;
  const name = typeof raw === "string" ? raw.trim() : "";
  if ([...name].length === 0 || [...name].length > 120) throw new HttpError(400, "invalid_request", "name must be between 1 and 120 characters.");
  return name;
}

/** parseSegmentDefinition in internal/api/audience.go. */
function segmentDefinition(v: unknown): S["SegmentDefinition"] {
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

const appEventName = /^[a-z][a-z0-9_]*(\.[a-z0-9_]+)+$/;
function validAppEventName(name: string): boolean {
  if ([...name].length < 3 || [...name].length > 100 || !appEventName.test(name)) return false;
  return !["email.", "inbound.", "contact.", "broadcast.", "webhook.", "domain."].some((p) => name.startsWith(p));
}

function mailbox(v: unknown): string | null {
  if (typeof v !== "string") return null;
  const box = v.trim().toLowerCase();
  if (box === "" || [...box].length > 320) return null;
  const inner = box.replace(/^.*<([^<>]+)>$/, "$1").trim();
  return /^[^@\s]+@[^@\s]+$/.test(inner) ? inner : null;
}

function triggerFilter(v: unknown) {
  if (v === undefined || v === null) return {};
  if (!isObj(v) || Array.isArray(v)) throw new HttpError(400, "invalid_request", "filter must be a JSON object.");
  return v;
}


type MockOrg = { id: string; name: string; role: "owner" | "admin" | "member"; created_at: string; monthly_message_limit?: number; personal?: string; members: { user_id: string; name: string; email: string; role: "owner" | "admin" | "member"; joined_at: string }[]; projects: { id: string; slug: string; name: string; created_at: string }[] };

/** Organizations created inside a personal-project session stay in that session world, like its projects. */
function orgsForSession(req: IncomingMessage): MockOrg[] {
  const personal = personalProjectFor(req);
  if (personal) return mockOrgs.filter((o) => o.personal === personal.project.slug);
  return mockOrgs.filter((o) => o.personal === undefined);
}

function orgForSession(req: IncomingMessage, id: string): MockOrg {
  const org = orgsForSession(req).find((o) => o.id === id);
  if (!org) throw new HttpError(404, "organization_not_found", "No such organization.");
  return org;
}

function orgDetail(org: MockOrg) {
  const { personal: _personal, ...rest } = org;
  return rest;
}

/** A known account by email, across the seeded project stores — the mock's UserByEmail. */
function knownUser(email: string): { user_id: string; name: string; email: string } | null {
  if (email === me.user.email.toLowerCase()) return { user_id: me.user.id, name: me.user.name, email: me.user.email };
  for (const s of stores.values()) {
    const m = s.members.find((x) => x.email.toLowerCase() === email);
    if (m) return { user_id: m.id, name: m.name, email: m.email };
  }
  return null;
}

const seedStamp = iso(Date.now() - 200 * 86_400_000);
const orgMember = (email: string, role: MockOrg["role"]): MockOrg["members"][number] => {
  const u = knownUser(email);
  if (!u) throw new Error(`seeded org member ${email} is not a known mock user`);
  return { ...u, role, joined_at: seedStamp };
};
// Seeded organization grouping both fixture projects (mirrors the real API's detail shape).
const mockOrgs: MockOrg[] = [
  {
    id: "org_SeedAcmeOrg1",
    name: "Acme Agency",
    role: "owner",
    created_at: seedStamp,
    members: [orgMember("sam.ortiz@example.com", "owner"), orgMember("priya.nair@example.com", "admin"), orgMember("tom.becker@example.net", "member")],
    projects: me.projects.map((p) => ({ id: p.id, slug: p.slug, name: p.name, created_at: p.created_at })),
  },
];
const routes: Route[] = [
  // Dev-mock auth state rides in a cookie so parallel e2e workers stay isolated:
  // herald_mock_state=bootstrap|out gates /v1/me; absent means signed in (the
  // fixture default every pre-auth screen test relies on).
  ["GET", /^\/v1\/me$/, (_m, req) => {
    const state = cookieValue(req, "herald_mock_state");
    if (state === "bootstrap") throw new HttpError(401, "bootstrap_required", "This instance has no users yet; create the first account.");
    if (state === "out" || state === "totpout") throw new HttpError(401, "unauthorized", "Sign in to continue.");
    if (state === "totp") return [200, { ...me, user: { ...me.user, totp_enabled: true } }];
    // A signed-in account is never tenantless: the first read provisions its
    // personal project, like the server, and the session carries it onwards.
    if (state === "no-projects") {
      const personal = ensurePersonalProject(me.user.name);
      return [200, { ...me, projects: [personal.project] }, undefined, {
        "set-cookie": [personalCookie(personal.project.slug), "herald_mock_state=; Path=/; Max-Age=0"],
      }];
    }
    return [200, { ...me, projects: projectsForSession(req) }];
  }],
  ["POST", /^\/v1\/auth\/bootstrap$/, async (_m, req) => {
    // Mirrors the server's optional bootstrap token: only when the fixture
    // configures one (herald_mock_bootstrap_token cookie) must the
    // X-Herald-Bootstrap-Token header match it; blank always passes here.
    const requiredBootstrapToken = cookieValue(req, "herald_mock_bootstrap_token");
    if (requiredBootstrapToken && req.headers["x-herald-bootstrap-token"] !== requiredBootstrapToken) {
      throw new HttpError(403, "invalid_bootstrap_token", "Send the bootstrap token in the X-Herald-Bootstrap-Token header.");
    }
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    const rawName = field(v, "name");
    const rawEmail = field(v, "email");
    const rawPassword = field(v, "password");
    const name = typeof rawName === "string" ? rawName.trim() : "";
    const email = typeof rawEmail === "string" ? rawEmail.trim().toLowerCase() : "";
    const password = typeof rawPassword === "string" ? rawPassword : "";
    if (name === "" || [...name].length > 120 || !EMAIL_RE.test(email) || [...password].length < 12 || [...password].length > 1024) {
      throw new HttpError(400, "invalid_request", "name, a valid email and a password of 12 to 1024 characters are required.");
    }
    // The upgrade-guard admin key (Authorization header) is not checked by the mock.
    const personal = ensurePersonalProject(name);
    const headers = sessionHeaders();
    headers["set-cookie"].push(personalCookie(personal.project.slug));
    return [201, { user: { id: "usr_7Hq2", name, email, created_at: "2026-05-20T12:00:00Z", totp_enabled: false }, projects: [personal.project] } satisfies S["Me"], undefined, headers] satisfies [number, unknown, string?, Record<string, string | string[]>?];
  }],
  ["POST", /^\/v1\/auth\/login$/, async (_m, req) => {
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    const rawEmail = field(v, "email");
    const rawPassword = field(v, "password");
    const email = typeof rawEmail === "string" ? rawEmail.trim().toLowerCase() : "";
    const password = typeof rawPassword === "string" ? rawPassword : "";
    if (!EMAIL_RE.test(email) || password.length < 1 || [...password].length > 1024) {
      throw new HttpError(400, "invalid_request", "A valid email and password are required.");
    }
    // Mock fixture: this password always fails, so screens can show the error.
    if (password === "wrong-password") throw new HttpError(401, "invalid_credentials", "That email or password is not right.");
    // With herald_mock_state=totpout the fixture account has TOTP on: login then
    // needs the mock code or a mock recovery code, like the real server.
    if (mockTotpAccount(req)) {
      const code = field(v, "totp_code");
      if (typeof code !== "string" || !mockTotpCodeOK(code)) throw new HttpError(401, "invalid_credentials", "That email or password is not right.");
      return [200, authMe({ ...me.user, email, totp_enabled: true }, req), undefined, mockTotpStateHeaders(true)] satisfies [number, unknown, string?, Record<string, string | string[]>?];
    }
    return [200, authMe({ ...me.user, email }, req), undefined, sessionHeaders()] satisfies [number, unknown, string?, Record<string, string | string[]>?];
  }],
  // SSO mirrors the server's shape: config answers enabled only under the
  // herald_mock_oidc=1 fixture cookie (disabled by default, like an
  // unconfigured instance); login/callback 404 while disabled, and once
  // enabled they land on the dashboard with session cookies — the mock
  // skips the issuer round-trip, so e2e exercises button presence and the
  // landing, not the OAuth exchange (the Go suite covers that).
  ["GET", /^\/v1\/auth\/oidc\/config$/, (_m, req) => {
    return [200, { enabled: cookieValue(req, "herald_mock_oidc") === "1" } satisfies S["OIDCConfig"]];
  }],
  ["GET", /^\/v1\/auth\/oidc\/login$/, (_m, req) => {
    if (cookieValue(req, "herald_mock_oidc") !== "1") throw new HttpError(404, "not_found", "SSO is not configured on this instance.");
    return [302, null, undefined, { location: "/", ...sessionHeaders() }] satisfies [number, unknown, string?, Record<string, string | string[]>?];
  }],
  ["GET", /^\/v1\/auth\/oidc\/callback$/, (_m, req) => {
    if (cookieValue(req, "herald_mock_oidc") !== "1") throw new HttpError(404, "not_found", "SSO is not configured on this instance.");
    return [302, null, undefined, { location: "/", ...sessionHeaders() }] satisfies [number, unknown, string?, Record<string, string | string[]>?];
  }],
  ["POST", /^\/v1\/auth\/logout$/, (_m, req) => {
    // Mirrors the server's double-submit check: the header must echo the cookie.
    if (!req.headers["x-herald-csrf"] || req.headers["x-herald-csrf"] !== cookieValue(req, "herald_csrf")) {
      throw new HttpError(403, "invalid_csrf", "Send the herald_csrf cookie's value in the X-Herald-CSRF header.");
    }
    return [204, null, undefined, {
      "set-cookie": [
        "herald_session=; Path=/; Max-Age=0; HttpOnly",
        "herald_csrf=; Path=/; Max-Age=0",
        "herald_mock_state=out; Path=/; SameSite=Lax",
      ],
    }] satisfies [number, unknown, string?, Record<string, string | string[]>?];
  }],
  ["POST", /^\/v1\/me\/totp$/, (_m, req) => {
    if (!mockCsrfOK(req)) throw new HttpError(403, "invalid_csrf", "Send the herald_csrf cookie's value in the X-Herald-CSRF header.");
    if (mockTotpEnabled(req)) throw new HttpError(409, "totp_enabled", "Authenticator sign-in is already on for this account.");
    return [200, { secret: MOCK_TOTP_SECRET, otpauth_url: `otpauth://totp/herald:${me.user.email}?secret=${MOCK_TOTP_SECRET}&issuer=herald&digits=6&period=30` }];
  }],
  ["POST", /^\/v1\/me\/totp\/confirm$/, async (_m, req) => {
    if (!mockCsrfOK(req)) throw new HttpError(403, "invalid_csrf", "Send the herald_csrf cookie's value in the X-Herald-CSRF header.");
    if (mockTotpEnabled(req)) throw new HttpError(409, "totp_enabled", "Authenticator sign-in is already on for this account.");
    const v = await readJson(req);
    const code = isObj(v) ? field(v, "code") : undefined;
    if (code !== MOCK_TOTP_CODE) throw new HttpError(400, "invalid_totp_code", "That code is not right. Check the time on your authenticator app and try again.");
    return [200, { recovery_codes: [...MOCK_RECOVERY_CODES] }, undefined, mockTotpStateHeaders(true)] satisfies [number, unknown, string?, Record<string, string | string[]>?];
  }],
  ["POST", /^\/v1\/me\/totp\/recovery-codes$/, async (_m, req) => {
    if (!mockCsrfOK(req)) throw new HttpError(403, "invalid_csrf", "Send the herald_csrf cookie's value in the X-Herald-CSRF header.");
    if (!mockTotpEnabled(req)) throw new HttpError(409, "totp_not_enabled", "Authenticator sign-in is not on for this account.");
    const v = await readJson(req);
    const code = isObj(v) ? field(v, "code") : undefined;
    if (typeof code !== "string" || !mockTotpCodeOK(code)) throw new HttpError(400, "invalid_totp_code", "That code is not right.");
    return [200, { recovery_codes: [...MOCK_RECOVERY_CODES] }];
  }],
  ["DELETE", /^\/v1\/me\/totp$/, async (_m, req) => {
    if (!mockCsrfOK(req)) throw new HttpError(403, "invalid_csrf", "Send the herald_csrf cookie's value in the X-Herald-CSRF header.");
    if (!mockTotpEnabled(req)) throw new HttpError(409, "totp_not_enabled", "Authenticator sign-in is not on for this account.");
    const v = await readJson(req);
    const code = isObj(v) ? field(v, "code") : undefined;
    if (typeof code !== "string" || !mockTotpCodeOK(code)) throw new HttpError(400, "invalid_totp_code", "That code is not right.");
    return [204, null, undefined, mockTotpStateHeaders(false)] satisfies [number, unknown, string?, Record<string, string | string[]>?];
  }],
  ["GET", /^\/v1\/me\/sessions$/, (_m, req) => {
    mockRequireSignedIn(req);
    return [200, { sessions: [...mockSessions] } satisfies S["SessionListResponse"]];
  }],
  ["DELETE", /^\/v1\/me\/sessions\/([^/]+)$/, (m, req) => {
    mockRequireSignedIn(req);
    if (!mockCsrfOK(req)) throw new HttpError(403, "invalid_csrf", "Send the herald_csrf cookie's value in the X-Herald-CSRF header.");
    const id = m[1];
    if (!mockSessions.some((s) => s.id === id)) throw new HttpError(404, "not_found", "There is no session with that id for this account.");
    mockSessions = mockSessions.filter((s) => s.id !== id);
    if (id === MOCK_CURRENT_SESSION) {
      return [204, null, undefined, {
        "set-cookie": [
          "herald_session=; Path=/; Max-Age=0; HttpOnly",
          "herald_csrf=; Path=/; Max-Age=0",
          "herald_mock_state=out; Path=/; SameSite=Lax",
        ],
      }] satisfies [number, unknown, string?, Record<string, string | string[]>?];
    }
    return [204, null];
  }],
  ["POST", /^\/v1\/me\/sessions\/revoke-others$/, (_m, req) => {
    mockRequireSignedIn(req);
    if (!mockCsrfOK(req)) throw new HttpError(403, "invalid_csrf", "Send the herald_csrf cookie's value in the X-Herald-CSRF header.");
    const revoked = mockSessions.filter((s) => !s.current).length;
    mockSessions = mockSessions.filter((s) => s.current);
    return [200, { revoked } satisfies S["RevokeOtherSessionsResponse"]];
  }],
  ["PUT", /^\/v1\/me\/password$/, async (_m, req) => {
    mockRequireSignedIn(req);
    if (!mockCsrfOK(req)) throw new HttpError(403, "invalid_csrf", "Send the herald_csrf cookie's value in the X-Herald-CSRF header.");
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    const current = field(v, "current_password");
    const next = field(v, "new_password");
    if (current !== "correct horse battery") throw new HttpError(401, "invalid_current_password", "That current password is not right.");
    if (typeof next !== "string" || [...next].length < 12 || [...next].length > 1024) throw new HttpError(400, "invalid_request", "The new password must be 12 to 1024 characters.");
    // Like the server, a password change revokes every other session.
    mockSessions = mockSessions.filter((s) => s.current);
    return [204, null];
  }],
  ["GET", /^\/v1\/me\/preferences$/, (_m, req) => [200, prefsFor(req)]],
  ["PUT", /^\/v1\/me\/preferences$/, async (_m, req) => [200, preferencesUpdate(await readJson(req), prefsFor(req))]],
  ["GET", /^\/v1\/instance\/health$/, () => [200, { status: "healthy", version: "1.7.0", workers: { running: 4, total: 4 }, queue_depth: 12, oldest_job_seconds: 3 } satisfies S["InstanceHealth"]]],
  ["GET", /^\/v1\/instance\/posture$/, (_m, req) => {
    const s = storeFor(req);
    const outTypes = [...new Set(s.providers.map((p) => p.type))];
    const hasOutSelf = outTypes.some((kind) => kind === "direct" || kind === "smtp");
    const hasOutExt = outTypes.some((kind) => kind !== "direct" && kind !== "smtp");
    const outExt = outTypes.filter((kind) => kind !== "direct" && kind !== "smtp");
    const inTypes = [...new Set(s.inboundSources.filter((src) => src.enabled).map((src) => src.type))];
    const hasInSelf = inTypes.some((kind) => kind === "push" || kind === "smtp" || kind === "webhook");
    const hasInExt = inTypes.some((kind) => kind !== "push" && kind !== "smtp" && kind !== "webhook");
    const smsKinds = [...new Set(s.smsSenders.filter((x) => x.enabled).map((x) => x.kind))];
    const hasSmsSelf = smsKinds.includes("android");
    const hasSmsExt = smsKinds.some((k) => k !== "android");
    const pushKinds = [...new Set(s.pushSenders.filter((x) => x.enabled).map((x) => x.kind))];
    const hasPushSelf = pushKinds.some((k) => k === "gotify");
    const hasPushExt = pushKinds.some((k) => k !== "gotify");
    const voiceKinds = [...new Set(s.voiceSenders.filter((x) => x.enabled).map((x) => x.kind))];
    const voiceExtLabels: string[] = [];
    let hasVoiceSelf = false;
    for (const kind of voiceKinds) {
      if (kind === "twilio") voiceExtLabels.push("api.twilio.com");
      else if (kind === "telnyx") voiceExtLabels.push("api.telnyx.com");
      else if (kind === "plivo") voiceExtLabels.push("api.plivo.com");
      else if (kind === "http") {
        const sender = s.voiceSenders.find((x) => x.kind === "http" && x.enabled);
        const endpoint = sender?.config?.endpoint;
        let host = "";
        try {
          host = endpoint ? new URL(endpoint).hostname : "";
        } catch {
          host = "";
        }
        if (host && !/^(localhost|127\.|10\.|192\.168\.|172\.(1[6-9]|2\d|3[01])\.)/.test(host)) voiceExtLabels.push(host);
        else hasVoiceSelf = true;
      }
    }
    const hasVoiceExt = voiceExtLabels.length > 0;
    const stateOf = postureStateOf;
    const subsystems: S["PostureSubsystem"][] = [
      { id: "database", name: "Database & job queue", status: "self_hosted", active: ["postgres"], external_services: [], self_hosted_option: "PostgreSQL handles storage, outbox queues, rate limits, sessions, and event streams with zero external brokers.", manage_path: "settings" },
      { id: "storage", name: "MIME & attachment storage", status: "self_hosted", active: ["postgres"], external_services: [], self_hosted_option: "Store raw MIME and attachments inside PostgreSQL bytea or a self-hosted MinIO S3 endpoint.", manage_path: "settings?tab=retention" },
      { id: "auth", name: "Dashboard authentication", status: "self_hosted", active: ["sessions", "totp"], external_services: [], self_hosted_option: "Local Argon2id passwords, Postgres-backed sessions, and TOTP 2FA require no external identity provider.", manage_path: "settings?tab=members" },
      { id: "outbound_mail", name: "Outbound email", status: stateOf(hasOutSelf, hasOutExt), active: outTypes, external_services: outExt, self_hosted_option: "Built-in direct MX delivery (port 25) or a local SMTP relay (Postfix/Stalwart).", manage_path: "providers" },
      { id: "inbound_mail", name: "Inbound email", status: stateOf(hasInSelf, hasInExt), active: inTypes, external_services: inTypes.filter((k) => k !== "push" && k !== "smtp" && k !== "webhook"), self_hosted_option: "Built-in SMTP MX listener (HERALD_SMTP_MX_ADDR) with self-provided TLS certs, or HTTPS push from your own relay.", manage_path: "providers?tab=inbound" },
      { id: "sms", name: "SMS & MMS", status: stateOf(hasSmsSelf, hasSmsExt), active: smsKinds, external_services: smsKinds.filter((k) => k !== "android"), self_hosted_option: "Built-in Android SMS gateway agent (android/sms-agent) using your own SIM hardware.", manage_path: "sms/senders" },
      { id: "push", name: "Push notifications", status: stateOf(hasPushSelf, hasPushExt), active: pushKinds, external_services: pushKinds.filter((k) => k !== "gotify"), self_hosted_option: "Self-hosted Gotify or ntfy server on your own infrastructure.", manage_path: "push/senders" },
      { id: "voice", name: "Voice calls", status: stateOf(hasVoiceSelf, hasVoiceExt), active: voiceKinds, external_services: voiceExtLabels, self_hosted_option: "Generic HTTP voice gateway pointing to a self-hosted SIP/Asterisk/FreeSWITCH bridge.", manage_path: "voice/senders" },
      { id: "observability", name: "Observability & metrics", status: "self_hosted", active: ["slog", "prometheus"], external_services: [], self_hosted_option: "Structured JSON logs and /metrics Prometheus scraping stay local; point OTLP at a self-hosted collector.", manage_path: "events" },
      { id: "network_helpers", name: "DNSBL & preflight helpers", status: "external", active: ["dnsbl"], external_services: ["dbl.spamhaus.org", "zen.spamhaus.org"], self_hosted_option: "Set HERALD_DNSBL_DOMAIN_ZONES=none and HERALD_DNSBL_IP_ZONES=none (and --ip for doctor direct) to run fully offline.", manage_path: "domains" },
    ];
    const selfHosted = subsystems.filter((x) => x.status === "self_hosted").length;
    const external = subsystems.filter((x) => x.status === "external").length;
    const hybrid = subsystems.filter((x) => x.status === "hybrid").length;
    const disabled = subsystems.filter((x) => x.status === "disabled").length;
    const totalActive = selfHosted + external + hybrid;
    const sovereigntyPct = totalActive > 0 ? Math.floor((selfHosted * 100 + hybrid * 50) / totalActive) : 100;
    return [200, { summary: { self_hosted: selfHosted, external, hybrid, disabled, total_active: totalActive, sovereignty_pct: sovereigntyPct }, subsystems } satisfies S["InstancePosture"]];
  }],
  ["GET", /^\/v1\/stats$/, (_m, req, url) => {
    const r = url.searchParams.get("range");
    const range = r === "7d" || r === "30d" ? r : "24h";
    let domain: string | undefined;
    const rawDomain = url.searchParams.get("domain");
    if (rawDomain !== null) {
      const d = rawDomain.trim().toLowerCase().replace(/\.$/, "");
      if (d === "" || d.length > 253 || /[\s@/\\<>]/.test(d)) throw new HttpError(400, "invalid_filter", "domain must be a plain domain name like mail.example.com.");
      domain = d;
    }
    const rawTag = url.searchParams.get("tag");
    const sep = rawTag?.indexOf("=") ?? -1;
    if (rawTag !== null && (sep <= 0 || sep === rawTag.length - 1)) throw new HttpError(400, "invalid_filter", "tag must be an exact key=value pair.");
    const rawGroupBy = url.searchParams.get("group_by");
    if (rawGroupBy !== null && rawGroupBy !== "domain" && rawGroupBy !== "tag" && rawGroupBy !== "provider" && rawGroupBy !== "template" && rawGroupBy !== "topic") throw new HttpError(400, "invalid_filter", "group_by must be domain, tag, provider, template or topic.");
    return [200, stats(storeFor(req), range, domain, rawTag ?? undefined, rawGroupBy ?? undefined)];
  }],
  ["GET", /^\/v1\/stats\/rollups$/, (_m, _req, url) => {
    const day = (v: string | null) => {
      if (v === null) return null;
      if (!/^\d{4}-\d{2}-\d{2}$/.test(v) || Number.isNaN(Date.parse(v))) throw new HttpError(400, "invalid_filter", "dates must be YYYY-MM-DD.");
      return v;
    };
    const today = new Date(); today.setUTCHours(0, 0, 0, 0);
    const fromDate = day(url.searchParams.get("from")) ?? new Date(today.getTime() - 29 * 864e5).toISOString().slice(0, 10);
    const toDate = day(url.searchParams.get("to")) ?? today.toISOString().slice(0, 10);
    if (toDate < fromDate || (Date.parse(toDate) - Date.parse(fromDate)) / 864e5 > 366) throw new HttpError(400, "invalid_filter", "to must be on or after from, at most 366 days later.");
    const buckets = stats(storeFor(_req), "30d").buckets;
    const days = buckets.filter((b) => { const d = b.start.slice(0, 10); return d >= fromDate && d <= toDate; }).map((b) => ({ day: b.start.slice(0, 10), sent: b.sent, delivered: b.delivered, bounced: b.bounced, complained: b.complained, failed: b.failed, suppressed: b.suppressed, received: 0 }));
    return [200, { from: fromDate, to: toDate, days }];
  }],
  ["GET", /^\/v1\/dmarc\/reports$/, (_m, req, url) => {
    const from = dmarcBound(url, "from");
    const to = dmarcBound(url, "to");
    if (from !== null && to !== null && from > to) throw new HttpError(400, "invalid_filter", "from must not be after to.");
    const domain = domainFilter(url) ?? undefined;
    return [200, page(dmarcReports(storeFor(req), domain, from ?? undefined, to ?? undefined), url)];
  }],
  ["GET", /^\/v1\/dmarc\/summary$/, (_m, req, url) => {
    const rawRange = url.searchParams.get("range");
    if (rawRange !== null && rawRange !== "24h" && rawRange !== "7d" && rawRange !== "30d") throw new HttpError(400, "invalid_filter", "range must be 24h, 7d or 30d.");
    const from = dmarcBound(url, "from");
    const to = dmarcBound(url, "to");
    if (from !== null && to !== null && from > to) throw new HttpError(400, "invalid_filter", "from must not be after to.");
    const domain = domainFilter(url) ?? undefined;
    const range = rawRange === "7d" || rawRange === "30d" || rawRange === "24h" ? rawRange : undefined;
    return [200, dmarcSummary(storeFor(req), range, domain, from ?? undefined, to ?? undefined)];
  }],
  ["GET", /^\/v1\/tlsrpt\/reports$/, (_m, req, url) => {
    const from = dmarcBound(url, "from");
    const to = dmarcBound(url, "to");
    if (from !== null && to !== null && from > to) throw new HttpError(400, "invalid_filter", "from must not be after to.");
    const domain = domainFilter(url) ?? undefined;
    return [200, page(tlsrptReports(storeFor(req), domain, from ?? undefined, to ?? undefined), url)];
  }],
  ["GET", /^\/v1\/domains\/([\w-]+)\/mta-sts\.txt$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const d = find(s.domains, id, "domain");
    if (!d.receiving) throw new HttpError(409, "domain_not_receiving", "MTA-STS policies are only published for receiving domains; turn receiving on for this domain first.");
    const mode = d.mta_sts_mode ?? "off";
    if (mode === "off") throw new HttpError(404, "not_found", "MTA-STS is not enabled for this domain; set mta_sts_mode to testing or enforce first.");
    return [200, `v=STSv1\nmode: ${mode}\nmx: *.${d.name}\nmax_age: 604800\n`, "text/plain; charset=utf-8"];
  }],
  ["GET", /^\/v1\/emails$/, (_m, req, url) => {
    const s = storeFor(req);
    const status = url.searchParams.get("status");
    const q = (url.searchParams.get("q") ?? "").toLowerCase();
    const rawTag = url.searchParams.get("tag");
    const sep = rawTag?.indexOf("=") ?? -1;
    if (rawTag !== null && (sep <= 0 || sep === rawTag.length - 1)) throw new HttpError(400, "invalid_filter", "tag must be an exact key=value pair.");
    const tag: readonly [string, string] | null = rawTag === null ? null : [rawTag.slice(0, sep), rawTag.slice(sep + 1)];
    const toFilter = url.searchParams.get("to");
    if (toFilter !== null && !/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(toFilter)) throw new HttpError(400, "invalid_filter", "to must be one valid email address.");
    const fromFilter = mailboxFilter(url, "from");
    const domain = domainFilter(url);
    const provider = url.searchParams.get("provider");
    if (provider !== null && (provider.trim() === "" || /\s/.test(provider) || provider.length > 100)) throw new HttpError(400, "invalid_filter", "provider must be one provider name like ses.");
    const apiKeyId = url.searchParams.get("api_key_id");
    if (apiKeyId !== null && (apiKeyId.trim() === "" || /\s/.test(apiKeyId) || apiKeyId.length > 100)) throw new HttpError(400, "invalid_filter", "api_key_id must be one API key id like ak_...");
    const subjectQ = (url.searchParams.get("subject") ?? "").toLowerCase();
    const idFilter = url.searchParams.get("id");
    const after = createdBound(url, "after");
    const before = createdBound(url, "before");
    const modeParam = url.searchParams.get("mode");
    if (modeParam !== null && modeParam !== "live" && modeParam !== "test") throw new HttpError(400, "invalid_filter", "mode must be live or test.");
    const mode = modeParam ?? "live";
    const matched = s.emails
      .map((e) => settle(s, e))
      .filter((e) => e.mode === mode)
      .filter((e) => !tag || e.tags[tag[0]] === tag[1])
      .filter((e) => !toFilter || e.to.some((address) => address.toLowerCase() === toFilter.toLowerCase()))
      .filter((e) => !fromFilter || mailboxOf(e.from) === fromFilter)
      .filter((e) => !domain || domainOf(e.from) === domain)
      .filter((e) => !provider || (e.provider ?? "").toLowerCase() === provider.toLowerCase())
      .filter((e) => !apiKeyId || e.api_key_id === apiKeyId)
      .filter((e) => !subjectQ || e.subject.toLowerCase().includes(subjectQ))
      .filter((e) => !idFilter || e.id === idFilter)
      .filter((e) => {
        const created = new Date(e.created_at).getTime();
        return (after === null || created >= after) && (before === null || created < before);
      })
      .filter((e) => {
        if (!q) return true;
        const extra = s.extraRecipients.get(e.id);
        return [e.id, e.from, e.subject, e.provider_message_id ?? "", ...e.to, ...(extra?.cc ?? []), ...(extra?.bcc ?? []), ...Object.values(e.tags)].some((x) => x.toLowerCase().includes(q));
      })
    const statusCounts: Record<string, number> = {};
    for (const e of matched) statusCounts[e.status] = Math.min((statusCounts[e.status] ?? 0) + 1, 10001);
    const list = matched
      .filter((e) => !status || e.status === status)
      .map(({ id, status: st, mode: m, from, to, subject, tags, created_at, last_event_at }): S["EmailSummary"] => ({ id, status: st, mode: m, from, to, subject, tags, created_at, last_event_at }));
    return [200, { ...page(list, url), status_counts: statusCounts }];
  }],
  ["POST", /^\/v1\/sandbox\/simulate$/, async (_m, req) => {
    const s = storeFor(req);
    const raw = await readJson(req);
    if (!isObj(raw)) throw new HttpError(400, "invalid_json", "The request body is not valid simulator JSON.");
    const outcome = field(raw, "outcome");
    if (!isSandboxOutcome(outcome)) {
      throw new HttpError(400, "invalid_request", "outcome must be delivered, delayed, bounced, complained, failed or suppressed.");
    }
    const rawFrom = field(raw, "from");
    if (rawFrom !== undefined && typeof rawFrom !== "string") throw new HttpError(400, "invalid_sender", "from must be a valid RFC 5322 address.");
    const rawTo = field(raw, "to");
    if (rawTo !== undefined && (!Array.isArray(rawTo) || rawTo.some((x) => typeof x !== "string"))) throw new HttpError(400, "invalid_recipient", "to must be a list of email addresses.");
    const rawSubject = field(raw, "subject");
    if (rawSubject !== undefined && (typeof rawSubject !== "string" || /[\r\n]/.test(rawSubject))) throw new HttpError(400, "invalid_subject", "subject must be one line of at most 998 characters.");
    const rawHtml = field(raw, "html");
    const rawText = field(raw, "text");
    if (rawHtml !== undefined && rawHtml !== null && typeof rawHtml !== "string") throw new HttpError(400, "invalid_request", "html must be a string.");
    if (rawText !== undefined && rawText !== null && typeof rawText !== "string") throw new HttpError(400, "invalid_request", "text must be a string.");
    const body: S["SimulateSandboxEmailRequest"] = {
      outcome,
      ...(typeof rawFrom === "string" && rawFrom.trim() ? { from: rawFrom.trim() } : {}),
      ...(Array.isArray(rawTo) && rawTo.length > 0 ? { to: rawTo.map(String) } : {}),
      ...(typeof rawSubject === "string" && rawSubject.trim() ? { subject: rawSubject.trim() } : {}),
      ...(typeof rawHtml === "string" ? { html: rawHtml } : {}),
      ...(typeof rawText === "string" ? { text: rawText } : {}),
    };
    const { email, events } = simulateSandboxEmail(s, body);
    return [201, {
      id: email.id,
      status: email.status,
      mode: "test",
      outcome: body.outcome,
      events: events.map((ev) => ({ type: ev.type, detail: ev.detail ?? "", created_at: ev.created_at })),
    } satisfies S["SimulateSandboxEmailResponse"]];
  }],
  ["POST", /^\/v1\/emails$/, async (_m, req) => {
    const s = storeFor(req);
    const body = parseSend(await readJson(req));
    const fingerprint = canonicalSend(body);
    const key = req.headers["idempotency-key"];
    if (typeof key === "string" && key.length > 255) throw new HttpError(400, "invalid_idempotency_key", "Idempotency-Key may be at most 255 characters.");
    const auth = req.headers["authorization"];
    const mode: S["Mode"] = typeof auth === "string" && auth.startsWith("Bearer hk_test_") ? "test" : "live";
    const prior = typeof key === "string" && key !== "" ? s.idempotency.get(key) : undefined;
    if (prior && prior.expiresAt > Date.now()) {
      if (prior.body !== fingerprint) throw new HttpError(409, "idempotency_conflict", "That Idempotency-Key was already used with a different payload.");
      const email = s.emails.find((e) => e.id === prior.response.id);
      const status = email ? settle(s, email).status : prior.response.status;
      return [200, { id: prior.response.id, status, mode: email?.mode ?? prior.response.mode } satisfies S["SendEmailResponse"]];
    }
    if (prior && typeof key === "string") s.idempotency.delete(key);
    if (body.template_id) applyTemplate(s, body);
    const e = addEmail(s, body, mode);
    const out: S["SendEmailResponse"] = { id: e.id, status: e.status, mode: e.mode };
    if (typeof key === "string" && key !== "") s.idempotency.set(key, { body: fingerprint, response: out, expiresAt: Date.now() + 24 * 60 * 60 * 1000 });
    return [202, out];
  }],
  ["POST", /^\/v1\/emails\/clear-sandbox$/, (_m, req) => {
    const s = storeFor(req);
    const cleared = new Set(s.emails.filter((e) => e.mode === "test").map((e) => e.id));
    s.emails = s.emails.filter((e) => e.mode !== "test");
    for (const id of cleared) {
      s.extraRecipients.delete(id);
      s.outcomes.delete(id);
    }
    for (const [key, prior] of s.idempotency) {
      if (cleared.has(prior.response.id)) s.idempotency.delete(key);
    }
    // Event rows stay: the audit log is kept, like the real store.
    return [200, { deleted: cleared.size }];
  }],
  ["POST", /^\/v1\/emails\/([\w-]+)\/resend$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const src = settle(s, find(s.emails, id, "email"));
    const swept = src.body_present === false || (!src.html && !src.text);
    if (swept) throw new HttpError(409, "email_body_swept", "That email's bodies were removed by the retention policy; there is nothing to resend.");
    const auth = req.headers["authorization"];
    const mode: S["Mode"] = typeof auth === "string" && auth.startsWith("Bearer hk_test_") ? "test" : "live";
    const extra = s.extraRecipients.get(src.id);
    const headers: Record<string, string> = {};
    for (const hd of src.headers ?? []) headers[hd.name] = hd.value;
    const e = addEmail(s, {
      from: src.from, to: src.to, cc: extra?.cc ?? [], bcc: extra?.bcc ?? [],
      subject: src.subject, html: src.html ?? undefined, text: src.text ?? undefined,
      reply_to: src.reply_to ?? undefined, headers, tags: src.tags ?? {}, topic_id: src.topic_id ?? undefined,
    }, mode);
    // Attachment bytes are not mirrored into mock rows on sends; carry the
    // metadata over so the copy lists the same files.
    e.attachments = (src.attachments ?? []).map((a, i) => ({ index: i, filename: a.filename, content_type: a.content_type, size_bytes: a.size_bytes }));
    return [202, { id: e.id, status: e.status, mode: e.mode } satisfies S["SendEmailResponse"]];
  }],
  ["POST", /^\/v1\/emails\/([\w-]+)\/cancel$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const e = settle(s, find(s.emails, id, "email"));
    if (e.status !== "scheduled") throw new HttpError(409, "email_not_cancellable", "Only a scheduled email can be canceled.");
    e.status = "canceled";
    const now = new Date().toISOString();
    const evs = s.events.get(e.id) ?? [];
    evs.push({ id: `ev_${Math.random().toString(36).slice(2, 14)}`, type: "email.canceled", subject_type: "email", subject_id: e.id, created_at: now, detail: "Canceled by the API before its scheduled time", response: null, actor_api_key_id: e.api_key_id ?? null, actor_api_key_name: e.api_key_name ?? null, actor_user_id: null, actor_user_name: null });
    s.events.set(e.id, evs);
    e.last_event_at = now;
    return [200, { id: e.id, status: e.status, mode: e.mode } satisfies S["SendEmailResponse"]];
  }],
  ["GET", /^\/v1\/emails\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, settle(s, find(s.emails, id, "email"))];
  }],
  ["GET", /^\/v1\/emails\/([\w-]+)\/attachments\/(\d+)$/, ([, id = "", index = "0"], req) => {
    const s = storeFor(req);
    const e = settle(s, find(s.emails, id, "email"));
    const a = (e.attachments ?? [])[Number(index)];
    if (!a) throw new HttpError(404, "not_found", "There is no attachment at that index on this email.");
    return [200, `%PDF-mock-attachment-${a.filename}\n`, a.content_type];
  }],
  ["GET", /^\/v1\/events$/, (_m, req, url) => {
    const s = storeFor(req);
    const subject = url.searchParams.get("subject_id") ?? "";
    const type = url.searchParams.get("type") ?? "";
    const catalog = ["email.scheduled","email.queued","email.attempted","email.suppression_checked","email.sent","email.delayed","email.delivered","email.bounced","email.complained","email.failed","email.suppressed","email.test","email.canceled","inbound.received","inbound.stored","inbound.duplicate","inbound.failed","inbound.routed","inbound.route_failed","domain.verified","domain.failed","domain.degraded","webhook.test","webhook.endpoint_disabled","contact.created","contact.updated","contact.deleted","broadcast.started","broadcast.completed","member.invited","member.invite_revoked","member.joined","member.role_changed","member.removed"];
    const reserved = ["email", "inbound", "domain", "webhook", "contact", "broadcast", "member"];
    const validType = type === "" || type.endsWith(".*") ? type === "" || !type.slice(0, -2).includes(".") : catalog.includes(type) || (type.includes(".") && !reserved.includes(type.split(".")[0] ?? ""));
    if (!validType) throw new HttpError(400, "invalid_filter", "That event type is not in the catalog.");
    const matchType = (t: string) => type === "" || (type.endsWith(".*") ? t.startsWith(type.slice(0, -1)) : t === type);
    if (subject) {
      const email = s.emails.find((e) => e.id === subject);
      if (email) settle(s, email);
      return [200, page((s.events.get(subject) ?? []).filter((e) => matchType(e.type)), url)];
    }
    for (const e of s.emails) settle(s, e);
    const all = [...s.events.values()].flat().filter((e) => matchType(e.type));
    all.sort((a, b) => b.created_at.localeCompare(a.created_at) || b.id.localeCompare(a.id));
    return [200, page(all, url)];
  }],
  ["GET", /^\/v1\/audit-log$/, (_m, req, url) => {
    const s = storeFor(req);
    const type = url.searchParams.get("type") ?? "";
    const actorType = url.searchParams.get("actor_type") ?? "";
    const actorId = url.searchParams.get("actor_id") ?? "";
    const from = url.searchParams.get("from") ?? "";
    const to = url.searchParams.get("to") ?? "";
    const catalog = ["apikey.created","apikey.revoked","member.invited","member.invite_revoked","member.joined","member.role_changed","member.removed","project.created","project.updated","domain.created","domain.updated","domain.deleted","domain.provider_changed","inbound_source.created","inbound_source.updated","inbound_source.deleted","inbound_source.token_rotated","webhook_endpoint.created","webhook_endpoint.updated","webhook_endpoint.deleted","webhook_endpoint.secret_rotated","provider.created","provider.updated","provider.deleted","settings.retention_changed","settings.tracking_changed","settings.rate_limits_changed","settings.alert_thresholds_changed"];
    const namespaces = [...new Set(catalog.map((t) => t.split(".")[0]))];
    const validType = type === "" || (type.endsWith(".*") ? namespaces.includes(type.slice(0, -2)) : catalog.includes(type));
    if (!validType || (actorType !== "" && actorType !== "user" && actorType !== "api_key") || (from && Number.isNaN(Date.parse(from))) || (to && Number.isNaN(Date.parse(to))) || (from && to && from > to)) {
      throw new HttpError(400, "invalid_filter", "That audit filter is not valid.");
    }
    const matchType = (t: string) => type === "" || (type.endsWith(".*") ? t.startsWith(type.slice(0, -1)) : t === type);
    const rows = s.auditLog.filter((e) =>
      matchType(e.type) &&
      (actorType === "" || (actorType === "user" ? !!e.actor_user_id : !!e.actor_api_key_id)) &&
      (actorId === "" || e.actor_user_id === actorId || e.actor_api_key_id === actorId) &&
      (!from || e.created_at >= from) &&
      (!to || e.created_at <= to));
    rows.sort((a, b) => b.created_at.localeCompare(a.created_at) || b.id.localeCompare(a.id));
    return [200, page(rows, url)];
  }],
  ["GET", /^\/v1\/events\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, find([...s.events.values()].flat(), id, "event")];
  }],
  ["GET", /^\/v1\/events\/([\w-]+)\/deliveries$/, ([, id = ""], req, url) => {
    const s = storeFor(req);
    find([...s.events.values()].flat(), id, "event");
    return [200, page(s.deliveries.filter((d) => d.event_id === id), url)];
  }],
  ["GET", /^\/v1\/settings\/retention$/, (_m, req) => [200, storeFor(req).retention]],
  ["PATCH", /^\/v1\/settings\/retention$/, async (_m, req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    if (!isObj(body)) throw new HttpError(400, "invalid_json", "The request body is not valid JSON.");
    const next = { ...s.retention };
    for (const key of ["inbound_days", "outbound_days"] as const) {
      const v = field(body, key);
      if (v === undefined) continue;
      if (typeof v !== "number" || !Number.isInteger(v) || v < 0 || v > 36500) throw new HttpError(400, "invalid_request", "Retention days must be between 0 and 36500.");
      next[key] = v;
    }
    if (field(body, "inbound_days") === undefined && field(body, "outbound_days") === undefined) throw new HttpError(400, "invalid_request", "inbound_days and/or outbound_days (integer days, 0-36500) are required.");
    s.retention = next;
    return [200, s.retention];
  }],
  ["GET", /^\/v1\/settings\/tracking$/, (_m, req) => [200, storeFor(req).tracking]],
  ["PATCH", /^\/v1\/settings\/tracking$/, async (_m, req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    if (!isObj(body)) throw new HttpError(400, "invalid_json", "The request body is not valid JSON.");
    const next = { ...s.tracking };
    const hasEnabled = "tracking_enabled" in body;
    const hasDomain = "tracking_domain" in body;
    if (!hasEnabled && !hasDomain) throw new HttpError(400, "invalid_request", "Send tracking_enabled and/or tracking_domain.");
    if (hasEnabled) {
      const v = field(body, "tracking_enabled");
      if (typeof v !== "boolean") throw new HttpError(400, "invalid_request", "tracking_enabled must be a boolean.");
      next.tracking_enabled = v;
    }
    if (hasDomain) {
      const v = field(body, "tracking_domain");
      if (v === null) {
        next.tracking_domain = null;
        next.tracking_domain_status = "unset";
        next.tracking_domain_checked_at = null;
      } else if (typeof v === "string" && /^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/.test(v.trim().toLowerCase().replace(/\.$/, ""))) {
        const domain = v.trim().toLowerCase().replace(/\.$/, "");
        if (domain !== next.tracking_domain) {
          next.tracking_domain_status = "pending";
          next.tracking_domain_checked_at = null;
        }
        next.tracking_domain = domain;
      } else {
        throw new HttpError(400, "invalid_tracking_domain", "tracking_domain must be a lowercase DNS domain such as track.example.com.");
      }
    }
    s.tracking = next;
    return [200, s.tracking];
  }],
  ["POST", /^\/v1\/settings\/tracking\/verify$/, (_m, req) => {
    const s = storeFor(req);
    if (!s.tracking.tracking_domain) throw new HttpError(422, "tracking_domain_not_set", "Set tracking_domain before verifying it.");
    s.tracking = { ...s.tracking, tracking_domain_status: "verified", tracking_domain_checked_at: new Date().toISOString() };
    return [200, s.tracking];
  }],
  ["GET", /^\/v1\/projects\/([\w-]+)$/, ([, slug = ""], req) => {
    requireCurrentProjectAdmin(req);
    const s = stores.get(slug);
    if (!s) throw new HttpError(404, "not_found", "There is no project with that slug.");
    assertProjectAdmin(req, slug);
    return [200, projectRecord(s)];
  }],
  ["PATCH", /^\/v1\/projects\/([\w-]+)$/, async ([, slug = ""], req) => {
    requireCurrentProjectAdmin(req);
    const s = stores.get(slug);
    if (!s) throw new HttpError(404, "not_found", "There is no project with that slug.");
    assertProjectAdmin(req, slug);
    const body = await readJson(req);
    if (!isObj(body)) throw new HttpError(400, "invalid_json", "The request body is not valid project JSON.");
    const name = field(body, "name");
    const hasDefault = "default_provider_id" in body;
    const hasBrandColor = "brand_color" in body;
    const hasBrandName = "brand_name" in body;
    if (name === undefined && !hasDefault && !hasBrandColor && !hasBrandName) throw new HttpError(400, "invalid_request", "Provide name and/or default_provider_id and/or brand_color and/or brand_name.");
    if (name !== undefined && (typeof name !== "string" || name.trim() === "" || [...name].length > 120)) {
      throw new HttpError(400, "invalid_request", "name must be a non-empty string of at most 120 characters.");
    }
    let nextDefault: string | null | undefined;
    if (hasDefault) {
      const v = field(body, "default_provider_id");
      if (v === null) nextDefault = null;
      else if (typeof v === "string" && v.trim() !== "" && s.providers.some((p) => p.id === v.trim())) nextDefault = v.trim();
      else throw new HttpError(400, "invalid_provider_id", "default_provider_id does not name a provider in this project.");
    }
    let nextBrandColor: string | null | undefined;
    if (hasBrandColor) {
      const v = field(body, "brand_color");
      if (v === null) nextBrandColor = null;
      else if (typeof v === "string" && /^#[0-9a-fA-F]{6}$/.test(v)) nextBrandColor = v;
      else throw new HttpError(400, "invalid_request", "brand_color must be a #rrggbb hex color or null.");
    }
    let nextBrandName: string | null | undefined;
    if (hasBrandName) {
      const v = field(body, "brand_name");
      if (v === null) nextBrandName = null;
      else if (typeof v === "string" && [...v].length <= 120) nextBrandName = v.trim() === "" ? null : v.trim();
      else throw new HttpError(400, "invalid_request", "brand_name must be a string of at most 120 characters or null.");
    }
    if (typeof name === "string") {
      s.record.name = name.trim();
      s.project.name = name.trim();
    }
    if (nextDefault !== undefined) s.record.default_provider_id = nextDefault;
    if (nextBrandColor !== undefined) {
      s.record.brand_color = nextBrandColor;
      s.project.brand_color = nextBrandColor;
    }
    if (nextBrandName !== undefined) {
      s.record.brand_name = nextBrandName;
      s.project.brand_name = nextBrandName;
    }
    return [200, projectRecord(s)];
  }],
  ["GET", /^\/v1\/settings\/alert-thresholds$/, (_m, req) => [200, storeFor(req).thresholds]],
  ["PATCH", /^\/v1\/settings\/alert-thresholds$/, async (_m, req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    const bounce = isObj(body) ? field(body, "bounce_rate") : undefined;
    const complaint = isObj(body) ? field(body, "complaint_rate") : undefined;
    const emails = isObj(body) ? field(body, "alert_emails") : undefined;
    const webhook = isObj(body) ? field(body, "alert_webhook_url") : undefined;
    if (bounce === undefined && complaint === undefined && emails === undefined && webhook === undefined) throw new HttpError(400, "invalid_request", "bounce_rate, complaint_rate, alert_emails and/or alert_webhook_url are required.");
    if (!validRate(bounce) || !validRate(complaint)) throw new HttpError(400, "invalid_request", "Alert rates must be greater than 0 and at most 1.");
    // Delivery targets mirror the server: plain addresses, lowercased and
    // deduplicated (at most 20), and an http(s) webhook URL ("" clears).
    let nextEmails: string[] | undefined;
    if (emails !== undefined) {
      if (!Array.isArray(emails) || emails.length > 20 || emails.some((e) => typeof e !== "string" || ![...e].length || [...e].length > 320 || /[<>]/.test(e) || !/^[^@\s]+@[^@\s]+$/.test(e.trim()))) {
        throw new HttpError(400, "invalid_request", "Alert rates must be greater than 0 and at most 1, alert_emails must be plain addresses (at most 20), and alert_webhook_url must be an http or https URL.");
      }
      nextEmails = [...new Set(emails.map((e) => String(e).trim().toLowerCase()))];
    }
    let nextWebhook: string | undefined;
    if (webhook !== undefined) {
      if (typeof webhook !== "string" || (webhook !== "" && webhookURL(webhook))) {
        if (typeof webhook === "string" && webhook !== "" && webhookURL(webhook) === "invalid_webhook_url") {
          throw new HttpError(400, "invalid_webhook_url", "The alert webhook URL must resolve only to public IP addresses. Private, loopback, link-local and metadata-service addresses are blocked unless the operator explicitly allowlists them.");
        }
        throw new HttpError(400, "invalid_request", "Alert rates must be greater than 0 and at most 1, alert_emails must be plain addresses (at most 20), and alert_webhook_url must be an http or https URL.");
      }
      nextWebhook = webhook;
    }
    if (typeof bounce === "number") s.thresholds.bounce_rate = bounce;
    if (typeof complaint === "number") s.thresholds.complaint_rate = complaint;
    if (nextEmails !== undefined) s.thresholds.alert_emails = nextEmails;
    if (nextWebhook !== undefined) s.thresholds.alert_webhook_url = nextWebhook;
    return [200, s.thresholds];
  }],
  ["GET", /^\/v1\/projects\/([\w-]+)\/rate-limits$/, ([, slug = ""], req) => {
    requireCurrentProjectAdmin(req);
    const s = stores.get(slug);
    if (!s) throw new HttpError(404, "not_found", "There is no project with that slug.");
    assertProjectAdmin(req, slug);
    return [200, s.rateLimits];
  }],
  ["PUT", /^\/v1\/projects\/([\w-]+)\/rate-limits$/, async ([, slug = ""], req) => {
    requireCurrentProjectAdmin(req);
    const s = stores.get(slug);
    if (!s) throw new HttpError(404, "not_found", "There is no project with that slug.");
    assertProjectAdmin(req, slug);
    const body = await readJson(req);
    if (!isObj(body)) throw new HttpError(400, "invalid_json", "The request body is not valid rate-limit JSON.");
    const override = (k: string): number | null => {
      const v = field(body, k);
      if (v === undefined || v === null) return null;
      if (typeof v !== "number" || !Number.isInteger(v) || v < 0) throw new HttpError(400, "invalid_request", "key_per_minute and project_per_minute must be null or greater than or equal to 0.");
      return v;
    };
    s.rateLimits = { slug: s.project.slug, key_per_minute: override("key_per_minute"), project_per_minute: override("project_per_minute") };
    return [200, s.rateLimits];
  }],

  ["POST", /^\/v1\/organizations$/, async (_m, req) => {
    const body = await readJson(req);
    const name = isObj(body) && typeof field(body, "name") === "string" ? String(field(body, "name")).trim() : "";
    if (!name || name.length > 120) throw new HttpError(400, "invalid_request", "Name must be 1 to 120 characters.");
    const org = { id: newId("org_"), name, role: "owner" as const, created_at: iso(Date.now()), monthly_message_limit: 0 };
    const personal = personalProjectFor(req);
    mockOrgs.push({ ...org, ...(personal ? { personal: personal.project.slug } : {}), members: [{ user_id: me.user.id, name: me.user.name, email: me.user.email, role: "owner" as const, joined_at: org.created_at }], projects: [] });
    return [201, org];
  }],
  ["GET", /^\/v1\/organizations$/, (_m, req) => [200, { organizations: orgsForSession(req).map(({ members: _members, projects: _projects, personal: _personal, ...o }) => o) }]],
  ["GET", /^\/v1\/organizations\/([\w-]+)$/, ([, id = ""], req) => [200, orgDetail(orgForSession(req, id))]],
  ["PATCH", /^\/v1\/organizations\/([\w-]+)$/, async ([, id = ""], req) => {
    const org = orgForSession(req, id);
    const body = await readJson(req);
    const limit = isObj(body) ? field(body, "monthly_message_limit") : undefined;
    if (typeof limit !== "number" || !Number.isInteger(limit) || limit < 0 || limit > 100000000) {
      throw new HttpError(400, "invalid_request", "monthly_message_limit must be an integer between 0 and 100000000.");
    }
    org.monthly_message_limit = limit;
    return [200, { id: org.id, name: org.name, role: org.role, created_at: org.created_at, monthly_message_limit: limit }];
  }],
  ["POST", /^\/v1\/organizations\/([\w-]+)\/members$/, async ([, id = ""], req) => {
    const org = orgForSession(req, id);
    if (org.role === "member") throw new HttpError(403, "forbidden", "Only organization owners and admins may add members.");
    const body = await readJson(req);
    const email = isObj(body) && typeof field(body, "email") === "string" ? String(field(body, "email")).trim().toLowerCase() : "";
    if (!/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(email)) throw new HttpError(400, "invalid_request", "A valid email is required.");
    const role = isObj(body) && typeof field(body, "role") === "string" ? String(field(body, "role")).trim().toLowerCase() : "";
    const effective = role === "" ? "member" : role;
    if (!["owner", "admin", "member"].includes(effective)) throw new HttpError(400, "invalid_request", "Role must be owner, admin, or member.");
    if (effective === "owner" && org.role !== "owner") throw new HttpError(403, "forbidden", "Only an owner may grant the owner role.");
    const user = knownUser(email);
    if (!user) throw new HttpError(404, "user_not_found", "No account with that email.");
    let m = org.members.find((x) => x.email.toLowerCase() === email);
    if (!m) {
      // SAFETY: the includes check above proves effective is a valid OrganizationMember role.
      m = { ...user, role: effective as MockOrg["role"], joined_at: iso(Date.now()) };
      org.members.push(m);
    }
    // SAFETY: the includes check above proves effective is a valid OrganizationMember role.
    m.role = effective as MockOrg["role"];
    // The real handler answers without joined_at; the stored row keeps it for the detail list.
    return [200, { user_id: m.user_id, email: m.email, name: m.name, role: m.role }];
  }],
  ["DELETE", /^\/v1\/organizations\/([\w-]+)\/members\/([\w-]+)$/, ([, id = "", uid = ""], req) => {
    const org = orgForSession(req, id);
    if (org.role === "member") throw new HttpError(403, "forbidden", "Only organization owners and admins may remove members.");
    const m = org.members.find((x) => x.user_id === uid);
    if (!m) throw new HttpError(404, "member_not_found", "No such member in this organization.");
    if (m.role === "owner" && org.members.filter((x) => x.role === "owner").length === 1) throw new HttpError(409, "last_owner", "The organization must keep an owner.");
    org.members = org.members.filter((x) => x.user_id !== uid);
    return [204, "", "text/plain"];
  }],
  ["POST", /^\/v1\/organizations\/([\w-]+)\/projects$/, async ([, id = ""], req) => {
    const org = orgForSession(req, id);
    if (org.role === "member") throw new HttpError(403, "forbidden", "Only organization owners and admins may group projects.");
    const body = await readJson(req);
    const pid = isObj(body) && typeof field(body, "project_id") === "string" ? String(field(body, "project_id")) : "";
    if (pid.trim() === "") throw new HttpError(400, "invalid_request", "project_id is required.");
    const proj = projectsForSession(req).find((x) => x.id === pid);
    if (!proj) throw new HttpError(404, "project_not_found", "No such project, or it is not yours to group.");
    // projects.organization_id is a single column on the real server: grouping moves the project.
    for (const other of mockOrgs) other.projects = other.projects.filter((x) => x.id !== pid);
    org.projects.push({ id: proj.id, slug: proj.slug, name: proj.name, created_at: // SAFETY: Me projects may carry created_at; absent falls back to now.
      (proj as { created_at?: string }).created_at ?? iso(Date.now()) });
    return [204, "", "text/plain"];
  }],
  ["DELETE", /^\/v1\/organizations\/([\w-]+)\/projects\/([\w-]+)$/, ([, id = "", pid = ""], req) => {
    const org = orgForSession(req, id);
    if (org.role === "member") throw new HttpError(403, "forbidden", "Only organization owners and admins may group projects.");
    if (!org.projects.some((x) => x.id === pid)) throw new HttpError(404, "project_not_found", "That project is not grouped in this organization.");
    org.projects = org.projects.filter((x) => x.id !== pid);
    return [204, "", "text/plain"];
  }],
  ["GET", /^\/v1\/members$/, (_m, req) => [200, { data: storeFor(req).members }]],
  ["PATCH", /^\/v1\/members\/([\w-]+)$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    const role = isObj(body) ? field(body, "role") : undefined;
    if (typeof role !== "string" || !MEMBER_ROLES.includes(role)) throw new HttpError(400, "invalid_request", "role must be one of owner, admin, developer, viewer.");
    const m = s.members.find((x) => x.id === id);
    if (!m) throw new HttpError(404, "member_not_found", `No member with id ${id} in this project.`);
    if (id === me.user.id) throw new HttpError(400, "cannot_change_own_role", "You cannot change your own role.");
    if (!isAdminRole(s.project.role)) throw new HttpError(403, "forbidden", "Only project admins and owners can change roles.");
    if ((m.role === "owner" || role === "owner") && s.project.role !== "owner") throw new HttpError(403, "forbidden", "Only owners can grant or change the owner role.");
    if (m.role === "owner" && role !== "owner" && s.members.filter((x) => x.role === "owner").length === 1) throw new HttpError(409, "last_owner", "The last owner cannot be demoted.");
    // SAFETY: the includes check above proves role is one of the four Member roles.
    m.role = role as S["Member"]["role"];
    return [200, m];
  }],
  ["DELETE", /^\/v1\/members\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const m = s.members.find((x) => x.id === id);
    if (!m) throw new HttpError(404, "member_not_found", `No member with id ${id} in this project.`);
    if (id === me.user.id) throw new HttpError(400, "cannot_remove_self", "You cannot remove yourself; ask another member to remove you.");
    if (!isAdminRole(s.project.role)) throw new HttpError(403, "forbidden", "Only project admins and owners can remove members.");
    if (m.role === "owner" && s.project.role !== "owner") throw new HttpError(403, "forbidden", "Only owners can remove owners.");
    if (m.role === "owner" && s.members.filter((x) => x.role === "owner").length === 1) throw new HttpError(409, "last_owner", "The last owner cannot be removed.");
    s.members = s.members.filter((x) => x.id !== id);
    return [204, "", "text/plain"];
  }],
  ["GET", /^\/v1\/invites$/, (_m, req) => {
    const s = storeFor(req);
    if (!isAdminRole(s.project.role)) throw new HttpError(403, "forbidden", "Only project admins and owners can list invites.");
    const now = Date.now();
    return [200, { data: s.invites.filter((i) => Date.parse(i.expires_at) > now) }];
  }],
  ["POST", /^\/v1\/invites$/, async (_m, req) => {
    const s = storeFor(req);
    if (!isAdminRole(s.project.role)) throw new HttpError(403, "forbidden", "Only project admins and owners can invite people.");
    const body = await readJson(req);
    const email = isObj(body) && typeof field(body, "email") === "string" ? String(field(body, "email")).trim().toLowerCase() : "";
    const role = isObj(body) ? field(body, "role") : undefined;
    if (!/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(email) || typeof role !== "string" || !MEMBER_ROLES.includes(role)) {
      throw new HttpError(400, "invalid_request", "A valid email and a role (owner, admin, developer, viewer) are required.");
    }
    if (role === "owner" && s.project.role !== "owner") throw new HttpError(403, "forbidden", "Only owners can invite owners.");
    if (s.members.some((m) => m.email.toLowerCase() === email)) throw new HttpError(409, "already_member", `${email} is already a member of this project.`);
    const now = Date.now();
    if (s.invites.some((i) => i.email.toLowerCase() === email && Date.parse(i.expires_at) > now)) throw new HttpError(409, "invite_exists", `${email} already has a pending invite. Revoke it first, or let it expire.`);
    // SAFETY: the includes check above proves role is one of the four Member roles.
    const inv: S["Invite"] = { id: newId("inv_"), email, role: role as S["Member"]["role"], expires_at: new Date(now + 7 * 24 * 60 * 60 * 1000).toISOString(), created_at: new Date(now).toISOString() };
    s.invites = [...s.invites.filter((i) => i.email.toLowerCase() !== email), inv];
    const token = randomBytes(32).toString("base64url");
    s.inviteTokens.set(token, inv.id);
    return [201, { ...inv, token }];
  }],
  ["DELETE", /^\/v1\/invites\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    if (!isAdminRole(s.project.role)) throw new HttpError(403, "forbidden", "Only project admins and owners can revoke invites.");
    const inv = s.invites.find((i) => i.id === id && Date.parse(i.expires_at) > Date.now());
    if (!inv) throw new HttpError(404, "invite_not_found", `No pending invite with id ${id} in this project.`);
    s.invites = s.invites.filter((i) => i.id !== id);
    for (const [tok, invId] of s.inviteTokens) {
      if (invId === id) s.inviteTokens.delete(tok);
    }
    return [204, "", "text/plain"];
  }],
  // Mirrors the real handler: the token is the credential. Signed in (the
  // mock's sam.ortiz) joins the existing account when the emails match;
  // signed out (herald_mock_state=out) creates the account from name and
  // password. Unknown, revoked (mapping gone) and expired tokens all
  // answer the same invalid_invite, so the response is not an oracle.
  ["POST", /^\/v1\/invites\/accept$/, async (_m, req) => {
    const body = await readJson(req);
    const token = isObj(body) && typeof field(body, "token") === "string" ? field(body, "token") : "";
    if (typeof token !== "string" || token === "" || token.length > 256) throw new HttpError(400, "invalid_request", "An invite token is required.");
    let hit: ProjectStore | undefined;
    let inv: S["Invite"] | undefined;
    for (const s of stores.values()) {
      const id = s.inviteTokens.get(token);
      inv = id === undefined ? undefined : s.invites.find((i) => i.id === id);
      if (inv) {
        hit = s;
        break;
      }
    }
    if (!hit || !inv || Date.parse(inv.expires_at) <= Date.now()) throw new HttpError(400, "invalid_invite", "This invite link is not valid or has expired.");
    const consume = () => {
      hit.invites = hit.invites.filter((i) => i.id !== inv.id);
      hit.inviteTokens.delete(token);
    };
    if (!signedOut(req)) {
      if (inv.email.toLowerCase() !== me.user.email.toLowerCase()) throw new HttpError(403, "invite_email_mismatch", `This invite is for ${inv.email}. Sign in as that user to accept it.`);
      consume();
      if (!hit.members.some((m) => m.email.toLowerCase() === inv.email.toLowerCase())) {
        hit.members.push({ id: me.user.id, name: me.user.name, email: inv.email, role: inv.role, created_at: iso(Date.now()) });
      }
      return [200, me];
    }
    const rawName = isObj(body) ? field(body, "name") : undefined;
    const rawPassword = isObj(body) ? field(body, "password") : undefined;
    const name = typeof rawName === "string" ? rawName.trim() : "";
    const password = typeof rawPassword === "string" ? rawPassword : "";
    if (name === "" || [...name].length > 120 || [...password].length < 12 || [...password].length > 1024) {
      throw new HttpError(400, "invalid_request", "A name and a password of 12 to 1024 characters are required to create your account, or sign in as the invited user.");
    }
    if (inv.email.toLowerCase() === me.user.email.toLowerCase()) throw new HttpError(409, "email_taken", "An account with this email already exists. Sign in as that account and accept the invite again.");
    consume();
    const user = { id: newId("usr_"), name, email: inv.email, created_at: iso(Date.now()) };
    if (!hit.members.some((m) => m.email.toLowerCase() === inv.email.toLowerCase())) {
      hit.members.push({ id: user.id, name, email: inv.email, role: inv.role, created_at: iso(Date.now()) });
    }
    return [201, { user, projects: [{ ...hit.project, role: inv.role }] } satisfies S["Me"]];
  }],
  ["POST", /^\/v1\/inbound$/, async (_m, req) => {
    const s = storeFor(req);
    const rcpt = req.headers["x-herald-rcpt-to"];
    const raw = await readText(req);
    if (typeof rcpt !== "string" || rcpt.trim() === "" || raw.length === 0) {
      throw new HttpError(400, "invalid_request", "A raw message and at least one recipient (X-Herald-Rcpt-To) are required.");
    }
    const m = acceptInbound(s, raw, rcpt);
    return [202, { id: m.id, status: m.status, source: m.source, from: m.from, to: m.to, cc: m.cc, recipients: m.recipients, subject: m.subject, date: m.date, size_bytes: m.size_bytes, received_at: m.received_at } satisfies S["InboundSummary"]];
  }],
  ["GET", /^\/v1\/events\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    for (const list of s.events.values()) {
      const ev = list.find((e) => e.id === id);
      if (ev) return [200, ev];
    }
    throw new HttpError(404, "not_found", "There is no event with that id in this project.");
  }],
  ["GET", /^\/v1\/inbound-addresses$/, (_m, req) => {
    const s = storeFor(req);
    return [200, { data: s.inboundAddresses.map(addressView) }];
  }],
  ["POST", /^\/v1\/inbound-addresses$/, async (_m, req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    if (!isObj(body)) throw new HttpError(400, "invalid_json", "The request body is not valid inbound address JSON.");
    const rawAddress = typeof field(body, "address") === "string" ? String(field(body, "address")).trim() : "";
    const rawDomain = typeof field(body, "domain") === "string" ? String(field(body, "domain")).trim().toLowerCase().replace(/\.$/, "") : "";
    if (rawAddress !== "" && rawDomain !== "") throw new HttpError(400, "invalid_request", "Provide either address or domain, not both.");
    if (rawAddress === "" && rawDomain === "") throw new HttpError(400, "invalid_request", "address or domain is required.");
    const expiresInRaw = field(body, "expires_in");
    const expiresAtRaw = field(body, "expires_at");
    const hasIn = expiresInRaw !== undefined && expiresInRaw !== null;
    const hasAt = typeof expiresAtRaw === "string" && expiresAtRaw.trim() !== "";
    if (hasIn && hasAt) throw new HttpError(400, "invalid_request", "Use expires_in or expires_at, not both.");
    let expiresMs: number | null = null;
    const now = Date.now();
    if (hasIn) {
      if (typeof expiresInRaw !== "number" || !Number.isInteger(expiresInRaw) || expiresInRaw < 1 || expiresInRaw > 2592000) {
        throw new HttpError(400, "invalid_request", "expires_in must be a whole number of seconds from 1 to 2592000.");
      }
      expiresMs = now + expiresInRaw * 1000;
    } else if (hasAt) {
      const at = Date.parse(String(expiresAtRaw).trim());
      if (Number.isNaN(at) || at <= now) throw new HttpError(400, "invalid_request", "expires_at must be an RFC3339 timestamp in the future.");
      expiresMs = at;
    }
    const addressDomainRE = /^([a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/;
    let address: string;
    if (rawAddress === "") {
      if (!addressDomainRE.test(rawDomain)) throw new HttpError(400, "invalid_request", "domain must be a plain domain name like mail.example.com.");
      if (!s.domains.some((d) => d.receiving && d.name.toLowerCase() === rawDomain)) {
        throw new HttpError(400, "invalid_request", "The address domain must be a receiving domain in this project.");
      }
      if (expiresMs === null) expiresMs = now + 3600 * 1000;
      address = `agent-${randomBytes(10).toString("hex")}@${rawDomain}`;
    } else {
      let domain: string;
      if (rawAddress.startsWith("*@")) {
        domain = rawAddress.slice(2);
      } else {
        const at = rawAddress.lastIndexOf("@");
        if (at <= 0 || at === rawAddress.length - 1 || /[\s<>]/.test(rawAddress)) {
          throw new HttpError(400, "invalid_request", "address must be a full email address, a plus-addressing base, or a wildcard (*@domain) of at most 320 characters.");
        }
        domain = rawAddress.slice(at + 1);
      }
      if (rawAddress.length > 320 || !addressDomainRE.test(domain)) {
        throw new HttpError(400, "invalid_request", "address must be a full email address, a plus-addressing base, or a wildcard (*@domain) of at most 320 characters.");
      }
      if (!s.domains.some((d) => d.receiving && d.name.toLowerCase() === domain)) {
        throw new HttpError(400, "invalid_request", "The address domain must be a receiving domain in this project.");
      }
      s.inboundAddresses = s.inboundAddresses.filter((a) => !(a.address === rawAddress && a.expires_at !== null && Date.parse(a.expires_at) <= now));
      if (s.inboundAddresses.some((a) => a.address === rawAddress)) {
        throw new HttpError(409, "inbound_address_exists", "That address is already registered in this project.");
      }
      address = rawAddress;
    }
    const created: S["InboundAddress"] = {
      id: newId("in_a_"),
      address,
      created_at: iso(now),
      expires_at: expiresMs === null ? null : iso(expiresMs),
      expired: false,
    };
    s.inboundAddresses.unshift(created);
    return [201, addressView(created)];
  }],
  ["DELETE", /^\/v1\/inbound-addresses\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const i = s.inboundAddresses.findIndex((a) => a.id === id);
    if (i < 0) throw new HttpError(404, "not_found", "There is no inbound address with that id in this project.");
    s.inboundAddresses.splice(i, 1);
    return [204, "", "text/plain"];
  }],
  ["GET", /^\/v1\/inbound$/, (_m, req, url) => {
    const s = storeFor(req);
    const status = url.searchParams.get("status");
    const q = (url.searchParams.get("q") ?? "").toLowerCase();
    const fromFilter = mailboxFilter(url, "from");
    const toFilter = mailboxFilter(url, "to");
    const domain = domainFilter(url);
    const list = s.inbound
      .filter((m) => !status || m.status === status)
      .filter((m) => !q || [m.id, m.from, m.subject, m.message_id, ...m.to, ...m.cc, ...m.recipients].some((x) => x.toLowerCase().includes(q)))
      .filter((m) => !fromFilter || mailboxOf(m.from) === fromFilter)
      .filter((m) => !toFilter || [...m.to, ...m.recipients].some((address) => address.toLowerCase() === toFilter))
      .filter((m) => !domain || domainOf(m.from) === domain)
      .map(({ id, status: st, source, from, to, cc, recipients, subject, date, size_bytes, received_at }): S["InboundSummary"] => ({ id, status: st, source, from, to, cc, recipients, subject, date, size_bytes, received_at }));
    return [200, page(list, url)];
  }],
  ["GET", /^\/v1\/inbound\/([\w-]+)$/, ([, id = ""], req) => {
    const m = find(storeFor(req).inbound, id, "inbound message");
    const header = (name: string) => m.headers.find((h) => h.name.toLowerCase() === name)?.value ?? "";
    const verdict = parseVerdict;
    let spam = verdict(header("x-ses-spam-verdict"));
    if (spam === "none") {
      const status = header("x-spam-status").toLowerCase();
      if (status.startsWith("yes")) spam = "fail";
      else if (status.startsWith("no")) spam = "pass";
    }
    return [200, { ...m, verdicts: { spam, virus: verdict(header("x-ses-virus-verdict")) } }];
  }],
  ["GET", /^\/v1\/inbound\/([\w-]+)\/raw$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const m = find(s.inbound, id, "inbound message");
    if (m.raw_present === false) throw new HttpError(410, "raw_expired", "The raw message was removed by the retention sweeper.");
    return [200, s.raw.get(id) ?? "", "message/rfc822"];
  }],
  ["GET", /^\/v1\/inbound\/([\w-]+)\/attachments\/([\d.]+)$/, ([, id = "", part = ""], req) => {
    const s = storeFor(req);
    const m = find(s.inbound, id, "inbound message");
    if (m.raw_present === false) throw new HttpError(410, "raw_expired", "The raw message was removed by the retention sweeper.");
    const p = m.parts.find((x) => x.path === part && x.filename);
    if (!p?.filename) throw new HttpError(404, "not_found", "There is no attachment at that part path in this message.");
    return [200, `%PDF-mock-attachment-${p.filename}\n`, p.content_type];
  }],
  ["POST", /^\/v1\/inbound\/reprocess$/, async (_m, req) => {
    const s = storeFor(req);
    const body = await readJson(req).catch(() => ({}));
    const rawStatus = isObj(body) ? field(body, "status") : undefined;
    const status = typeof rawStatus === "string" ? rawStatus : undefined;
    const rawLimit = isObj(body) ? field(body, "limit") : undefined;
    const limit = typeof rawLimit === "number" ? rawLimit : 100;
    const rawAfter = isObj(body) ? field(body, "after") : undefined;
    const after = typeof rawAfter === "string" ? rawAfter : undefined;
    if (status !== undefined && !["received", "parsed", "duplicate", "routed", "failed", "dropped"].includes(status)) throw new HttpError(400, "invalid_request", "status must be one of received, parsed, duplicate, routed, failed, dropped.");
    if (!Number.isInteger(limit) || limit < 1 || limit > 100) throw new HttpError(400, "invalid_request", "limit must be between 1 and 100.");
    if (after !== undefined && !s.inbound.some((m) => m.id === after)) throw new HttpError(400, "invalid_cursor", "That cursor is unknown or belongs to another project.");
    const matching = s.inbound.filter((m) => (status === undefined || m.status === status) && (after === undefined || m.id > after));
    const eligible = matching.slice(0, limit);
    const next_after = matching.length > limit ? eligible[eligible.length - 1]?.id ?? null : null;
    const reprocessed: S["InboundSummary"][] = [];
    let skipped_raw_expired = 0;
    for (const m of eligible) {
      if (m.raw_present === false) { skipped_raw_expired++; continue; }
      const out = reprocess(s, m);
      reprocessed.push({ id: out.id, status: out.status, source: out.source, from: out.from, to: out.to, cc: out.cc, recipients: out.recipients, subject: out.subject, date: out.date, size_bytes: out.size_bytes, received_at: out.received_at });
    }
    return [202, { reprocessed, skipped_raw_expired, failed: 0, next_after } satisfies S["BulkReprocessInboundResponse"]];

  }],
  ["POST", /^\/v1\/inbound\/([\w-]+)\/reprocess$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const m = reprocess(s, find(s.inbound, id, "inbound message"));
    return [202, { id: m.id, status: m.status, source: m.source, from: m.from, to: m.to, cc: m.cc, recipients: m.recipients, subject: m.subject, date: m.date, size_bytes: m.size_bytes, received_at: m.received_at } satisfies S["InboundSummary"]];
  }],
  ["GET", /^\/v1\/api-keys$/, (_m, req) => [200, { data: storeFor(req).apiKeys }]],
  ["GET", /^\/v1\/domains$/, (_m, req) => {
    const s = storeFor(req);
    for (const d of s.domains) if (s.dnsClock.has(d.id)) checkDns(s, d);
    return [200, { data: s.domains }];
  }],
  ["POST", /^\/v1\/domains$/, async (_m, req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    const raw = isObj(body) ? field(body, "name") : undefined;
    const name = typeof raw === "string" ? raw.trim().toLowerCase() : "";
    if (!/^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/.test(name)) {
      throw new HttpError(422, "invalid_domain", "That is not a domain name. Use something like mail.example.com.");
    }
    const rawProvider = isObj(body) ? field(body, "provider") : undefined;
    const requestedProvider = typeof rawProvider === "string" ? rawProvider.trim().toLowerCase() : rawProvider;
    if (requestedProvider !== undefined) {
      if (requestedProvider !== "ses" && requestedProvider !== "smtp" && requestedProvider !== "postmark" && requestedProvider !== "mailgun" && requestedProvider !== "brevo" && requestedProvider !== "scaleway" && requestedProvider !== "mailjet" && requestedProvider !== "sparkpost") throw new HttpError(400, "invalid_provider", "provider must be ses, smtp, postmark, mailgun, brevo, scaleway, mailjet or sparkpost.");
      if (requestedProvider !== "ses") throw new HttpError(422, "provider_mismatch", "This mock instance sends through ses; per-domain providers arrive in v0.2.");
    }
    const rawRegion = isObj(body) ? field(body, "region") : undefined;
    const region = typeof rawRegion === "string" ? rawRegion.trim().toLowerCase() : "";
    if (rawRegion !== undefined && (region === "" || region.length > 64)) throw new HttpError(400, "invalid_region", "region must be a non-empty value of at most 64 characters.");
    const rawProviderId = isObj(body) ? field(body, "provider_id") : undefined;
    let selected: S["Provider"] | undefined;
    if (rawProviderId !== undefined) {
      if (typeof rawProviderId !== "string" || rawProviderId.trim() === "") throw new HttpError(400, "invalid_provider_id", "provider_id must be a provider id or null.");
      selected = s.providers.find((p) => p.id === rawProviderId.trim());
      if (!selected) throw new HttpError(400, "invalid_provider_id", "provider_id does not name a provider in this project.");
      if (requestedProvider !== undefined && requestedProvider !== selected.type) throw new HttpError(422, "provider_mismatch", `provider does not match the selected provider's type ${selected.type}.`);
    }
    const rawChain = isObj(body) ? field(body, "provider_chain") : undefined;
    let chain: string[] = [];
    if (rawChain !== undefined) {
      if (!Array.isArray(rawChain) || rawChain.length > 5 || rawChain.some((v) => typeof v !== "string" || v.trim() === "")) {
        throw new HttpError(400, "invalid_provider_chain", "provider_chain must be an array of at most five provider ids in this project.");
      }
      chain = [...new Set(rawChain.filter((v): v is string => typeof v === "string").map((v) => v.trim()))];
      for (const id of chain) {
        if (!s.providers.some((p) => p.id === id)) throw new HttpError(400, "invalid_provider_chain", "provider_chain must list providers in this project.");
      }
      if (chain.length > 0) {
        const first = s.providers.find((p) => p.id === chain[0]);
        if (selected && selected.id !== chain[0]) throw new HttpError(400, "invalid_provider_chain", "provider_id must name the first entry of provider_chain.");
        selected = first;
      }
    }
    if (s.domains.some((d) => d.name === name)) throw new HttpError(409, "domain_exists", `${name} is already in this project.`);
    const created = addDomain(s, name, region || undefined);
    created.provider_chain = chain;
    if (selected) {
      created.provider_id = selected.id;
      created.provider = selected.type;
      if (selected.type === "ses" || selected.type === "sesv2") created.region = selected.region ?? created.region;
    }
    return [201, created];
  }],
  ["GET", /^\/v1\/domains\/([\w-]+)\/records$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const d = find(s.domains, id, "domain");
    return [200, s.dnsClock.has(d.id) ? checkDns(s, d) : { domain: d, records: s.records.get(d.id) ?? [], instructions: domainInstructions(d) }];
  }],
  ["GET", /^\/v1\/domains\/([\w-]+)\/health-history$/, ([, id = ""], req, url) => {
    const s = storeFor(req);
    find(s.domains, id, "domain");
    return [200, page(s.healthChecks.get(id) ?? [], url)];
  }],
  ["POST", /^\/v1\/domains\/([\w-]+)\/verify$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, checkDns(s, find(s.domains, id, "domain"))];
  }],
  ["PATCH", /^\/v1\/domains\/([\w-]+)$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const d = find(s.domains, id, "domain");
    const body = await readJson(req);
    if (!isObj(body)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    const hasProvider = "provider_id" in body;
    const hasChain = "provider_chain" in body;
    const sending = field(body, "sending");
    const receiving = field(body, "receiving");
    const mtaStsMode = field(body, "mta_sts_mode");
    if (!hasProvider && !hasChain && sending === undefined && receiving === undefined && mtaStsMode === undefined) {
      throw new HttpError(400, "invalid_request", "Send at least one of provider_id, provider_chain, sending, receiving or mta_sts_mode.");
    }
    let chain: string[] | undefined;
    if (hasChain) {
      const rawChain = field(body, "provider_chain");
      if (rawChain === null) {
        chain = [];
      } else {
        if (!Array.isArray(rawChain) || rawChain.length > 5 || rawChain.some((v: unknown) => typeof v !== "string" || v.trim() === "")) {
          throw new HttpError(400, "invalid_provider_chain", "provider_chain must be an array of at most five provider ids in this project.");
        }
        chain = [...new Set(rawChain.filter((v): v is string => typeof v === "string").map((v) => v.trim()))];
        for (const chainId of chain) {
          if (!s.providers.some((p) => p.id === chainId)) throw new HttpError(400, "invalid_provider_chain", "provider_chain must list providers in this project.");
        }
      }
      if (hasProvider && chain.length > 0) {
        const rawPid = field(body, "provider_id");
        if (rawPid === null || typeof rawPid !== "string" || rawPid.trim() !== chain[0]) {
          throw new HttpError(400, "invalid_provider_chain", "provider_id must name the first entry of provider_chain.");
        }
      }
    }
    if (mtaStsMode !== undefined) {
      if (typeof mtaStsMode !== "string") throw new HttpError(400, "invalid_request", "mta_sts_mode must be a string.");
      const mode = mtaStsMode.trim().toLowerCase();
      if (mode !== "off" && mode !== "testing" && mode !== "enforce") throw new HttpError(400, "invalid_mta_sts_mode", "mta_sts_mode must be off, testing or enforce.");
      d.mta_sts_mode = mode;
    }
    for (const [name, v] of [["sending", sending], ["receiving", receiving]] as const) {
      if (v !== undefined && typeof v !== "boolean") throw new HttpError(400, "invalid_request", `${name} must be a boolean.`);
    }
    if (hasProvider) {
      const raw = field(body, "provider_id");
      if (raw === null) {
        d.provider_id = null;
        d.provider = "ses";
      } else {
        if (typeof raw !== "string" || raw.trim() === "") throw new HttpError(400, "invalid_provider_id", "provider_id must be a provider id or null.");
        const p = s.providers.find((x) => x.id === raw.trim());
        if (!p) throw new HttpError(400, "invalid_provider_id", "provider_id does not name a provider in this project.");
        d.provider_id = p.id;
        d.provider = p.type;
        if (p.type === "ses" || p.type === "sesv2") d.region = p.region ?? d.region;
      }
      // Mirror the server: a provider switch returns the domain to pending.
      d.status = "pending";
      d.checked_at = iso(Date.now());
    }
    if (hasChain && chain) {
      if (!hasProvider && chain.length > 0 && d.provider_id !== chain[0]) {
        const first = s.providers.find((p) => p.id === chain[0]);
        if (first) {
          d.provider_id = first.id;
          d.provider = first.type;
          if (first.type === "ses" || first.type === "sesv2") d.region = first.region ?? d.region;
          d.status = "pending";
          d.checked_at = iso(Date.now());
        }
      }
      d.provider_chain = chain;
    } else if (hasProvider) {
      // A lone provider_id change clears any failover chain (server rule).
      d.provider_chain = [];
    }
    if (typeof sending === "boolean") d.sending = sending;
    if (typeof receiving === "boolean") d.receiving = receiving;
    return [200, d];
  }],
  // --- SMS phase 2: templates, batch, lookup, broadcasts ---
  ["GET", /^\/v1\/sms\/templates$/, (_m, req) => {
    const s = storeFor(req);
    return [200, { data: s.smsTemplates }];
  }],
  ["POST", /^\/v1\/sms\/templates$/, async (_m, req) => {
    const s = storeFor(req);
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_json", "Expected a JSON object.");
    const name = strValue(v, "name").trim();
    const tplBody = strValue(v, "body");
    if (!name || name.length > 120) throw new HttpError(400, "invalid_request", "name must be 1–120 characters.");
    if (!tplBody || [...tplBody].length > 1600) throw new HttpError(400, "invalid_template", "body must be 1–1600 characters.");
    if (s.smsTemplates.some((x) => x.name === name)) throw new HttpError(409, "sms_template_exists", "An SMS template with that name already exists in this project.");
    const variables = templateVariables([tplBody]);
    const now = iso(Date.now());
    const tpl: SmsTemplate = { id: newId("smst_"), name, version: 1, body: tplBody, variables, created_at: now, updated_at: now };
    s.smsTemplates.unshift(tpl);
    return [201, tpl];
  }],
  ["GET", /^\/v1\/sms\/templates\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, find(s.smsTemplates, id, "SMS template")];
  }],
  ["PATCH", /^\/v1\/sms\/templates\/([\w-]+)$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const tpl = find(s.smsTemplates, id, "SMS template");
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_json", "Expected a JSON object.");
    if (typeof field(v, "name") === "string") {
      const name = strValue(v, "name").trim();
      if (!name || name.length > 120) throw new HttpError(400, "invalid_request", "name must be 1–120 characters.");
      if (s.smsTemplates.some((x) => x.id !== id && x.name === name)) throw new HttpError(409, "sms_template_exists", "An SMS template with that name already exists in this project.");
      tpl.name = name;
    }
    if (typeof field(v, "body") === "string") {
      const tplBody = strValue(v, "body");
      if (!tplBody || [...tplBody].length > 1600) throw new HttpError(400, "invalid_template", "body must be 1–1600 characters.");
      if (tplBody !== tpl.body) {
        tpl.version += 1;
        tpl.body = tplBody;
        tpl.variables = templateVariables([tplBody]);
      }
    }
    tpl.updated_at = iso(Date.now());
    return [200, tpl];
  }],
  ["DELETE", /^\/v1\/sms\/templates\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.smsTemplates, id, "SMS template");
    s.smsTemplates = s.smsTemplates.filter((x) => x.id !== id);
    return [204, ""];
  }],
  ["GET", /^\/v1\/sms\/templates\/([\w-]+)\/versions$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const tpl = find(s.smsTemplates, id, "SMS template");
    return [200, { data: [{ version: tpl.version, body: tpl.body, variables: tpl.variables, created_at: tpl.updated_at }] }];
  }],
  ["POST", /^\/v1\/sms\/templates\/([\w-]+)\/preview$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const tpl = find(s.smsTemplates, id, "SMS template");
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_json", "Expected a JSON object.");
    const rendered = renderSmsMock(tpl.body, field(v, "variables"));
    return [200, { body: rendered, version: tpl.version, chars: [...rendered].length }];
  }],
  ["POST", /^\/v1\/sms\/lookup$/, async (_m, req) => {
    const s = storeFor(req);
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_json", "Expected a JSON object.");
    const raw = strValue(v, "number").trim();
    const norm = mockE164(raw);
    if (!/^\+[1-9][0-9]{6,14}$/.test(norm)) {
      return [200, { input: raw, valid: false, e164: null, country_code: null, carrier: null, line_type: null, source: "validation", reason: "not a valid E.164 number" }];
    }
    const senderId = strValue(v, "sender_id");
    const sender = senderId ? s.smsSenders.find((x) => x.id === senderId) : undefined;
    if (senderId && !sender) throw new HttpError(404, "sms_sender_not_found", "No such SMS sender in this project.");
    if (sender && (sender.kind === "twilio" || sender.kind === "telnyx")) {
      return [200, { input: raw, valid: true, e164: norm, country_code: "US", carrier: "Example Carrier", line_type: "mobile", source: sender.kind }];
    }
    return [200, { input: raw, valid: true, e164: norm, country_code: null, carrier: null, line_type: null, source: "validation" }];
  }],
  ["POST", /^\/v1\/sms\/batch$/, async (_m, req) => {
    const s = storeFor(req);
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_json", "Expected a JSON object.");
    const rawMessages = field(v, "messages");
    if (!Array.isArray(rawMessages) || rawMessages.length === 0 || rawMessages.length > 100) {
      throw new HttpError(400, "invalid_request", "A batch must contain between 1 and 100 messages.");
    }
    const data = rawMessages.map((rawItem) => {
      if (!isObj(rawItem)) return { error: { code: "invalid_request", message: "Each message must be an object." } };
      const to = mockE164(strValue(rawItem, "to"));
      if (!/^\+[1-9][0-9]{6,14}$/.test(to)) return { error: { code: "invalid_request", message: "to must be an E.164 number like +14155550132." } };
      let msgBody = strValue(rawItem, "body");
      const templateId = strValue(rawItem, "template_id");
      let tplVersion: number | undefined;
      if (templateId) {
        const tpl = s.smsTemplates.find((x) => x.id === templateId);
        if (!tpl) return { error: { code: "sms_template_not_found", message: "There is no SMS template with that id in this project." } };
        msgBody = renderSmsMock(tpl.body, field(rawItem, "variables"));
        tplVersion = tpl.version;
      }
      if (!msgBody || [...msgBody].length > 1600) return { error: { code: "invalid_request", message: "body must be 1–1600 characters." } };
      const requestedSender = strValue(rawItem, "sender_id");
      const sender = requestedSender ? s.smsSenders.find((x) => x.id === requestedSender) : s.smsSenders.find((x) => x.enabled);
      if (!sender) return { error: { code: "no_sms_sender", message: "This project has no enabled SMS sender; create one at POST /v1/sms/senders first." } };
      const suppressed = s.suppressions.some((x) => x.type === "sms" && x.address && digitsOnly(x.address) === digitsOnly(to));
      const scheduledRaw = strValue(rawItem, "scheduled_at");
      const scheduled = scheduledRaw !== "" && Date.parse(scheduledRaw) > Date.now();
      const now = iso(Date.now());
      const metadata = asJsonObject(field(rawItem, "metadata"));
      const msg: SmsMessage = {
        id: newId("sms_"), sender_id: sender.id, to, body: msgBody,
        status: suppressed ? "suppressed" : scheduled ? "scheduled" : "queued",
        attempts: 0, provider_message_id: null, last_error: null, created_at: now, updated_at: now, sent_at: null,
        ...(scheduled ? { scheduled_at: scheduledRaw } : {}),
        ...(templateId ? { template_id: templateId, template_version: tplVersion } : {}),
        ...(Object.keys(metadata).length > 0 ? { metadata } : {}),
      };
      s.smsMessages.unshift(msg);
      return msg;
    });
    return [202, { data }];
  }],
  ["GET", /^\/v1\/sms\/broadcasts$/, (_m, req) => {
    const s = storeFor(req);
    return [200, { data: s.smsBroadcasts }];
  }],
  ["POST", /^\/v1\/sms\/broadcasts$/, async (_m, req) => {
    const s = storeFor(req);
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_json", "Expected a JSON object.");
    const name = strValue(v, "name").trim();
    if (!name || name.length > 120) throw new HttpError(400, "invalid_request", "name must be 1–120 characters.");
    const rawRecipients = field(v, "recipients");
    if (!Array.isArray(rawRecipients) || rawRecipients.length === 0 || rawRecipients.length > 1000) {
      throw new HttpError(400, "invalid_request", "recipients must contain between 1 and 1000 E.164 numbers.");
    }
    const recips: string[] = [];
    for (const raw of rawRecipients) {
      const n = mockE164(String(raw));
      if (!/^\+[1-9][0-9]{6,14}$/.test(n)) throw new HttpError(400, "invalid_request", "Every recipient must be an E.164 number like +14155550132.");
      if (!recips.includes(n)) recips.push(n);
    }
    let bodyText = strValue(v, "body");
    const templateId = strValue(v, "template_id");
    if (templateId) {
      const tpl = s.smsTemplates.find((x) => x.id === templateId);
      if (!tpl) throw new HttpError(404, "sms_template_not_found", "There is no SMS template with that id in this project.");
      bodyText = renderSmsMock(tpl.body, field(v, "variables"));
    }
    if (!bodyText || [...bodyText].length > 1600) throw new HttpError(400, "invalid_request", "body must be 1–1600 characters.");
    const senderId = strValue(v, "sender_id") || null;
    if (senderId && !s.smsSenders.some((x) => x.id === senderId)) throw new HttpError(400, "sms_sender_not_found", "No such SMS sender in this project.");
    const scheduled = strValue(v, "scheduled_at") || null;
    const rawVersion = field(v, "template_version");
    const tplVer = typeof rawVersion === "number" ? rawVersion : null;
    const variables = asJsonObject(field(v, "variables"));
    const now = iso(Date.now());
    const bc: SmsBroadcast = {
      id: newId("smsbc_"), name, body: bodyText, status: scheduled ? "scheduled" : "draft", sender_id: senderId,
      scheduled_at: scheduled, template_id: templateId || null, template_version: tplVer,
      variables, counts: { total: recips.length, pending: recips.length, queued: 0, suppressed: 0, failed: 0, canceled: 0 },
      recipients: recips.map((to) => ({ to, status: "pending", sms_message_id: null, detail: "" })),
      created_at: now, updated_at: now,
    };
    s.smsBroadcasts.unshift(bc);
    return [201, bc];
  }],
  ["GET", /^\/v1\/sms\/broadcasts\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, find(s.smsBroadcasts, id, "SMS broadcast")];
  }],
  ["DELETE", /^\/v1\/sms\/broadcasts\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const bc = find(s.smsBroadcasts, id, "SMS broadcast");
    if (bc.status === "sending") throw new HttpError(409, "sms_broadcast_active", "An active broadcast cannot be deleted; cancel it or leave it for history.");
    s.smsBroadcasts = s.smsBroadcasts.filter((x) => x.id !== id);
    return [204, ""];
  }],
  ["POST", /^\/v1\/sms\/broadcasts\/([\w-]+)\/send$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const bc = find(s.smsBroadcasts, id, "SMS broadcast");
    if (bc.status !== "draft" && bc.status !== "scheduled") throw new HttpError(409, "sms_broadcast_not_sendable", "Only a draft or scheduled broadcast can be sent.");
    const sender = bc.sender_id ? s.smsSenders.find((x) => x.id === bc.sender_id) : s.smsSenders.find((x) => x.enabled);
    if (!sender) throw new HttpError(400, "no_sms_sender", "This project has no enabled SMS sender; create one at POST /v1/sms/senders first.");
    const now = iso(Date.now());
    let queued = 0;
    let suppressedCount = 0;
    for (const r of bc.recipients ?? []) {
      const suppressed = s.suppressions.some((x) => x.type === "sms" && x.address && digitsOnly(x.address) === digitsOnly(r.to));
      const msg: SmsMessage = {
        id: newId("sms_"), sender_id: suppressed ? null : sender.id, to: r.to, body: bc.body,
        status: suppressed ? "suppressed" : "queued", attempts: 0, provider_message_id: null, last_error: null,
        created_at: now, updated_at: now, sent_at: null, broadcast_id: bc.id,
      };
      s.smsMessages.unshift(msg);
      r.status = suppressed ? "suppressed" : "queued";
      r.sms_message_id = msg.id;
      r.detail = suppressed ? "suppressed before handoff" : "";
      if (suppressed) suppressedCount += 1;
      else queued += 1;
    }
    bc.status = "sending";
    bc.updated_at = now;
    bc.counts = { total: bc.counts.total, pending: 0, queued, suppressed: suppressedCount, failed: 0, canceled: 0 };
    return [200, bc];
  }],
  ["POST", /^\/v1\/sms\/broadcasts\/([\w-]+)\/cancel$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const bc = find(s.smsBroadcasts, id, "SMS broadcast");
    if (bc.status !== "draft" && bc.status !== "scheduled") throw new HttpError(409, "sms_broadcast_not_cancelable", "Only a draft or scheduled broadcast can be canceled.");
    bc.status = "canceled";
    bc.updated_at = iso(Date.now());
    for (const r of bc.recipients ?? []) {
      if (r.status === "pending") {
        r.status = "canceled";
        r.detail = "broadcast canceled";
      }
    }
    bc.counts = { ...bc.counts, pending: 0, canceled: bc.counts.total };
    return [200, bc];
  }],
  ["GET", /^\/v1\/sms\/senders$/, (_m, req) => {
    const s = storeFor(req);
    return [200, { data: s.smsSenders.map(smsSenderView) }];
  }],
  ["POST", /^\/v1\/sms\/senders$/, async (_m, req) => {
    const s = storeFor(req);
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    const kind = field(v, "kind");
    if (kind !== "twilio" && kind !== "http" && kind !== "android" && kind !== "sns" && kind !== "vonage" && kind !== "plivo" && kind !== "telnyx") throw new HttpError(400, "invalid_request", "kind must be twilio, http, sns, vonage, plivo, telnyx or android.");
    const name = field(v, "name");
    if (typeof name !== "string" || name.trim() === "") throw new HttpError(400, "invalid_request", "An SMS sender needs a name.");
    const fromRaw = field(v, "from_number");
    const fromStr = typeof fromRaw === "string" ? fromRaw : "";
    if (fromStr.trim() !== "") {
      const fromErr = smsFromMockError(String(kind), fromStr);
      if (fromErr) throw new HttpError(400, "invalid_request", fromErr);
    }
    if (kind === "twilio" && fromStr.trim() === "") throw new HttpError(400, "invalid_request", "A twilio sender needs from_number.");
    if (kind === "vonage") {
      const credsObj = field(v, "credentials");
      const credStr = (k: string) => {
        const raw = isObj(credsObj) ? field(credsObj, k) : undefined;
        return typeof raw === "string" ? raw : "";
      };
      if (fromStr.trim() === "") throw new HttpError(400, "invalid_request", "A vonage sender needs from_number.");
      if (credStr("api_key").trim() === "" || credStr("api_secret").trim() === "") throw new HttpError(400, "invalid_request", "A vonage sender needs credentials.api_key, credentials.api_secret and from_number.");
    }
    if (kind === "plivo") {
      const credsObj = field(v, "credentials");
      const credStr = (k: string) => {
        const raw = isObj(credsObj) ? field(credsObj, k) : undefined;
        return typeof raw === "string" ? raw : "";
      };
      if (fromStr.trim() === "") throw new HttpError(400, "invalid_request", "A plivo sender needs from_number.");
      if (credStr("account_sid").trim() === "" || credStr("auth_token").trim() === "") throw new HttpError(400, "invalid_request", "A plivo sender needs credentials.account_sid (the Plivo Auth ID), credentials.auth_token and from_number.");
    }
    if (kind === "telnyx") {
      const credsObj = field(v, "credentials");
      const credStr = (k: string) => {
        const raw = isObj(credsObj) ? field(credsObj, k) : undefined;
        return typeof raw === "string" ? raw : "";
      };
      if (fromStr.trim() === "") throw new HttpError(400, "invalid_request", "A telnyx sender needs from_number.");
      if (credStr("api_key").trim() === "") throw new HttpError(400, "invalid_request", "A telnyx sender needs credentials.api_key and from_number.");
    }
    if (kind === "sns") {
      const cfgObj = field(v, "config");
      const credsObj = field(v, "credentials");
      // The server's typed config decode drops a wrong-typed field to its zero value.
      const cfgStr = (k: string) => {
        const raw = isObj(cfgObj) ? field(cfgObj, k) : undefined;
        return typeof raw === "string" ? raw : "";
      };
      const credStr = (k: string) => {
        const raw = isObj(credsObj) ? field(credsObj, k) : undefined;
        return typeof raw === "string" ? raw : "";
      };
      if (fromStr.trim() === "" || cfgStr("region").trim() === "") throw new HttpError(400, "invalid_request", "An sns sender needs from_number and config.region; config.sms_type must be transactional or promotional and config.max_price, when set, a non-negative number.");
      const smsType = cfgStr("sms_type").trim().toLowerCase();
      if (smsType !== "" && smsType !== "transactional" && smsType !== "promotional") throw new HttpError(400, "invalid_request", "An sns sender needs from_number and config.region; config.sms_type must be transactional or promotional and config.max_price, when set, a non-negative number.");
      const maxPrice = cfgStr("max_price").trim();
      if (maxPrice !== "" && !(Number(maxPrice) >= 0)) throw new HttpError(400, "invalid_request", "An sns sender needs from_number and config.region; config.sms_type must be transactional or promotional and config.max_price, when set, a non-negative number.");
      if (credStr("access_key_id").trim() === "" || credStr("secret_access_key").trim() === "") throw new HttpError(400, "invalid_request", "An sns sender needs credentials.access_key_id, credentials.secret_access_key, config.region and from_number.");
    }
    const now = iso(Date.now());
    // SAFETY: kind was checked against the four contract values just above, so the narrowing holds.
    const sender: SmsSender = {
      id: newId("smss_"), kind: kind as SmsSender["kind"], name: name.trim(), enabled: true,
      from_number: typeof field(v, "from_number") === "string" ? String(field(v, "from_number")) : null,
      credentials_set: kind === "android" || isObj(field(v, "credentials")),
      config: smsConfigMap(field(v, "config")) ?? {},
      last_seen_at: null, battery_percent: null, signal_dbm: null, app_version: null,
      created_at: now, updated_at: now,
    };
    let token: string | undefined;
    if (kind === "android") {
      token = `smst_${randomBytes(18).toString("base64url")}`;
      s.smsDeviceTokens.set(sender.id, token);
    }
    s.smsSenders.push(sender);
    return [201, token ? { ...smsSenderView(sender), token } : smsSenderView(sender)];
  }],
  ["POST", /^\/v1\/sms\/senders\/([\w-]+)\/rotate-token$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const sender = find(s.smsSenders, id, "SMS sender");
    if (sender.kind !== "android") throw new HttpError(400, "invalid_request", "Only android senders have a device token to rotate.");
    const token = `smst_${randomBytes(18).toString("base64url")}`;
    s.smsDeviceTokens.set(id, token);
    sender.updated_at = iso(Date.now());
    return [200, { ...sender, token }];
  }],
  ["POST", /^\/v1\/sms\/senders\/([\w-]+)\/test$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const sender = find(s.smsSenders, id, "SMS sender");
    if (sender.kind === "android") throw new HttpError(400, "invalid_request", "Android devices are tested by sending them a message.");
    return [200, { ok: sender.credentials_set, latency_ms: 18, detail: sender.credentials_set ? undefined : "No credentials are stored for this sender." }];
  }],
  ["GET", /^\/v1\/sms\/senders\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, smsSenderView(find(s.smsSenders, id, "SMS sender"))];
  }],
  ["PATCH", /^\/v1\/sms\/senders\/([\w-]+)$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const sender = find(s.smsSenders, id, "SMS sender");
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    const enabledField = field(v, "enabled");
    if (typeof enabledField === "boolean") sender.enabled = enabledField;
    if (typeof field(v, "name") === "string" && String(field(v, "name")).trim()) sender.name = String(field(v, "name")).trim();
    if ("from_number" in v) {
      const rawFrom = field(v, "from_number");
      if (typeof rawFrom === "string" && rawFrom.trim() !== "") {
        const fromErr = smsFromMockError(sender.kind, rawFrom);
        if (fromErr) throw new HttpError(400, "invalid_request", fromErr);
      }
      sender.from_number = rawFrom === null ? null : String(rawFrom);
    }
    const configField = smsConfigMap(field(v, "config"));
    if (configField) {
      const merged: SmsSender["config"] = { ...sender.config };
      for (const [key, value] of Object.entries(configField)) {
        if (value === null) delete merged[key];
        else merged[key] = value;
      }
      sender.config = merged;
    }
    if (isObj(field(v, "credentials"))) sender.credentials_set = true;
    sender.updated_at = iso(Date.now());
    return [200, smsSenderView(sender)];
  }],
  ["DELETE", /^\/v1\/sms\/senders\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.smsSenders, id, "SMS sender");
    if (s.smsMessages.some((m) => m.sender_id === id && (m.status === "queued" || m.status === "sending"))) {
      throw new HttpError(409, "sms_sender_in_use", "Queued or sending SMS messages still use this sender; cancel them first.");
    }
    s.smsSenders = s.smsSenders.filter((x) => x.id !== id);
    s.smsDeviceTokens.delete(id);
    return [204, "", "text/plain"];
  }],
  ["POST", /^\/v1\/sms-gateway\/vonage\/([\w-]+)\/status$/, async ([, id = ""], req, url) => {
    const s = storeFor(req);
    const sender = s.smsSenders.find((x) => x.id === id);
    if (!sender || sender.kind !== "vonage" || !sender.enabled) throw new HttpError(404, "not_found", "There is no enabled vonage SMS sender with that id.");
    const params = new URLSearchParams(url.search);
    const bodyText = await readText(req);
    for (const [k, v] of new URLSearchParams(bodyText)) params.set(k, v);
    const secret = sender.config.callback_secret;
    if (secret && params.get("secret") !== secret) throw new HttpError(401, "unauthorized", "The Vonage callback secret is missing or wrong.");
    const messageId = (params.get("messageId") ?? "").trim();
    const status = (params.get("status") ?? "").trim().toLowerCase();
    const errCode = (params.get("err-code") ?? "").trim();
    if (!messageId || !status) throw new HttpError(400, "invalid_request", "messageId and status are required.");
    const m = s.smsMessages.find((x) => x.sender_id === id && x.provider_message_id === messageId);
    if (!m) return [200, "", "text/plain"];
    const terminal = ["delivered", "failed", "suppressed", "canceled"].includes(m.status);
    const now = iso(Date.now());
    if (!terminal && status === "delivered") {
      m.status = "delivered";
      m.delivered_at = now;
      m.sent_at = m.sent_at ?? now;
      m.updated_at = now;
    } else if (!terminal && (status === "failed" || status === "rejected" || status === "expired")) {
      m.status = "failed";
      m.last_error = errCode ? `vonage ${errCode}` : "vonage: delivery failed";
      m.updated_at = now;
      if (errCode === "3" || errCode === "4" || errCode === "9") {
        s.suppressions.unshift({ id: newId("sup_"), type: "sms", address: m.to, domain: null, reason: m.last_error, notes: `vonage err-code ${errCode}`, created_at: now });
      }
    } else if (!terminal && (status === "sent" || status === "accepted") && !m.sent_at) {
      m.sent_at = now;
      m.updated_at = now;
    }
    return [200, "", "text/plain"];
  }],
  ["GET", /^\/v1\/sms\/messages$/, (_m, req, url) => {
    const s = storeFor(req);
    const status = url.searchParams.get("status") ?? "";
    const senderId = url.searchParams.get("sender_id") ?? "";
    const to = (url.searchParams.get("to") ?? url.searchParams.get("q") ?? "").replaceAll(" ", "");
    const digits = stripSpaces;
    const items = [...s.smsMessages]
      .toSorted((a, b) => b.created_at.localeCompare(a.created_at))
      .filter((m) => (!status || m.status === status) && (!senderId || m.sender_id === senderId) && (!to || digits(m.to).includes(to)));
    return [200, page(items, url)];
  }],
  ["POST", /^\/v1\/sms\/messages$/, async (_m, req) => {
    const s = storeFor(req);
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    let body = typeof field(v, "body") === "string" ? String(field(v, "body")) : "";
    const templateId = typeof field(v, "template_id") === "string" ? String(field(v, "template_id")).trim() : "";
    let tplVer = field(v, "template_version");
    if (templateId) {
      if (body.trim() !== "") throw new HttpError(400, "invalid_request", "Send either body or template_id, not both.");
      const tpl = s.smsTemplates.find((x) => x.id === templateId);
      if (!tpl) throw new HttpError(404, "sms_template_not_found", "There is no SMS template with that id in this project.");
      body = renderSmsMock(tpl.body, field(v, "variables"));
      tplVer = tpl.version;
    }
    if (body.trim() === "") throw new HttpError(400, "invalid_request", "An SMS needs a body.");
    if ([...body].length > 1600) throw new HttpError(400, "invalid_request", "body must be 1–1600 characters.");
    const mediaRaw = field(v, "media_urls");
    let mediaUrls: string[] = [];
    if (mediaRaw !== undefined) {
      if (!Array.isArray(mediaRaw) || mediaRaw.length > 10 || mediaRaw.some((u) => typeof u !== "string" || !/^https?:\/\/\S+$/.test(u.trim()))) {
        throw new HttpError(400, "invalid_request", "media_urls must be at most 10 http(s) URLs.");
      }
      mediaUrls = mediaRaw.map((u) => String(u).trim());
    }
    const requested = typeof field(v, "sender_id") === "string" ? String(field(v, "sender_id")) : "";
    const inReplyTo = typeof field(v, "in_reply_to") === "string" ? String(field(v, "in_reply_to")).trim() : "";
    let to = typeof field(v, "to") === "string" ? String(field(v, "to")).trim() : "";
    let sender = requested ? s.smsSenders.find((x) => x.id === requested) : undefined;
    let replyInbound: (typeof s.smsInboundMessages)[number] | undefined;
    if (inReplyTo) {
      replyInbound = s.smsInboundMessages.find((x) => x.id === inReplyTo);
      if (!replyInbound) throw new HttpError(404, "sms_inbound_not_found", "No such inbound SMS message in this project.");
      if (!/^\+[\d ]+$/.test(replyInbound.from_number.trim())) {
        throw new HttpError(409, "sms_reply_not_possible", "That inbound message did not come from a phone number, so there is no number to reply to.");
      }
      if (to && digitsOnly(to) !== digitsOnly(replyInbound.from_number)) {
        throw new HttpError(400, "invalid_request", "to does not match the inbound message's from_number; with in_reply_to, to must be absent or equal to it.");
      }
      to = replyInbound.from_number.trim();
      sender = s.smsSenders.find((x) => x.id === replyInbound?.sender_id);
      if (!sender) throw new HttpError(409, "sms_reply_not_possible", "The sender that received that inbound message no longer exists, so there is no identity to reply from.");
      if (sender.from_number && !sender.from_number.trim().startsWith("+")) {
        throw new HttpError(409, "sms_reply_not_possible", "That message arrived on an alphanumeric Sender ID, which cannot receive replies; there is no number to reply from.");
      }
      if (requested && requested !== sender.id) {
        throw new HttpError(400, "invalid_request", "sender_id does not match the inbound message's receiving sender; with in_reply_to, sender_id must be absent or equal to it.");
      }
    }
    if (!sender) sender = s.smsSenders.find((x) => x.enabled);
    if (!to) throw new HttpError(400, "invalid_request", "An SMS needs a destination number (or in_reply_to).");
    if (!sender) throw new HttpError(409, "no_sms_sender", "No enabled SMS sender is configured for this project.");
    if (!sender.enabled) throw new HttpError(409, "sms_sender_disabled", "The chosen SMS sender is disabled.");
    const suppressed = s.suppressions.some((x) => x.type === "sms" && x.address && digitsOnly(x.address) === digitsOnly(to));
    if (mediaUrls.length > 0 && !suppressed && sender.kind !== "twilio" && sender.kind !== "plivo" && sender.kind !== "telnyx" && sender.kind !== "http") {
      throw new HttpError(400, "unsupported_media", "MMS media_urls are only supported by twilio, plivo, telnyx and http senders; the sns, vonage and android kinds cannot carry attachments.");
    }
    const now = iso(Date.now());
    const viaDevice = sender.kind === "android";
    const metadata = asJsonObject(field(v, "metadata"));
    if (replyInbound) metadata.reply_to = replyInbound.id;
    const scheduledRaw = typeof field(v, "scheduled_at") === "string" ? String(field(v, "scheduled_at")) : "";
    const scheduledAt = scheduledRaw && Date.parse(scheduledRaw) > Date.now() ? scheduledRaw : "";
    if (scheduledRaw && !scheduledAt) throw new HttpError(400, "invalid_request", "scheduled_at must be a future RFC 3339 timestamp.");
    const scheduled = !suppressed && scheduledAt !== "";
    const m = {
      id: newId("sms_"), sender_id: sender.id, to: to.trim(), body,
      ...(mediaUrls.length > 0 ? { media_urls: mediaUrls } : {}),
      ...(Object.keys(metadata).length > 0 ? { metadata } : {}),
      ...(scheduled ? { scheduled_at: scheduledAt } : {}),
      ...(templateId ? { template_id: templateId, template_version: Number(tplVer) } : {}),
      status: suppressed ? "suppressed" : scheduled ? "scheduled" : viaDevice ? "queued" : "sent",
      attempts: scheduled ? 0 : viaDevice ? 0 : 1,
      provider_message_id: scheduled || viaDevice ? null : `SMmock${Date.now().toString(36)}`,
      last_error: null, created_at: now, updated_at: now, sent_at: scheduled || viaDevice ? null : now,
    };
    s.smsMessages.unshift(m);
    return [201, m];
  }],
  ["POST", /^\/v1\/sms\/messages\/([\w-]+)\/resend$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const src = find(s.smsMessages, id, "SMS message");
    if (src.status !== "sent" && src.status !== "delivered" && src.status !== "failed") {
      throw new HttpError(409, "sms_not_resendable", "Only a sent, delivered or failed SMS message can be resent.");
    }
    const sender = s.smsSenders.find((x) => x.id === src.sender_id) ?? s.smsSenders.find((x) => x.enabled);
    const now = iso(Date.now());
    const viaDevice = sender?.kind === "android";
    const m = {
      ...src,
      id: newId("sms_"), sender_id: sender?.id ?? src.sender_id,
      status: viaDevice ? "queued" : "sent",
      attempts: viaDevice ? 0 : 1,
      provider_message_id: viaDevice ? null : `SMmock${Date.now().toString(36)}`,
      last_error: null, sent_at: viaDevice ? null : now, delivered_at: null,
      metadata: { ...src.metadata, resend_of: src.id },
      created_at: now, updated_at: now,
    };
    s.smsMessages.unshift(m);
    return [201, m];
  }],
  ["POST", /^\/v1\/sms\/messages\/([\w-]+)\/cancel$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const m = find(s.smsMessages, id, "SMS message");
    if (m.status !== "queued" && m.status !== "scheduled") throw new HttpError(409, "sms_not_cancellable", `A ${m.status} SMS message cannot be cancelled.`);
    m.status = "canceled";
    m.updated_at = iso(Date.now());
    return [200, m];
  }],
  ["GET", /^\/v1\/sms\/messages\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, find(s.smsMessages, id, "SMS message")];
  }],
  // --- Push channel (WebPush contract) ---
  ["GET", /^\/v1\/push\/vapid-public-key$/, () => [200, { public_key: PUSH_VAPID_PUBLIC_KEY }]],
  ["GET", /^\/v1\/push\/senders$/, (_m, req) => {
    const s = storeFor(req);
    return [200, { data: [...s.pushSenders], next_cursor: null }];
  }],
  ["POST", /^\/v1\/push\/senders$/, async (_m, req) => {
    const s = storeFor(req);
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    const name = field(v, "name");
    const kind = field(v, "kind");
    if (typeof name !== "string" || !name.trim() || (kind !== "fcm" && kind !== "apns" && kind !== "ntfy" && kind !== "gotify")) {
      throw new HttpError(400, "invalid_request", "name and a kind of fcm, apns, ntfy or gotify are required.");
    }
    const credsObj = field(v, "credentials");
    const credStr = (k: string) => {
      const raw = isObj(credsObj) ? field(credsObj, k) : undefined;
      return typeof raw === "string" ? raw : "";
    };
    const cfgObj = field(v, "config");
    const cfgStr = (k: string) => {
      const raw = isObj(cfgObj) ? field(cfgObj, k) : undefined;
      return typeof raw === "string" ? raw : "";
    };
    const email = credStr("service_account_email") || credStr("client_email");
    const privateKey = credStr("private_key");
    if (kind === "fcm") {
      if (!cfgStr("project_id").trim() || !email.trim() || !privateKey.trim()) {
        throw new HttpError(400, "invalid_request", "An fcm push sender needs config.project_id, credentials.service_account_email and credentials.private_key.");
      }
    } else if (kind === "ntfy") {
      if (!cfgStr("server_url").trim()) {
        throw new HttpError(400, "invalid_request", "A ntfy push sender needs config.server_url.");
      }
    } else if (kind === "gotify") {
      if (!cfgStr("server_url").trim()) {
        throw new HttpError(400, "invalid_request", "A gotify push sender needs config.server_url.");
      }
      if (!credStr("token").trim()) {
        throw new HttpError(400, "invalid_request", "A gotify push sender needs credentials.token (the Gotify application token).");
      }
    } else if (!cfgStr("team_id").trim() || !cfgStr("key_id").trim() || !cfgStr("bundle_id").trim() || !privateKey.trim()) {
      throw new HttpError(400, "invalid_request", "An apns push sender needs config.team_id, config.key_id, config.bundle_id and credentials.private_key.");
    }
    const now = iso(Date.now());
    const snd = {
      id: newId("pushsnd_"), kind, name: name.trim(),
      enabled: typeof field(v, "enabled") === "boolean" ? Boolean(field(v, "enabled")) : true,
      config: kind === "fcm"
        ? { project_id: cfgStr("project_id").trim() }
        : kind === "ntfy"
          ? { server_url: cfgStr("server_url").trim(), ...(cfgStr("topic").trim() !== "" ? { topic: cfgStr("topic").trim() } : {}) }
          : kind === "gotify"
            ? { server_url: cfgStr("server_url").trim() }
            : {
              team_id: cfgStr("team_id").trim(), key_id: cfgStr("key_id").trim(),
              bundle_id: cfgStr("bundle_id").trim(),
              production: isObj(cfgObj) ? field(cfgObj, "production") === true : false,
            },
      credentials_set: true, created_at: now, updated_at: now,
    };
    s.pushSenders.push(snd);
    return [201, snd];
  }],
  ["GET", /^\/v1\/push\/senders\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, find(s.pushSenders, id, "Push sender")];
  }],
  ["PATCH", /^\/v1\/push\/senders\/([\w-]+)$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const snd = find(s.pushSenders, id, "Push sender");
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    if (typeof field(v, "name") === "string" && String(field(v, "name")).trim()) snd.name = String(field(v, "name")).trim();
    if (typeof field(v, "enabled") === "boolean") snd.enabled = Boolean(field(v, "enabled"));
    const patchCfg = field(v, "config");
    if (isObj(patchCfg)) {
      for (const k of ["project_id", "team_id", "key_id", "bundle_id"] as const) {
        const val = field(patchCfg, k);
        if (typeof val === "string") snd.config = { ...snd.config, [k]: val };
      }
      const prod = field(patchCfg, "production");
      if (typeof prod === "boolean") snd.config = { ...snd.config, production: prod };
    }
    snd.updated_at = iso(Date.now());
    return [200, snd];
  }],
  ["DELETE", /^\/v1\/push\/senders\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.pushSenders, id, "Push sender");
    if (s.pushMessages.some((m) => m.sender_id === id && (m.status === "queued" || m.status === "sending"))
      || s.pushSubscriptions.some((x) => x.sender_id === id)) {
      throw new HttpError(409, "push_sender_in_use", "Queued or sending push messages, or bound subscriptions, still use this push sender; cancel them first.");
    }
    s.pushSenders = s.pushSenders.filter((x) => x.id !== id);
    return [204, "", "text/plain"];
  }],
  ["POST", /^\/v1\/push\/senders\/([\w-]+)\/test$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const snd = find(s.pushSenders, id, "Push sender");
    if (!snd.credentials_set) throw new HttpError(502, "push_probe_rejected", "The provider probe failed: no credentials stored.");
    // Mock probe: FCM would exchange a token, APNs signs locally; dev returns ok.
    return [200, { id: snd.id, kind: snd.kind, ok: true }];
  }],
  ["GET", /^\/v1\/push\/subscriptions$/, (_m, req, url) => {
    const s = storeFor(req);
    const senderId = url.searchParams.get("sender_id") ?? "";
    const items = [...s.pushSubscriptions]
      .toSorted((a, b) => b.created_at.localeCompare(a.created_at))
      .filter((x) => !senderId || x.sender_id === senderId);
    return [200, page(items, url)];
  }],
  ["POST", /^\/v1\/push\/subscriptions$/, async (_m, req) => {
    const s = storeFor(req);
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    const endpoint = field(v, "endpoint");
    if (typeof endpoint !== "string" || !endpoint.trim()) {
      throw new HttpError(400, "invalid_request", "endpoint is required.");
    }
    const ep = endpoint.trim();
    const senderId = typeof field(v, "sender_id") === "string" ? String(field(v, "sender_id")).trim() : "";
    const isURL = /^https?:\/\//.test(ep);
    let boundSender: string | null = null;
    if (isURL) {
      if (senderId) throw new HttpError(400, "invalid_request", "sender_id must be absent for WebPush subscriptions (an https endpoint).");
      const keys = field(v, "keys");
      if (!isObj(keys) || typeof field(keys, "p256dh") !== "string" || typeof field(keys, "auth") !== "string") {
        throw new HttpError(400, "invalid_request", "endpoint and keys.p256dh/keys.auth are required.");
      }
    } else {
      if (!senderId) throw new HttpError(400, "invalid_request", "sender_id is required for FCM/APNs device subscriptions.");
      const snd = s.pushSenders.find((x) => x.id === senderId);
      if (!snd) throw new HttpError(404, "push_sender_not_found", "No such push sender in this project.");
      if (!snd.enabled) throw new HttpError(400, "invalid_request", "That push sender is disabled.");
      boundSender = snd.id;
    }
    const now = iso(Date.now());
    const ua = typeof field(v, "user_agent") === "string" ? String(field(v, "user_agent")) : null;
    const existing = s.pushSubscriptions.find((x) => x.endpoint === ep);
    if (existing) {
      existing.user_agent = ua ?? existing.user_agent ?? null;
      existing.sender_id = boundSender;
      existing.status = "active";
      existing.expires_at = null;
      existing.updated_at = now;
      return [200, existing];
    }
    const sub = {
      id: newId("pushsub_"), endpoint: ep, sender_id: boundSender, user_agent: ua, status: "active",
      last_used_at: null, expires_at: null, created_at: now, updated_at: now,
    };
    s.pushSubscriptions.unshift(sub);
    return [201, sub];
  }],
  ["GET", /^\/v1\/push\/subscriptions\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, find(s.pushSubscriptions, id, "Push subscription")];
  }],
  ["DELETE", /^\/v1\/push\/subscriptions\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.pushSubscriptions, id, "Push subscription");
    if (s.pushMessages.some((m) => m.subscription_id === id && (m.status === "queued" || m.status === "sending"))) {
      throw new HttpError(409, "push_subscription_in_use", "Queued or sending push messages still use this subscription; cancel them first.");
    }
    s.pushSubscriptions = s.pushSubscriptions.filter((x) => x.id !== id);
    return [204, "", "text/plain"];
  }],
  ["GET", /^\/v1\/push\/messages$/, (_m, req, url) => {
    const s = storeFor(req);
    const status = url.searchParams.get("status") ?? "";
    const subId = url.searchParams.get("subscription_id") ?? "";
    const senderId = url.searchParams.get("sender_id") ?? "";
    const items = [...s.pushMessages]
      .toSorted((a, b) => b.created_at.localeCompare(a.created_at))
      .filter((m) => (!status || m.status === status) && (!subId || m.subscription_id === subId) && (!senderId || m.sender_id === senderId));
    return [200, page(items, url)];
  }],
  ["POST", /^\/v1\/push\/messages$/, async (_m, req) => {
    const s = storeFor(req);
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    const subId = field(v, "subscription_id");
    const title = field(v, "title");
    const body = field(v, "body");
    if (typeof subId !== "string" || typeof title !== "string" || title.trim() === "" || typeof body !== "string" || body.trim() === "") {
      throw new HttpError(400, "invalid_request", "A push needs subscription_id, title and body.");
    }
    const sub = s.pushSubscriptions.find((x) => x.id === subId);
    if (!sub) throw new HttpError(404, "push_subscription_not_found", "No such push subscription in this project.");
    if (sub.status === "gone") throw new HttpError(409, "push_subscription_gone", "That push subscription is gone.");
    const requestedSender = typeof field(v, "sender_id") === "string" ? String(field(v, "sender_id")).trim() : "";
    if (requestedSender && requestedSender !== (sub.sender_id ?? null)) {
      throw new HttpError(400, "invalid_request", "sender_id does not match the subscription's bound push sender.");
    }
    const now = iso(Date.now());
    // Mock delivery: sent at once, like the SMS twilio mock (no worker in dev).
    const m = {
      id: newId("push_"), subscription_id: subId, sender_id: sub.sender_id ?? null, title: title.trim(), body,
      url: typeof field(v, "url") === "string" ? String(field(v, "url")) : null,
      status: "sent", attempts: 1,
      provider_message_id: `mock-location-${Date.now().toString(36)}`,
      last_error: null, created_at: now, updated_at: now, sent_at: now,
    };
    sub.last_used_at = now;
    s.pushMessages.unshift(m);
    return [201, m];
  }],
  ["POST", /^\/v1\/push\/messages\/([\w-]+)\/cancel$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const m = find(s.pushMessages, id, "Push message");
    if (m.status !== "queued") throw new HttpError(409, "push_not_cancellable", `A ${m.status} push message cannot be cancelled.`);
    m.status = "canceled";
    m.updated_at = iso(Date.now());
    return [200, m];
  }],
  ["GET", /^\/v1\/push\/messages\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, find(s.pushMessages, id, "Push message")];
  }],
  ["POST", /^\/v1\/sms-gateway\/poll$/, () => [204, "", "text/plain"]],
  ["POST", /^\/v1\/sms-gateway\/heartbeat$/, async (_m, req) => {
    const s = storeFor(req);
    const v = await readJson(req);
    const auth = req.headers.authorization ?? "";
    const token = auth.replace(/^Bearer\s+/i, "");
    for (const [senderId, stored] of s.smsDeviceTokens) {
      if (stored === token) {
        const sender = s.smsSenders.find((x) => x.id === senderId);
        if (sender) {
          sender.last_seen_at = iso(Date.now());
          if (isObj(v)) {
            const batteryField = field(v, "battery_percent");
            if (typeof batteryField === "number") sender.battery_percent = batteryField;
            const signalField = field(v, "signal_dbm");
            if (typeof signalField === "number") sender.signal_dbm = signalField;
            if (typeof field(v, "app_version") === "string") sender.app_version = String(field(v, "app_version"));
          }
        }
      }
    }
    return [200, { min_interval_seconds: 30 }];
  }],
  ["POST", /^\/v1\/sms-gateway\/result$/, async (_m, req) => {
    const s = storeFor(req);
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    const m = s.smsMessages.find((x) => x.id === String(field(v, "message_id") ?? ""));
    if (!m) throw new HttpError(404, "not_found", "Unknown SMS message.");
    m.attempts += 1;
    if (field(v, "status") === "sent") {
      m.status = "sent";
      m.sent_at = iso(Date.now());
      m.provider_message_id = typeof field(v, "provider_message_id") === "string" ? String(field(v, "provider_message_id")) : m.provider_message_id;
    } else {
      m.status = "failed";
      m.last_error = typeof field(v, "error") === "string" ? String(field(v, "error")) : "The device reported a failure.";
    }
    m.updated_at = iso(Date.now());
    return [200, { ok: true }];
  }],
  ["GET", /^\/v1\/sms\/conversations$/, (_m, req, url) => {
    const s = storeFor(req);
    const senderId = url.searchParams.get("sender_id") ?? "";
    const q = (url.searchParams.get("q") ?? "").trim().toLowerCase();
    const norm = normSmsPeer;
    const byPeer = new Map<string, {
      peer_number: string; sender_id: string | null; last_direction: "outbound" | "inbound";
      last_body: string; last_status: string | null; last_action: string | null; last_at: string;
      message_count: number; outbound_count: number; inbound_count: number; suppressed: boolean;
    }>();
    const ingest = (peer: string, sid: string | null, dir: "outbound" | "inbound", body: string, status: string | null, action: string | null, at: string) => {
      if (senderId && sid !== senderId) return;
      const key = norm(peer);
      const cur = byPeer.get(key);
      const suppressed = s.suppressions.some((sup) => sup.type === "sms" && sup.address && norm(sup.address) === key);
      if (!cur) {
        byPeer.set(key, {
          peer_number: peer, sender_id: sid, last_direction: dir, last_body: body,
          last_status: status, last_action: action, last_at: at,
          message_count: 1, outbound_count: dir === "outbound" ? 1 : 0, inbound_count: dir === "inbound" ? 1 : 0,
          suppressed,
        });
        return;
      }
      cur.message_count += 1;
      if (dir === "outbound") cur.outbound_count += 1; else cur.inbound_count += 1;
      if (at >= cur.last_at) {
        cur.peer_number = peer;
        cur.sender_id = sid;
        cur.last_direction = dir;
        cur.last_body = body;
        cur.last_status = status;
        cur.last_action = action;
        cur.last_at = at;
      }
    };
    for (const m of s.smsMessages) ingest(m.to, m.sender_id, "outbound", m.body, m.status, null, m.created_at);
    for (const i of s.smsInboundMessages) ingest(i.from_number, i.sender_id, "inbound", i.body, null, i.action, i.received_at || i.created_at);
    const data = [...byPeer.values()]
      .filter((c) => !q || c.peer_number.toLowerCase().includes(q) || c.last_body.toLowerCase().includes(q))
      .toSorted((a, b) => b.last_at.localeCompare(a.last_at));
    return [200, { data }];
  }],
  ["GET", /^\/v1\/sms\/conversations\/([^/]+)$/, ([, rawPeer = ""], req) => {
    const s = storeFor(req);
    const peer = decodeURIComponent(rawPeer);
    const norm = normSmsPeer;
    const target = norm(peer);
    const messages = [
      ...s.smsMessages
        .filter((m) => norm(m.to) === target)
        .map((m) => ({
          id: m.id, direction: "outbound" as const, sender_id: m.sender_id,
          from_number: null, to_number: m.to, body: m.body, media_urls: m.media_urls ?? [],
          status: m.status, action: null, keyword: null, provider_message_id: m.provider_message_id,
          last_error: m.last_error, created_at: m.created_at, sent_at: m.sent_at, delivered_at: m.delivered_at ?? null,
        })),
      ...s.smsInboundMessages
        .filter((i) => norm(i.from_number) === target)
        .map((i) => ({
          id: i.id, direction: "inbound" as const, sender_id: i.sender_id,
          from_number: i.from_number, to_number: i.to_number, body: i.body, media_urls: i.media_urls ?? [],
          status: null, action: i.action, keyword: i.keyword, provider_message_id: i.provider_message_id,
          last_error: null, created_at: i.received_at || i.created_at, sent_at: null, delivered_at: null,
        })),
    ].toSorted((a, b) => a.created_at.localeCompare(b.created_at) || a.id.localeCompare(b.id));
    const suppressed = s.suppressions.some((sup) => sup.type === "sms" && sup.address && norm(sup.address) === target);
    return [200, { peer_number: peer, suppressed, messages }];
  }],
  ["GET", /^\/v1\/sms\/inbound$/, (_m, req, url) => {
    const s = storeFor(req);
    const senderId = url.searchParams.get("sender_id") ?? "";
    const from = (url.searchParams.get("from_number") ?? "").replaceAll(" ", "");
    const action = url.searchParams.get("action") ?? "";
    const items = [...s.smsInboundMessages]
      .toSorted((a, b) => b.created_at.localeCompare(a.created_at))
      .filter((m) => (!senderId || m.sender_id === senderId) && (!action || m.action === action) && (!from || m.from_number.replaceAll(" ", "").includes(from)));
    return [200, page(items, url)];
  }],
  ["GET", /^\/v1\/sms\/inbound\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, find(s.smsInboundMessages, id, "Inbound SMS message")];
  }],
  ["POST", /^\/v1\/sms-gateway\/inbound$/, async (_m, req) => {
    const s = storeFor(req);
    const token = (req.headers.authorization ?? "").replace(/^Bearer\s+/i, "");
    let senderId = "";
    for (const [id, stored] of s.smsDeviceTokens) if (stored === token) senderId = id;
    const sender = s.smsSenders.find((x) => x.id === senderId);
    if (!sender || sender.kind !== "android" || !sender.enabled) throw new HttpError(404, "not_found", "No such SMS device.");
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    const from = typeof field(v, "from_number") === "string" ? String(field(v, "from_number")).trim() : "";
    const bodyText = typeof field(v, "body") === "string" ? String(field(v, "body")) : "";
    if (!from || !bodyText) throw new HttpError(400, "invalid_request", "from_number and body are required.");
    const { keyword, action } = smsInboundKeyword(bodyText);
    let suppressionId: string | null = null;
    if (action === "opt_out") {
      suppressionId = newId("sup_");
      s.suppressions.unshift({ id: suppressionId, type: "sms", address: from, domain: null, reason: `sms opt-out keyword ${keyword}`, notes: `keyword ${keyword}, sender ${sender.id}`, created_at: iso(Date.now()) });
    } else if (action === "opt_in") {
      s.suppressions = s.suppressions.filter((x) => !(x.type === "sms" && x.address === from));
    }
    const now = iso(Date.now());
    const m = {
      id: newId("smsin_"), sender_id: sender.id, from_number: from,
      to_number: typeof field(v, "to_number") === "string" ? String(field(v, "to_number")) : null,
      body: bodyText, keyword, action, suppression_id: suppressionId,
      provider_message_id: typeof field(v, "provider_message_id") === "string" ? String(field(v, "provider_message_id")) : null,
      received_at: typeof field(v, "received_at") === "string" ? String(field(v, "received_at")) : now,
      created_at: now,
    };
    s.smsInboundMessages.unshift(m);
    sender.last_seen_at = now;
    return [201, m];
  }],
  ["POST", /^\/v1\/sms-gateway\/twilio\/([\w-]+)$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const sender = s.smsSenders.find((x) => x.id === id);
    if (!sender || sender.kind !== "twilio" || !sender.enabled) throw new HttpError(404, "not_found", "There is no enabled twilio SMS sender with that id.");
    // The mock stores no Twilio auth token to verify against; a missing
    // signature header is the failure it can honestly mirror.
    if (!req.headers["x-twilio-signature"]) throw new HttpError(401, "unauthorized", "The Twilio webhook signature is missing or wrong.");
    const params = new URLSearchParams(await readText(req));
    const from = (params.get("From") ?? "").trim();
    if (!from) throw new HttpError(400, "invalid_request", "From is required.");
    const bodyText = params.get("Body") ?? "";
    const { keyword, action } = smsInboundKeyword(bodyText);
    let suppressionId: string | null = null;
    if (action === "opt_out") {
      suppressionId = newId("sup_");
      s.suppressions.unshift({ id: suppressionId, type: "sms", address: from, domain: null, reason: `sms opt-out keyword ${keyword}`, notes: `keyword ${keyword}, sender ${sender.id}`, created_at: iso(Date.now()) });
    } else if (action === "opt_in") {
      s.suppressions = s.suppressions.filter((x) => !(x.type === "sms" && x.address === from));
    }
    const numMedia = Number.parseInt(params.get("NumMedia") ?? "", 10);
    const mediaUrls: string[] = [];
    const mediaCount = Number.isFinite(numMedia) && numMedia > 0 ? Math.min(numMedia, 10) : params.get("MediaUrl0") ? 1 : 0;
    for (let i = 0; i < mediaCount; i += 1) {
      const u = (params.get(`MediaUrl${i}`) ?? "").trim();
      if (/^https?:\/\/\S+$/.test(u)) mediaUrls.push(u);
    }
    const now = iso(Date.now());
    s.smsInboundMessages.unshift({
      id: newId("smsin_"), sender_id: sender.id, from_number: from,
      to_number: params.get("To") ?? null, body: bodyText, ...(mediaUrls.length > 0 ? { media_urls: mediaUrls } : {}), keyword, action,
      suppression_id: suppressionId, provider_message_id: params.get("MessageSid") ?? null,
      received_at: now, created_at: now,
    });
    return [200, "", "text/plain"];
  }],
  ["POST", /^\/v1\/sms-gateway\/twilio\/([\w-]+)\/status$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const sender = s.smsSenders.find((x) => x.id === id);
    if (!sender || sender.kind !== "twilio" || !sender.enabled) throw new HttpError(404, "not_found", "There is no enabled twilio SMS sender with that id.");
    if (!req.headers["x-twilio-signature"]) throw new HttpError(401, "unauthorized", "The Twilio webhook signature is missing or wrong.");
    const params = new URLSearchParams(await readText(req));
    const sid = (params.get("MessageSid") ?? "").trim();
    const status = (params.get("MessageStatus") ?? "").trim().toLowerCase();
    if (!sid || !status) throw new HttpError(400, "invalid_request", "MessageSid and MessageStatus are required.");
    const m = s.smsMessages.find((x) => x.sender_id === id && x.provider_message_id === sid);
    // Unknown MessageSid: 200 ignored (callback races are normal), as on the server.
    if (!m) return [200, "", "text/plain"];
    const terminal = m.status === "delivered" || m.status === "failed" || m.status === "suppressed" || m.status === "canceled";
    const now = iso(Date.now());
    if (!terminal && status === "delivered") {
      m.status = "delivered";
      m.delivered_at = now;
      m.sent_at = m.sent_at ?? now;
      m.updated_at = now;
    } else if (!terminal && (status === "failed" || status === "undelivered")) {
      const code = (params.get("ErrorCode") ?? "").trim();
      const detail = (params.get("ErrorMessage") ?? "").trim();
      m.status = "failed";
      m.last_error = detail ? `twilio ${code}: ${detail}` : code ? `twilio ${code}` : "twilio reported a delivery failure";
      m.updated_at = now;
      if (["30006", "30007", "21610", "21614"].includes(code) && !s.suppressions.some((x) => x.type === "sms" && x.address === m.to)) {
        s.suppressions.unshift({ id: newId("sup_"), type: "sms", address: m.to, domain: null, reason: `sms provider permanent rejection: ${m.last_error}`, notes: null, created_at: now });
      }
    } else if (!terminal && status === "sent" && !m.sent_at) {
      m.sent_at = now;
      m.updated_at = now;
    }
    return [200, "", "text/plain"];
  }],
  ["GET", /^\/v1\/providers$/, (_m, req) => {
    const s = storeFor(req);
    return [200, { data: s.providers.map((p) => providerOut(s, p)) }];
  }],
  ["POST", /^\/v1\/providers$/, async (_m, req) => {
    const s = storeFor(req);
    const parsed = parseProvider(await readJson(req), undefined);
    if (s.providers.some((p) => p.name === parsed.name)) throw new HttpError(409, "provider_exists", "A provider with that name already exists in this project.");
    const now = iso(Date.now());
    const p: S["Provider"] = {
      id: newId("pv_"),
      name: parsed.name ?? "",
      type: parsed.type ?? "smtp",
      region: parsed.type === "ses" ? parsed.region ?? null : null,
      host: parsed.type === "smtp" || parsed.type === "postmark" || parsed.type === "mailgun" || parsed.type === "sendgrid" || parsed.type === "brevo" || parsed.type === "scaleway" || parsed.type === "mailjet" || parsed.type === "sparkpost" || parsed.type === "cloudflare" || parsed.type === "resend" || parsed.type === "mailersend" ? parsed.host ?? null : null,
      port: parsed.type === "smtp" ? parsed.port ?? 587 : null,
      security: parsed.type === "smtp" ? parsed.security ?? "starttls" : null,
      helo: parsed.type === "smtp" || parsed.type === "direct" ? parsed.helo ?? null : null,
      credentials_set: false,
      created_at: now,
      updated_at: now,
    };
    s.providers.push(p);
    s.providerCreds.set(p.id, parsed.creds);
    return [201, providerOut(s, p)];
  }],
  ["GET", /^\/v1\/providers\/health$/, (_m, req) => {
    const s = storeFor(req);
    const now = Date.now();
    const health = (p: S["Provider"]) => {
      if (p.id === SES_PROVIDER_ID) return { provider_id: p.id, name: p.name, type: p.type, status: "healthy" as const, consecutive_failures: 0, cooldown_remaining_seconds: 0, last_success_at: iso(now - 5 * 60_000), last_failure_at: iso(now - 3 * 3_600_000), sends_24h: 128, successes_24h: 127, failures_24h: 1 };
      if (p.id === SMTP_PROVIDER_ID) return { provider_id: p.id, name: p.name, type: p.type, status: "cooldown" as const, consecutive_failures: 3, cooldown_remaining_seconds: 240, last_success_at: iso(now - 2 * 3_600_000), last_failure_at: iso(now - 60_000), sends_24h: 42, successes_24h: 39, failures_24h: 3 };
      return { provider_id: p.id, name: p.name, type: p.type, status: "healthy" as const, consecutive_failures: 0, cooldown_remaining_seconds: 0, last_success_at: null, last_failure_at: null, sends_24h: 0, successes_24h: 0, failures_24h: 0 };
    };
    return [200, { data: [...s.providers].toSorted((a, b) => a.name.localeCompare(b.name)).map(health) }];
  }],
  ["POST", /^\/v1\/providers\/([\w-]+)\/test-connection$/, ([, id = ""], req) => {
    // The mock cannot dial: ordinary hosts report a successful probe and a
    // host named "unreachable" reports the ok:false dial-failure shape.
    const s = storeFor(req);
    const p = find(s.providers, id, "provider");
    if (p.type === "smtp" && (p.host ?? "").includes("unreachable")) {
      return [200, { provider_id: p.id, ok: false, latency_ms: 250, detail: `connect smtp: dial tcp ${p.host}:${p.port ?? 587}: connection refused` }];
    }
    return [200, { provider_id: p.id, ok: true, latency_ms: 25 }];
  }],
  ["GET", /^\/v1\/providers\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, providerOut(s, find(s.providers, id, "provider"))];
  }],
  ["PATCH", /^\/v1\/providers\/([\w-]+)$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const p = find(s.providers, id, "provider");
    const parsed = parseProvider(await readJson(req), p);
    if (parsed.type !== undefined && parsed.type !== p.type) throw new HttpError(400, "invalid_request", "A provider's type cannot be changed; create a new provider instead.");
    if (parsed.name !== undefined && s.providers.some((x) => x.id !== p.id && x.name === parsed.name)) throw new HttpError(409, "provider_exists", "A provider with that name already exists in this project.");
    const creds = { ...s.providerCreds.get(p.id), ...parsed.creds };
    if (p.type === "ses" || p.type === "sesv2") {
      if ((parsed.region ?? p.region ?? "") === "") throw new HttpError(400, "invalid_request", "An ses provider needs a region.");
      if (!creds.access_key_id || !creds.secret_access_key) throw new HttpError(400, "invalid_request", "An ses provider needs access_key_id and secret_access_key.");
    } else if (p.type === "sendgrid") {
      if (!creds.api_key || creds.api_key.trim() === "") throw new HttpError(400, "invalid_request", "A sendgrid provider needs api_key.");
    } else if (p.type === "postmark") {
      if (!creds.server_token || creds.server_token.trim() === "") throw new HttpError(400, "invalid_request", "A postmark provider needs server_token.");
      if (Boolean(creds.webhook_username) !== Boolean(creds.webhook_password)) throw new HttpError(400, "invalid_request", "webhook_username and webhook_password must be set together or both cleared.");
    } else if (p.type === "mailgun") {
      if (!creds.api_key || creds.api_key.trim() === "") throw new HttpError(400, "invalid_request", "A mailgun provider needs api_key.");
    } else if (p.type === "brevo") {
      if (!creds.api_key || creds.api_key.trim() === "") throw new HttpError(400, "invalid_request", "A brevo provider needs api_key.");
      if (Boolean(creds.webhook_username) !== Boolean(creds.webhook_password)) throw new HttpError(400, "invalid_request", "webhook_username and webhook_password must be set together or both cleared.");    } else if (p.type === "sparkpost") {
      if (!creds.api_key || creds.api_key.trim() === "") throw new HttpError(400, "invalid_request", "A sparkpost provider needs api_key.");
      if (Boolean(creds.webhook_username) !== Boolean(creds.webhook_password)) throw new HttpError(400, "invalid_request", "webhook_username and webhook_password must be set together or both cleared.");
    } else if (p.type === "cloudflare") {
      if (!creds.api_token || creds.api_token.trim() === "") throw new HttpError(400, "invalid_request", "A cloudflare provider needs api_token.");
      if (!creds.account_id || creds.account_id.trim() === "") throw new HttpError(400, "invalid_request", "A cloudflare provider needs account_id.");
      if (Boolean(creds.webhook_username) !== Boolean(creds.webhook_password)) throw new HttpError(400, "invalid_request", "webhook_username and webhook_password must be set together or both cleared.");
    } else if ((parsed.host ?? p.host ?? "") === "") {
      throw new HttpError(400, "invalid_request", "An smtp provider needs a host.");
    }
    if (parsed.name !== undefined) p.name = parsed.name;
    if (parsed.region !== undefined) p.region = parsed.region;
    if (parsed.host !== undefined) p.host = parsed.host;
    if (parsed.port !== undefined) p.port = parsed.port;
    if (parsed.security !== undefined) p.security = parsed.security;
    if (parsed.helo !== undefined) p.helo = parsed.helo;
    s.providerCreds.set(p.id, creds);
    p.updated_at = iso(Date.now());
    return [200, providerOut(s, p)];
  }],
  ["DELETE", /^\/v1\/providers\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.providers, id, "provider");
    if (s.domains.some((d) => d.provider_id === id || (d.provider_chain ?? []).includes(id))) throw new HttpError(409, "provider_in_use", "A domain still selects this provider; change the domain's provider selection first.");
    s.providers = s.providers.filter((p) => p.id !== id);
    s.providerCreds.delete(id);
    return [204, "", "text/plain"];
  }],
  ["GET", /^\/v1\/direct-warmup-schedules$/, (_m, req) => {
    const s = storeFor(req);
    const data = [...s.warmupSchedules].toSorted((a, b) => a.scope.localeCompare(b.scope) || a.target.localeCompare(b.target) || a.id.localeCompare(b.id)).map(warmupOut);
    return [200, { data }];
  }],
  ["POST", /^\/v1\/direct-warmup-schedules$/, async (_m, req) => {
    const s = storeFor(req);
    const parsed = parseWarmupFields(await readJson(req));
    if (!parsed.scope || !parsed.target) throw new HttpError(400, "invalid_request", "scope and target are required.");
    const startDate = parsed.start_date ?? new Date().toISOString().slice(0, 10);
    const initialCap = parsed.initial_cap ?? 1;
    const dailyIncrement = parsed.daily_increment ?? 1;
    const maxCap = parsed.max_cap ?? (initialCap > 1 ? initialCap : 1);
    warmupValues(initialCap, dailyIncrement, maxCap);
    if (s.warmupSchedules.some((w) => w.scope === parsed.scope && w.target === parsed.target)) {
      throw new HttpError(409, "warmup_schedule_exists", "A warm-up schedule for that scope and target already exists in this project.");
    }
    const now = iso(Date.now());
    const w: S["DirectWarmupSchedule"] = {
      id: newId("wus_"), scope: parsed.scope, target: parsed.target, start_date: startDate,
      initial_cap: initialCap, daily_increment: dailyIncrement, max_cap: maxCap, enabled: parsed.enabled ?? true,
      today_used: 0, today_cap: 0, created_at: now, updated_at: now,
    };
    s.warmupSchedules.push(w);
    return [201, warmupOut(w)];
  }],
  ["GET", /^\/v1\/direct-warmup-schedules\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const w = s.warmupSchedules.find((x) => x.id === id);
    if (!w) throw new HttpError(404, "not_found", "There is no warm-up schedule with that id in this project.");
    return [200, warmupOut(w)];
  }],
  ["PATCH", /^\/v1\/direct-warmup-schedules\/([\w-]+)$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const w = s.warmupSchedules.find((x) => x.id === id);
    if (!w) throw new HttpError(404, "not_found", "There is no warm-up schedule with that id in this project.");
    const body = await readJson(req);
    const parsed = parseWarmupFields(body, w);
    if (Object.keys(parsed).length === 0) throw new HttpError(400, "invalid_request", "Send at least one schedule field to update.");
    const next = {
      scope: parsed.scope ?? w.scope,
      target: parsed.target ?? w.target,
      start_date: parsed.start_date ?? w.start_date,
      initial_cap: parsed.initial_cap ?? w.initial_cap,
      daily_increment: parsed.daily_increment ?? w.daily_increment,
      max_cap: parsed.max_cap ?? (parsed.initial_cap !== undefined && parsed.initial_cap > w.max_cap ? parsed.initial_cap : w.max_cap),
      enabled: parsed.enabled ?? w.enabled,
    };
    warmupValues(next.initial_cap, next.daily_increment, next.max_cap);
    if (s.warmupSchedules.some((x) => x.id !== w.id && x.scope === next.scope && x.target === next.target)) {
      throw new HttpError(409, "warmup_schedule_exists", "A warm-up schedule for that scope and target already exists in this project.");
    }
    Object.assign(w, next, { updated_at: iso(Date.now()) });
    return [200, warmupOut(w)];
  }],
  ["DELETE", /^\/v1\/direct-warmup-schedules\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const i = s.warmupSchedules.findIndex((x) => x.id === id);
    if (i < 0) throw new HttpError(404, "not_found", "There is no warm-up schedule with that id in this project.");
    s.warmupSchedules.splice(i, 1);
    return [204, "", "text/plain"];
  }],
  ["GET", /^\/v1\/inbound-routes$/, (_m, req) => {
    const s = storeFor(req);
    const data = [...s.inboundRoutes].toSorted((a, b) => a.position - b.position || a.created_at.localeCompare(b.created_at) || a.id.localeCompare(b.id));
    return [200, { data }];
  }],
  ["POST", /^\/v1\/inbound-routes$/, async (_m, req) => {
    const s = storeFor(req);
    const parsed = parseInboundRoute(s, await readJson(req), undefined);
    const now = iso(Date.now());
    const route: S["InboundRoute"] = {
      id: newId("inr_"),
      position: parsed.position ?? (s.inboundRoutes.reduce((max, r) => Math.max(max, r.position), 0) + (s.inboundRoutes.length > 0 ? 1 : 0)),
      enabled: parsed.enabled ?? true,
      name: parsed.name ?? "",
      conditions: parsed.conditions ?? {},
      action: parsed.action ?? "store",
      action_config: parsed.actionConfig ?? {},
      created_at: now,
      updated_at: now,
    };
    s.inboundRoutes.push(route);
    return [201, route];
  }],
  ["POST", /^\/v1\/inbound-routes\/test$/, async (_m, req) => {
    const s = storeFor(req);
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_json", "The request body is not valid inbound route test JSON.");
    const mailboxList = (raw: unknown, name: string, required: boolean): string[] => {
      if (raw === undefined) {
        if (required) throw new HttpError(400, "invalid_request", `${name} must have at least one envelope recipient.`);
        return [];
      }
      if (!Array.isArray(raw) || raw.length > 100) throw new HttpError(400, "invalid_request", `${name} must have at most 100 entries.`);
      if (required && raw.length === 0) throw new HttpError(400, "invalid_request", `${name} must have at least one envelope recipient.`);
      return raw.map((x) => {
        if (typeof x !== "string" || (name === "recipients" ? !MAILBOX_RE.test(x.trim()) : x.trim() === "" || [...x.trim()].length > 320)) {
          throw new HttpError(400, "invalid_request", name === "recipients" ? "recipients must be an email address of at most 320 characters." : "to entries must be non-empty addresses of at most 320 characters.");
        }
        return x.trim();
      });
    };
    const recipients = mailboxList(field(v, "recipients"), "recipients", true);
    const to = mailboxList(field(v, "to"), "to", false);
    const optText = (raw: unknown, name: string): string => {
      if (raw === undefined) return "";
      if (typeof raw !== "string" || [...raw].length > 1000) throw new HttpError(400, "invalid_request", `${name} must be at most 1000 characters.`);
      return raw.trim();
    };
    const from = optText(field(v, "from"), "from");
    const subject = optText(field(v, "subject"), "subject");
    const headersRaw = field(v, "headers");
    if (headersRaw !== undefined && !Array.isArray(headersRaw)) throw new HttpError(400, "invalid_request", "headers must have at most 100 entries.");
    if (Array.isArray(headersRaw) && headersRaw.length > 100) throw new HttpError(400, "invalid_request", "headers must have at most 100 entries.");
    const headers = (Array.isArray(headersRaw) ? headersRaw : []).map((h) => {
      if (!isObj(h)) throw new HttpError(400, "invalid_request", "headers.name is required (at most 200 characters, no spaces or colon).");
      const name = field(h, "name");
      const value = field(h, "value");
      if (typeof name !== "string" || name.trim() === "" || [...name.trim()].length > 200 || /[\s:]/.test(name.trim())) {
        throw new HttpError(400, "invalid_request", "headers.name is required (at most 200 characters, no spaces or colon).");
      }
      if (typeof value !== "string" || [...value].length > 1000) throw new HttpError(400, "invalid_request", "headers.value must be at most 1000 characters.");
      return { name: name.trim(), value: value.trim() };
    });
    return [200, evaluateInboundRoutes(s, { recipients, to, from, subject, headers })];
  }],
  ["GET", /^\/v1\/inbound-routes\/([\w-]+)$/, ([, id = ""], req) => [200, find(storeFor(req).inboundRoutes, id, "inbound route")]],
  ["PATCH", /^\/v1\/inbound-routes\/([\w-]+)$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const route = find(s.inboundRoutes, id, "inbound route");
    const parsed = parseInboundRoute(s, await readJson(req), route);
    if (parsed.name === undefined && parsed.position === undefined && parsed.enabled === undefined && parsed.conditions === undefined && parsed.action === undefined && parsed.actionConfig === undefined) {
      throw new HttpError(400, "invalid_request", "Give at least one field to update.");
    }
    Object.assign(route, {
      ...(parsed.name !== undefined ? { name: parsed.name } : {}),
      ...(parsed.position !== undefined ? { position: parsed.position } : {}),
      ...(parsed.enabled !== undefined ? { enabled: parsed.enabled } : {}),
      ...(parsed.conditions !== undefined ? { conditions: parsed.conditions } : {}),
      ...(parsed.action !== undefined ? { action: parsed.action } : {}),
      ...(parsed.actionConfig !== undefined ? { action_config: parsed.actionConfig } : {}),
      updated_at: iso(Date.now()),
    });
    return [200, route];
  }],
  ["DELETE", /^\/v1\/inbound-routes\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.inboundRoutes, id, "inbound route");
    s.inboundRoutes = s.inboundRoutes.filter((x) => x.id !== id);
    return [204, "", "text/plain"];
  }],
  ["GET", /^\/v1\/inbound-sources$/, (_m, req) => {
    const s = storeFor(req);
    return [200, { data: s.inboundSources.map((src) => inboundSourceOut(s, src)) }];
  }],
  ["POST", /^\/v1\/inbound-sources$/, async (_m, req) => {
    const s = storeFor(req);
    const parsed = parseInboundSource(s, await readJson(req), undefined);
    if (s.inboundSources.some((x) => x.name === parsed.name)) throw new HttpError(409, "inbound_source_exists", "An inbound source with that name already exists in this project.");
    const now = iso(Date.now());
    const isPush = parsed.type === "push";
    const tokenBearing = isPush || parsed.type === "ses" || parsed.type === "mailgun" || parsed.type === "postmark" || parsed.type === "sendgrid" || parsed.type === "webhook";
    const { token, prefix } = tokenBearing ? newSourceToken() : { token: null, prefix: null };
    const src: S["InboundSource"] = {
      id: newId("src_"),
      name: parsed.name ?? "",
      type: parsed.type ?? "push",
      domain_id: parsed.domainId ?? null,
      enabled: parsed.enabled ?? true,
      host: parsed.host ?? null,
      port: parsed.port ?? null,
      username: parsed.username ?? null,
      credentials_set: false,
      token_prefix: prefix,
      cursor: "",
      last_used_at: null,
      created_at: now,
      updated_at: now,
    };
    s.inboundSources.push(src);
    if (!isPush) s.inboundSourceCreds.set(src.id, parsed.creds ?? {});
    return [201, { ...inboundSourceOut(s, src), token }];
  }],
  ["GET", /^\/v1\/inbound-sources\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, inboundSourceOut(s, find(s.inboundSources, id, "inbound source"))];
  }],
  ["PATCH", /^\/v1\/inbound-sources\/([\w-]+)$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const src = find(s.inboundSources, id, "inbound source");
    const parsed = parseInboundSource(s, await readJson(req), src);
    if (parsed.type !== undefined && parsed.type !== src.type) throw new HttpError(400, "invalid_request", "An inbound source's type cannot be changed; create a new source instead.");
    if (parsed.name !== undefined && s.inboundSources.some((x) => x.id !== src.id && x.name === parsed.name)) throw new HttpError(409, "inbound_source_exists", "An inbound source with that name already exists in this project.");
    if (parsed.name !== undefined) src.name = parsed.name;
    if (parsed.domainId !== undefined) src.domain_id = parsed.domainId;
    if (parsed.enabled !== undefined) src.enabled = parsed.enabled;
    if (parsed.host !== undefined) src.host = parsed.host;
    if (parsed.port !== undefined) src.port = parsed.port;
    if (parsed.username !== undefined) src.username = parsed.username;
    if (parsed.creds !== null) s.inboundSourceCreds.set(src.id, parsed.creds);
    src.updated_at = iso(Date.now());
    return [200, inboundSourceOut(s, src)];
  }],
  ["DELETE", /^\/v1\/inbound-sources\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.inboundSources, id, "inbound source");
    s.inboundSources = s.inboundSources.filter((x) => x.id !== id);
    s.inboundSourceCreds.delete(id);
    return [204, "", "text/plain"];
  }],
  ["POST", /^\/v1\/inbound-sources\/([\w-]+)\/rotate-token$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const src = find(s.inboundSources, id, "inbound source");
    if (src.type !== "push" && src.type !== "ses" && src.type !== "mailgun" && src.type !== "postmark") throw new HttpError(400, "invalid_request", "Only a push, ses, mailgun or postmark source has a token to rotate.");
    const { token, prefix } = newSourceToken();
    src.token_prefix = prefix;
    src.updated_at = iso(Date.now());
    return [200, { token, token_prefix: prefix }];
  }],
  ["GET", /^\/v1\/templates$/, (_m, req) => [200, { data: storeFor(req).templates.map(templateSummary) }]],
  ["POST", /^\/v1\/templates$/, async (_m, req) => {
    const s = storeFor(req);
    const parts = createTemplateParts(await readJson(req));
    if (s.templates.some((t) => t.name === parts.name)) throw new HttpError(409, "template_exists", "A template with that name already exists in this project.");
    const t: TemplateRecord = { id: newId("tp_"), name: parts.name, created_at: iso(Date.now()), versions: [newVersion(parts, 1)] };
    s.templates.unshift(t);
    return [201, templateOut(t)];
  }],
  ["GET", /^\/v1\/templates\/([\w-]+)$/, ([, id = ""], req) => [200, templateOut(find(storeFor(req).templates, id, "template"))]],
  ["PATCH", /^\/v1\/templates\/([\w-]+)$/, async ([, id = ""], req) => {
    const t = find(storeFor(req).templates, id, "template");
    const cur = templateVersion(t, 0);
    if (!cur) throw new HttpError(404, "not_found", "There is no template with that id in this project.");
    t.versions.unshift(newVersion(updateTemplateParts(await readJson(req), cur), cur.version + 1));
    return [200, templateOut(t)];
  }],
  ["DELETE", /^\/v1\/templates\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.templates, id, "template");
    s.templates = s.templates.filter((t) => t.id !== id);
    return [204, "", "text/plain"];
  }],
  ["GET", /^\/v1\/templates\/([\w-]+)\/versions$/, ([, id = ""], req) => {
    const t = find(storeFor(req).templates, id, "template");
    return [200, { data: t.versions.map((v) => ({ version: v.version, subject: v.subject, format: v.format, html: v.html, text: v.text, blocks: v.blocks, variables: v.variables, created_at: v.created_at })) }];
  }],
  ["POST", /^\/v1\/templates\/([\w-]+)\/preview$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    const vars = variablesMap(isObj(body) ? field(body, "variables") : undefined);
    const r = renderForSend(s, id, versionNumber(body), vars);
    return [200, { subject: r.subject, html: r.html, text: r.text, variables: r.variables }];
  }],
  ["POST", /^\/v1\/templates\/([\w-]+)\/test-send$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    if (!isObj(body)) throw new HttpError(400, "invalid_json", "The request body is not valid test-send JSON.");
    const candidate = {
      template_id: id,
      template_version: versionNumber(body),
      from: field(body, "from"),
      to: field(body, "to"),
      cc: field(body, "cc"),
      bcc: field(body, "bcc"),
      reply_to: field(body, "reply_to"),
      headers: field(body, "headers"),
      tags: field(body, "tags"),
      variables: field(body, "variables"),
    };
    const parsed = parseSend(candidate);
    applyTemplate(s, parsed);
    const auth = req.headers["authorization"];
    const mode: S["Mode"] = typeof auth === "string" && auth.startsWith("Bearer hk_test_") ? "test" : "live";
    const e = addEmail(s, parsed, mode);
    return [202, { id: e.id, status: e.status, mode: e.mode } satisfies S["SendEmailResponse"]];
  }],
  ["POST", /^\/v1\/api-keys$/, async (_m, req) => {
    const s = storeFor(req);
    const body = apiKeyFields(await readJson(req));
    const secret = apiKeySecret(body.mode);
    const key: S["ApiKey"] = {
      id: newId("key_"),
      name: body.name,
      prefix: secret.slice(0, 12),
      mode: body.mode,
      scopes: body.scopes,
      created_at: iso(Date.now()),
      last_used_at: null,
      revoked_at: null,
      expires_at: body.expires_at ?? null,
      allowed_cidrs: body.allowed_cidrs ?? [],
    };
    s.apiKeys.unshift(key);
    s.auditLog.push({
      id: newId("ev_"), type: "apikey.created", subject_type: "api_key", subject_id: key.id,
      created_at: key.created_at, detail: null,
      actor_api_key_id: null, actor_api_key_name: null, actor_user_id: me.user.id, actor_user_name: me.user.name,
      actor_ip: "198.51.100.23", data: { name: key.name, mode: key.mode, scopes: key.scopes },
    });
    return [201, { ...key, key: secret }];
  }],
  ["DELETE", /^\/v1\/api-keys\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const key = s.apiKeys.find((k) => k.id === id && k.revoked_at == null);
    if (!key) throw new HttpError(404, "not_found", `No active API key with id ${id}.`);
    key.revoked_at = iso(Date.now());
    s.auditLog.push({
      id: newId("ev_"), type: "apikey.revoked", subject_type: "api_key", subject_id: key.id,
      created_at: key.revoked_at, detail: null,
      actor_api_key_id: null, actor_api_key_name: null, actor_user_id: me.user.id, actor_user_name: me.user.name,
      actor_ip: "198.51.100.23", data: { name: key.name },
    });
    return [204, "", "text/plain"];
  }],
  ["DELETE", /^\/v1\/domains\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const d = find(s.domains, id, "domain");
    const inFlight = s.emails.some(
      (e) => (e.status === "scheduled" || e.status === "queued" || e.status === "sending") && senderDomain(e.from) === d.name,
    );
    if (inFlight) {
      throw new HttpError(409, "domain_in_use", `Mail from ${d.name} is still scheduled, queued or sending. Wait for it to finish or cancel it, then delete the domain.`);
    }
    s.domains = s.domains.filter((x) => x.id !== id);
    s.records.delete(id);
    s.dnsClock.delete(id);
    return [204, "", "text/plain"];
  }],
  ["GET", /^\/v1\/suppressions$/, (_m, req, url) => {
    const type = url.searchParams.get("type");
    if (type !== null && type !== "bounce" && type !== "complaint" && type !== "manual") {
      throw new HttpError(400, "invalid_request", "type must be bounce, complaint or manual.");
    }
    const format = url.searchParams.get("format");
    if (format !== null && format !== "csv") {
      throw new HttpError(400, "invalid_request", "format must be csv when given.");
    }
    const q = (url.searchParams.get("q") ?? "").trim().toLowerCase();
    if ([...q].length > 200) throw new HttpError(400, "invalid_filter", "q must be at most 200 characters.");
    const scoped = storeFor(req).suppressions.filter(
      (s) => q === "" || [s.address ?? "", s.domain ?? "", s.reason].some((v) => v.toLowerCase().includes(q)),
    );
    const type_counts: Record<typeof scoped[number]["type"], number> = { bounce: 0, complaint: 0, manual: 0, sms: 0, voice: 0 };
    for (const s of scoped) type_counts[s.type] += 1;
    const list = scoped.filter((s) => type === null || s.type === type);
    if (format === "csv") {
      // Full filtered list: cursor/limit do not apply to the export.
      const lines = ["address,domain,type,reason,notes,created_at"];
      for (const s of list) {
        lines.push([s.address ?? "", s.domain ?? "", s.type, s.reason, s.notes ?? "", s.created_at].map(suppressionCsvCell).join(","));
      }
      return [200, `${lines.join("\n")}\n`, "text/csv; charset=utf-8"];
    }
    return [200, { ...page(list, url), type_counts }];
  }],
  ["POST", /^\/v1\/suppressions$/, async (_m, req) => {
    const s = storeFor(req);
    const body = suppressionFields(await readJson(req));
    if (s.suppressions.some((x) => suppressionTarget(x) === suppressionTarget(body))) {
      throw new HttpError(409, "suppression_exists", "That address or domain is already suppressed.");
    }
    return [201, addSuppression(s, body)];
  }],
  ["POST", /^\/v1\/suppressions\/import$/, async (_m, req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    const entries = isObj(body) ? field(body, "entries") : undefined;
    if (!Array.isArray(entries) || entries.length === 0 || entries.length > 1000) {
      throw new HttpError(400, "invalid_request", "entries must contain between 1 and 1000 suppressions.");
    }
    let created = 0;
    let existing = 0;
    const seen = new Set<string>();
    const invalid: S["SuppressionImportError"][] = [];
    entries.forEach((raw, index) => {
      let parsed: S["CreateSuppressionRequest"];
      try {
        parsed = suppressionFields(raw);
      } catch (e) {
        if (e instanceof HttpError) invalid.push({ index, code: e.code, message: e.message });
        else throw e;
        return;
      }
      const target = suppressionTarget(parsed);
      if (seen.has(target) || s.suppressions.some((x) => suppressionTarget(x) === target)) {
        existing++;
        return;
      }
      seen.add(target);
      addSuppression(s, parsed);
      created++;
    });
    return [200, { created, existing, invalid } satisfies S["SuppressionImportResult"]];
  }],
  ["GET", /^\/v1\/suppressions\/([\w-]+)$/, ([, id = ""], req) => {
    const sup = storeFor(req).suppressions.find((x) => x.id === id);
    if (!sup) throw new HttpError(404, "not_found", "There is no suppression with that id in this project.");
    return [200, sup];
  }],
  ["DELETE", /^\/v1\/suppressions\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.suppressions, id, "suppression");
    s.suppressions = s.suppressions.filter((x) => x.id !== id);
    return [204, "", "text/plain"];
  }],
  ["GET", /^\/v1\/contacts$/, (_m, req, url) => {
    const s = storeFor(req);
    const format = url.searchParams.get("format") ?? "json";
    if (format !== "json" && format !== "csv") throw new HttpError(400, "invalid_request", "format must be json or csv.");
    const q = (url.searchParams.get("q") ?? "").toLowerCase();
    if ([...q].length > 200) throw new HttpError(400, "invalid_filter", "q must be at most 200 characters.");
    const matching = s.contacts.filter((c) => q === "" || c.email_address.toLowerCase().includes(q));
    if (format === "csv") {
      const lines = ["id,email_address,properties,created_at,updated_at"];
      for (const c of matching.toReversed()) {
        lines.push([c.id, c.email_address, JSON.stringify(c.properties), c.created_at, c.updated_at].map(csvCell).join(","));
      }
      return [200, `${lines.join("\n")}\n`, "text/csv"];
    }
    return [200, page(matching, url)];
  }],
  ["POST", /^\/v1\/contacts$/, async (_m, req) => {
    const s = storeFor(req);
    const body = contactFields(await readJson(req));
    if (s.contacts.some((c) => c.email_address === body.email_address)) {
      throw new HttpError(409, "contact_exists", "That email address is already a contact in this project.");
    }
    return [201, addContact(s, body.email_address, body.properties)];
  }],
  ["POST", /^\/v1\/contacts\/import$/, async (_m, req) => {
    const s = storeFor(req);
    let raws: unknown[];
    if ((req.headers["content-type"] ?? "").includes("text/csv")) {
      const records = csvRecords(await readText(req)).filter((r) => r.some((c) => c.trim() !== ""));
      if (records.length < 2) throw new HttpError(400, "invalid_request", "The CSV must have a header row and at least one data row.");
      const header = records[0] ?? [];
      const emailCol = header.findIndex((h) => h.trim().toLowerCase() === "email_address");
      if (emailCol < 0) throw new HttpError(400, "invalid_request", "The CSV header must contain an email_address column.");
      raws = (records.slice(1) ?? []).map((rec) => {
        const properties: ContactProperties = {};
        header.forEach((name, i) => {
          const key = name.trim();
          if (i === emailCol || key === "" || rec[i] === "" || rec[i] === undefined) return;
          properties[key] = rec[i];
        });
        return { email_address: rec[emailCol] ?? "", properties };
      });
    } else {
      const body = await readJson(req);
      const entries = isObj(body) ? field(body, "entries") : undefined;
      if (!Array.isArray(entries)) throw new HttpError(400, "invalid_request", "entries must contain between 1 and 1000 contacts.");
      raws = entries;
    }
    if (raws.length === 0 || raws.length > 1000) {
      throw new HttpError(400, "invalid_request", "entries must contain between 1 and 1000 contacts.");
    }
    let created = 0;
    let existing = 0;
    const seen = new Set<string>();
    const invalid: S["ContactImportError"][] = [];
    raws.forEach((raw, index) => {
      try {
        const parsed = contactFields(raw);
        if (seen.has(parsed.email_address) || s.contacts.some((c) => c.email_address === parsed.email_address)) {
          existing++;
          return;
        }
        seen.add(parsed.email_address);
        addContact(s, parsed.email_address, parsed.properties);
        created++;
      } catch (e) {
        if (e instanceof HttpError) invalid.push({ index, code: e.code, message: e.message });
        else throw e;
      }
    });
    return [200, { created, existing, invalid } satisfies S["ContactImportResult"]];
  }],
  ["GET", /^\/v1\/contacts\/([\w-]+)$/, ([, id = ""], req) => [200, find(storeFor(req).contacts, id, "contact")]],
  // Mirrors the Go merge in internal/store/timeline.go: the contact's own
  // events plus every email sent to its address (any recipient kind),
  // newest first by (occurred_at, id); the cursor is the previous page's
  // last "<unixnano>|<id>" pair.
  ["GET", /^\/v1\/contacts\/([\w-]+)\/timeline$/, ([, id = ""], req, url) => {
    const s = storeFor(req);
    const contact = find(s.contacts, id, "contact");
    const items: S["TimelineItem"][] = [
      ...(s.events.get(contact.id) ?? []).map((ev): S["TimelineItem"] => ({ kind: "event", id: ev.id, occurred_at: ev.created_at, type: ev.type, data: {} })),
      ...s.emails
        .map((e) => settle(s, e))
        .filter((e) => {
          const extra = s.extraRecipients.get(e.id);
          const addresses = [...e.to, ...(extra?.cc ?? []), ...(extra?.bcc ?? []), ...(e.recipients ?? []).map((r) => r.address)];
          return addresses.some((a) => a.toLowerCase() === contact.email_address.toLowerCase());
        })
        .map((e): S["TimelineItem"] => ({ kind: "email", id: e.id, occurred_at: e.created_at, sender: e.from, subject: e.subject, status: e.status })),
    ];
    items.sort((a, b) => b.occurred_at.localeCompare(a.occurred_at) || b.id.localeCompare(a.id));
    const rawLimit = Number(url.searchParams.get("limit") ?? 50);
    const limit = Math.min(200, Math.max(1, Number.isFinite(rawLimit) && rawLimit > 0 ? Math.floor(rawLimit) : 50));
    let rest = items;
    const cursor = url.searchParams.get("cursor");
    if (cursor) {
      const sep = cursor.indexOf("|");
      const tsText = sep >= 0 ? cursor.slice(0, sep) : "";
      const cursorId = sep >= 0 ? cursor.slice(sep + 1) : "";
      if (!/^-?\d+$/.test(tsText) || cursorId === "") throw new HttpError(400, "invalid_cursor", "That cursor is not a timeline cursor for this list.");
      const at = Math.round(Number(tsText) / 1e6);
      rest = items.filter((i) => {
        const t = Date.parse(i.occurred_at);
        return t < at || (t === at && i.id < cursorId);
      });
    }
    const data = rest.slice(0, limit);
    const last = data.at(-1);
    return [200, { data, next_cursor: rest.length > limit && last ? `${BigInt(Date.parse(last.occurred_at)) * 1_000_000n}|${last.id}` : null } satisfies S["TimelinePage"]];
  }],
  ["PATCH", /^\/v1\/contacts\/([\w-]+)$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const c = find(s.contacts, id, "contact");
    const body = await readJson(req);
    if (!isObj(body)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    const rawEmail = field(body, "email_address");
    const rawProps = field(body, "properties");
    if (rawEmail === undefined && rawProps === undefined) {
      throw new HttpError(400, "invalid_request", "Give email_address and/or properties to update.");
    }
    if (rawEmail !== undefined) {
      const email = contactMailbox(rawEmail);
      if (!email) throw new HttpError(400, "invalid_request", "email_address must be a valid email address.");
      if (email !== c.email_address && s.contacts.some((x) => x.id !== c.id && x.email_address === email)) {
        throw new HttpError(409, "contact_exists", "That email address is already a contact in this project.");
      }
      c.email_address = email;
    }
    if (rawProps !== undefined) {
      if (!isObj(rawProps) || Array.isArray(rawProps)) throw new HttpError(400, "invalid_request", "properties must be a JSON object.");
      const merged = asJsonObject(c.properties);
      for (const [k, v] of Object.entries(rawProps)) {
        if (v === null) delete merged[k];
        else merged[k] = asJsonValue(v);
      }
      c.properties = asProps(merged);
    }
    c.updated_at = iso(Date.now());
    contactEvent(s, c, "contact.updated", "Contact updated");
    return [200, c];
  }],
  ["DELETE", /^\/v1\/contacts\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const c = find(s.contacts, id, "contact");
    contactEvent(s, c, "contact.deleted", "Contact deleted");
    s.contacts = s.contacts.filter((x) => x.id !== id);
    return [204, "", "text/plain"];
  }],
  ["GET", /^\/v1\/webhook-endpoints$/, (_m, req) => [200, { data: storeFor(req).endpoints.map(endpointOut) }]],
  ["POST", /^\/v1\/webhook-endpoints$/, async (_m, req) => {
    const s = storeFor(req);
    const body = endpointFields(await readJson(req), false);
    const ep: S["WebhookEndpoint"] = {
      id: newId("we_"),
      url: body.url ?? "",
      description: body.description ?? "",
      events: body.events ?? [],
      inbound_include: body.inbound_include ?? [],
      status: "enabled",
      failing_since: null,
      old_secret_expires_at: null,
      disable_at: null,
      waiting: 0,
      created_at: iso(Date.now()),
    };
    s.endpoints.unshift(ep);
    return [201, { ...ep, secret: webhookSecret() }];
  }],
  ["GET", /^\/v1\/webhook-endpoints\/([\w-]+)$/, ([, id = ""], req) => [200, endpointOut(find(storeFor(req).endpoints, id, "webhook endpoint"))]],
  ["PATCH", /^\/v1\/webhook-endpoints\/([\w-]+)$/, async ([, id = ""], req) => {
    const ep = find(storeFor(req).endpoints, id, "webhook endpoint");
    Object.assign(ep, endpointFields(await readJson(req), true));
    return [200, endpointOut(ep)];
  }],
  ["DELETE", /^\/v1\/webhook-endpoints\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.endpoints, id, "webhook endpoint");
    s.endpoints = s.endpoints.filter((e) => e.id !== id);
    return [204, "", "text/plain"];
  }],
  ["POST", /^\/v1\/webhook-endpoints\/([\w-]+)\/rotate-secret$/, ([, id = ""], req) => {
    const ep = find(storeFor(req).endpoints, id, "webhook endpoint");
    ep.old_secret_expires_at = iso(Date.now() + 24 * 60 * 60_000);
    return [200, { ...endpointOut(ep), secret: webhookSecret() }];
  }],
  ["POST", /^\/v1\/webhook-endpoints\/([\w-]+)\/test$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [202, testDelivery(s, find(s.endpoints, id, "webhook endpoint"))];
  }],
  ["GET", /^\/v1\/webhook-endpoints\/([\w-]+)\/deliveries$/, ([, id = ""], req, url) => {
    const s = storeFor(req);
    find(s.endpoints, id, "webhook endpoint");
    return [200, page(s.deliveries.filter((d) => d.endpoint_id === id), url)];
  }],
  ["POST", /^\/v1\/webhook-endpoints\/([\w-]+)\/replay$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.endpoints, id, "webhook endpoint");
    // SAFETY: readJson returns parsed JSON or {}; every field is validated below before use (status enum, date parse), mirroring the Go handler.
    const body = (await readJson(req).catch(() => ({}))) as S["BulkWebhookReplayRequest"];
    const statuses = ["delivered", "retrying", "failed", "pending"];
    if (body.status !== undefined && !statuses.includes(body.status)) throw new HttpError(400, "invalid_filter", "status must be one of delivered, retrying, failed, pending.");
    const after = body.after ? new Date(body.after).getTime() : null;
    const before = body.before ? new Date(body.before).getTime() : null;
    if ((body.after && Number.isNaN(after)) || (body.before && Number.isNaN(before))) throw new HttpError(400, "invalid_filter", "after and before must be RFC 3339 timestamps.");
    if (after !== null && before !== null && after >= before) throw new HttpError(400, "invalid_filter", "after must be before before.");
    const matched = s.deliveries
      .filter((d) => d.endpoint_id === id)
      .filter((d) => !body.status || d.status === body.status)
      .filter((d) => after === null || new Date(d.created_at).getTime() >= after)
      .filter((d) => before === null || new Date(d.created_at).getTime() < before)
      .toSorted((a, b) => a.created_at.localeCompare(b.created_at) || a.id.localeCompare(b.id));
    const replayed = body.dry_run ? 0 : Math.min(matched.length, 100);
    for (const d of matched.slice(0, replayed)) {
      d.status = "pending";
      d.next_attempt_at = iso(Date.now());
    }
    return [body.dry_run ? 200 : 202, { matched: matched.length, replayed, truncated: matched.length > 100 }];
  }],
  ["GET", /^\/v1\/webhook-deliveries\/([\w-]+)$/, ([, id = ""], req) => [200, find(storeFor(req).deliveries, id, "delivery")]],
  ["POST", /^\/v1\/webhook-deliveries\/([\w-]+)\/replay$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [202, attempt(s, find(s.deliveries, id, "delivery"))];
  }],
  ["GET", /^\/v1\/topics$/, (_m, req) => {
    const list = storeFor(req).topics.toSorted((a, b) => a.name.localeCompare(b.name) || a.id.localeCompare(b.id));
    return [200, { data: list }];
  }],
  ["POST", /^\/v1\/topics$/, async (_m, req) => {
    const s = storeFor(req);
    const name = namedField(await readJson(req), "name");
    if (s.topics.some((t) => t.name === name)) throw new HttpError(409, "topic_exists", "A topic with that name already exists in this project.");
    const t: S["Topic"] = { id: newId("top_"), name, created_at: iso(Date.now()) };
    s.topics.push(t);
    return [201, t];
  }],
  ["GET", /^\/v1\/topics\/([\w-]+)$/, ([, id = ""], req) => [200, find(storeFor(req).topics, id, "topic")]],
  ["PATCH", /^\/v1\/topics\/([\w-]+)$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const t = find(s.topics, id, "topic");
    const name = namedField(await readJson(req), "name");
    if (s.topics.some((x) => x.id !== id && x.name === name)) throw new HttpError(409, "topic_exists", "A topic with that name already exists in this project.");
    t.name = name;
    return [200, t];
  }],
  ["DELETE", /^\/v1\/topics\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.topics, id, "topic");
    s.topics = s.topics.filter((t) => t.id !== id);
    s.subscriptions = s.subscriptions.filter((x) => x.topic_id !== id);
    return [204, "", "text/plain"];
  }],
  ["GET", /^\/v1\/segments$/, (_m, req) => {
    const s = storeFor(req);
    return [200, { data: s.segments.map((seg) => segmentOut(s, seg)) }];
  }],
  ["POST", /^\/v1\/segments\/preview$/, async (_m, req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    const def = segmentDefinition(isObj(body) ? field(body, "definition") : undefined);
    const rawLimit = isObj(body) ? field(body, "limit") : undefined;
    const limit = typeof rawLimit === "number" && rawLimit > 0 ? Math.min(200, rawLimit) : 50;
    const matched = segmentMatches(s, def);
    return [200, { count: matched.length, contacts: matched.slice(0, limit) } satisfies S["SegmentPreview"]];
  }],
  ["POST", /^\/v1\/segments$/, async (_m, req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    const name = namedField(body, "name");
    const definition = segmentDefinition(isObj(body) ? field(body, "definition") : undefined);
    if (s.segments.some((x) => x.name === name)) throw new HttpError(409, "segment_exists", "A segment with that name already exists in this project.");
    const seg: S["Segment"] = { id: newId("sg_"), name, definition, contact_count: 0, created_at: iso(Date.now()), updated_at: iso(Date.now()) };
    s.segments.unshift(seg);
    return [201, segmentOut(s, seg)];
  }],
  ["GET", /^\/v1\/segments\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, segmentOut(s, find(s.segments, id, "segment"))];
  }],
  ["PATCH", /^\/v1\/segments\/([\w-]+)$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const seg = find(s.segments, id, "segment");
    const body = await readJson(req);
    const bodyObj = isObj(body) ? body : null;
    const hasName = bodyObj !== null && field(bodyObj, "name") !== undefined;
    const hasDef = bodyObj !== null && field(bodyObj, "definition") !== undefined;
    if (!hasName && !hasDef) throw new HttpError(400, "invalid_request", "Give name and/or definition to update.");
    const name = hasName ? namedField(body, "name") : undefined;
    const definition = hasDef && bodyObj ? segmentDefinition(field(bodyObj, "definition")) : undefined;
    if (name !== undefined && s.segments.some((x) => x.id !== id && x.name === name)) {
      throw new HttpError(409, "segment_exists", "A segment with that name already exists in this project.");
    }
    if (name !== undefined) seg.name = name;
    if (definition !== undefined) seg.definition = definition;
    seg.updated_at = iso(Date.now());
    return [200, segmentOut(s, seg)];
  }],
  ["DELETE", /^\/v1\/segments\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.segments, id, "segment");
    s.segments = s.segments.filter((x) => x.id !== id);
    return [204, "", "text/plain"];
  }],
  ["GET", /^\/v1\/segments\/([\w-]+)\/contacts$/, ([, id = ""], req, url) => {
    const s = storeFor(req);
    const seg = find(s.segments, id, "segment");
    return [200, page(segmentMatches(s, seg.definition), url)];
  }],
  ["GET", /^\/v1\/broadcasts$/, (_m, req) => {
    const s = storeFor(req);
    return [200, { data: s.broadcasts.map((b) => broadcastOut(s, b)) }];
  }],
  ["POST", /^\/v1\/broadcasts$/, async (_m, req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    const name = namedField(body, "name");
    const segmentId = isObj(body) ? field(body, "segment_id") : undefined;
    const topicId = isObj(body) ? field(body, "topic_id") : undefined;
    if ((segmentId === undefined || segmentId === null) && (topicId === undefined || topicId === null)) {
      throw new HttpError(400, "invalid_request", "Give a segment_id and/or topic_id audience.");
    }
    const templateId = isObj(body) ? field(body, "template_id") : undefined;
    if (typeof templateId !== "string" || !s.templates.some((t) => t.id === templateId)) {
      throw new HttpError(400, "invalid_request", "template_id does not exist in this project.");
    }
    if (segmentId != null && (typeof segmentId !== "string" || !s.segments.some((x) => x.id === segmentId))) {
      throw new HttpError(400, "invalid_request", "segment_id does not exist in this project.");
    }
    if (topicId != null && (typeof topicId !== "string" || !s.topics.some((x) => x.id === topicId))) {
      throw new HttpError(400, "invalid_request", "topic_id does not exist in this project.");
    }
    const from = mailbox(isObj(body) ? field(body, "from") : undefined);
    if (!from) throw new HttpError(400, "invalid_request", "from must be a valid email address.");
    const dom = s.domains.find((d) => d.name === (from.split("@")[1] ?? ""));
    if (!dom || dom.status !== "verified" || !dom.sending) {
      throw new HttpError(422, "domain_not_verified", "The from domain must be a verified, sending-enabled domain in this project.");
    }
    const rawScheduled = isObj(body) ? field(body, "scheduled_at") : undefined;
    let scheduledAt: string | null = null;
    if (rawScheduled !== undefined && rawScheduled !== null) {
      if (typeof rawScheduled !== "string" || !Number.isFinite(Date.parse(rawScheduled))) {
        throw new HttpError(400, "invalid_request", "scheduled_at must be a valid date-time.");
      }
      scheduledAt = new Date(rawScheduled).toISOString();
    }
    // Spike guardrail, mirroring internal/api/broadcasts.go: warn when the
    // segment now matches more than twice the largest previous audience.
    let warning: string | null = null;
    if (typeof segmentId === "string") {
      const seg = s.segments.find((x) => x.id === segmentId);
      if (seg) {
        const prev = Math.max(0, ...s.broadcasts.filter((x) => x.segment_id === segmentId).map((x) => broadcastOut(s, x).recipient_count));
        const count = segmentMatches(s, seg.definition).length;
        if (prev > 0 && count > 2 * prev) {
          warning = `Segment audience grew sharply: ${prev} recipients on the largest previous broadcast, ${count} contacts match now.`;
        }
      }
    }
    const b: S["Broadcast"] = {
      id: newId("bc_"),
      name,
      template_id: templateId,
      from,
      segment_id: typeof segmentId === "string" ? segmentId : null,
      topic_id: typeof topicId === "string" ? topicId : null,
      status: scheduledAt !== null && Date.parse(scheduledAt) > Date.now() ? "scheduled" : "draft",
      warning,
      scheduled_at: scheduledAt,
      recipient_count: 0,
      suppressed_count: 0,
      failed_count: 0,
      pending_count: 0,
      sent_count: 0,
      delivered_count: 0,
      bounced_count: 0,
      complained_count: 0,
      unsubscribed_count: 0,
      opened_count: 0,
      clicked_count: 0,
      created_at: iso(Date.now()),
      updated_at: iso(Date.now()),
    };
    s.broadcasts.unshift(b);
    return [201, broadcastOut(s, b)];
  }],
  ["GET", /^\/v1\/broadcasts\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, broadcastOut(s, find(s.broadcasts, id, "broadcast"))];
  }],
  ...(["start", "pause", "resume", "cancel"] as const).map(
    (action): Route => [
      "POST",
      new RegExp(`^\\/v1\\/broadcasts\\/([\\w-]+)\\/${action}$`),
      ([, id = ""], req) => {
        const s = storeFor(req);
        const b = find(s.broadcasts, id, "broadcast");
        const to: S["BroadcastStatus"] | undefined =
          action === "start"
            ? b.status === "draft" || b.status === "scheduled"
              ? "sending"
              : undefined
            : action === "pause"
              ? b.status === "sending"
                ? "paused"
                : undefined
              : action === "resume"
                ? b.status === "paused"
                  ? "sending"
                  : undefined
                : ["draft", "scheduled", "sending", "paused"].includes(b.status)
                  ? "canceled"
                  : undefined;
        if (!to) throw new HttpError(409, "broadcast_state_conflict", "That action does not fit the broadcast's current status.");
        b.status = to;
        b.updated_at = iso(Date.now());
        if (action === "start") fanOut(s, b);
        return [200, broadcastOut(s, b)];
      },
    ],
  ),
  ["GET", /^\/v1\/triggers$/, (_m, req) => [200, { data: storeFor(req).triggers }]],
  ["POST", /^\/v1\/triggers$/, async (_m, req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    const filter = triggerFilter(isObj(body) ? field(body, "filter") : undefined);
    const name = namedField(body, "name");
    const eventName = isObj(body) ? field(body, "event_name") : undefined;
    if (typeof eventName !== "string" || !validAppEventName(eventName)) {
      throw new HttpError(400, "invalid_request", "event_name must be a dotted lowercase event name like user.signed_up without a reserved system prefix.");
    }
    const templateId = isObj(body) ? field(body, "template_id") : undefined;
    if (typeof templateId !== "string" || !s.templates.some((t) => t.id === templateId)) {
      throw new HttpError(400, "invalid_request", "template_id does not exist in this project.");
    }
    const from = mailbox(isObj(body) ? field(body, "from") : undefined);
    if (!from) throw new HttpError(400, "invalid_request", "from must be a valid email address.");
    const topicId = isObj(body) ? field(body, "topic_id") : undefined;
    if (topicId !== undefined && topicId !== null && (typeof topicId !== "string" || !s.topics.some((t) => t.id === topicId))) {
      throw new HttpError(400, "invalid_request", "topic_id does not exist in this project.");
    }
    const delay = isObj(body) ? field(body, "delay_seconds") : undefined;
    if (delay !== undefined && (typeof delay !== "number" || !Number.isInteger(delay) || delay < 0 || delay > 2_592_000)) {
      throw new HttpError(400, "invalid_request", "delay_seconds must be between 0 and 2592000.");
    }
    if (s.triggers.some((t) => t.name === name)) throw new HttpError(409, "trigger_exists", "A trigger with that name already exists in this project.");
    const enabledRaw = isObj(body) ? field(body, "enabled") : undefined;
    // SAFETY: the generated filter type is Record<string, never> for a free-form object; triggerFilter just validated a plain object.
    const trg: S["Trigger"] = {
      id: newId("trg_"),
      name,
      event_name: eventName,
      filter: filter as S["Trigger"]["filter"],
      template_id: templateId,
      from,
      topic_id: typeof topicId === "string" ? topicId : null,
      delay_seconds: typeof delay === "number" ? delay : 0,
      enabled: typeof enabledRaw === "boolean" ? enabledRaw : true,
      created_at: iso(Date.now()),
      updated_at: iso(Date.now()),
    };
    s.triggers.unshift(trg);
    return [201, trg];
  }],
  ["GET", /^\/v1\/triggers\/([\w-]+)$/, ([, id = ""], req) => [200, find(storeFor(req).triggers, id, "trigger")]],
  ["PATCH", /^\/v1\/triggers\/([\w-]+)$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const trg = find(s.triggers, id, "trigger");
    const body = await readJson(req);
    const templateId = isObj(body) ? field(body, "template_id") : undefined;
    if (templateId !== undefined && (typeof templateId !== "string" || !s.templates.some((t) => t.id === templateId))) {
      throw new HttpError(400, "invalid_request", "template_id does not exist in this project.");
    }
    const topicId = isObj(body) ? field(body, "topic_id") : undefined;
    if (topicId !== undefined && topicId !== null && (typeof topicId !== "string" || !s.topics.some((t) => t.id === topicId))) {
      throw new HttpError(400, "invalid_request", "topic_id does not exist in this project.");
    }
    const nameRaw = isObj(body) ? field(body, "name") : undefined;
    const name = nameRaw !== undefined ? namedField(body, "name") : undefined;
    const eventName = isObj(body) ? field(body, "event_name") : undefined;
    if (eventName !== undefined && (typeof eventName !== "string" || !validAppEventName(eventName))) {
      throw new HttpError(400, "invalid_request", "event_name must be a dotted lowercase event name like user.signed_up without a reserved system prefix.");
    }
    const filterRaw = isObj(body) ? field(body, "filter") : undefined;
    const filter = filterRaw !== undefined ? triggerFilter(filterRaw) : undefined;
    const fromRaw = isObj(body) ? field(body, "from") : undefined;
    const from = fromRaw !== undefined ? mailbox(fromRaw) : undefined;
    if (fromRaw !== undefined && !from) throw new HttpError(400, "invalid_request", "from must be a valid email address.");
    const delay = isObj(body) ? field(body, "delay_seconds") : undefined;
    if (delay !== undefined && (typeof delay !== "number" || !Number.isInteger(delay) || delay < 0 || delay > 2_592_000)) {
      throw new HttpError(400, "invalid_request", "delay_seconds must be between 0 and 2592000.");
    }
    if (name !== undefined && s.triggers.some((x) => x.id !== id && x.name === name)) {
      throw new HttpError(409, "trigger_exists", "A trigger with that name already exists in this project.");
    }
    if (name !== undefined) trg.name = name;
    if (typeof eventName === "string") trg.event_name = eventName;
    if (filter !== undefined) {
      // SAFETY: same generated free-form filter type; triggerFilter just validated a plain object.
      trg.filter = filter as S["Trigger"]["filter"];
    }
    if (typeof templateId === "string") trg.template_id = templateId;
    if (from) trg.from = from;
    if (topicId !== undefined) trg.topic_id = typeof topicId === "string" ? topicId : null;
    if (typeof delay === "number") trg.delay_seconds = delay;
    const enabledRaw = isObj(body) ? field(body, "enabled") : undefined;
    if (typeof enabledRaw === "boolean") trg.enabled = enabledRaw;
    trg.updated_at = iso(Date.now());
    return [200, trg];
  }],
  ["DELETE", /^\/v1\/triggers\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.triggers, id, "trigger");
    s.triggers = s.triggers.filter((t) => t.id !== id);
    return [204, "", "text/plain"];
  }],
  ["GET", /^\/v1\/triggers\/([\w-]+)\/firings$/, ([, id = ""], req, url) => {
    const s = storeFor(req);
    find(s.triggers, id, "trigger");
    const list = s.emails
      .filter((e) => e.tags["trigger"] === id)
      .map((e) => settle(s, e))
      .map(({ id: eid, status: st, mode, from, to, subject, tags, created_at, last_event_at }): S["EmailSummary"] => ({ id: eid, status: st, mode, from, to, subject, tags, created_at, last_event_at }));
    return [200, page(list, url)];
  }],
  ["GET", /^\/v1\/projects$/, (_m, req) => {
    requireCurrentProjectAdmin(req);
    return [200, { data: [...stores.values()].filter((s) => canAdminProject(req, s.project.slug)).map(projectRecord) }];
  }],
  ["POST", /^\/v1\/projects$/, async (_m, req) => {
    requireCurrentProjectAdmin(req);
    const body = await readJson(req);
    if (!isObj(body)) throw new HttpError(400, "invalid_json", "The request body is not valid project JSON.");
    const slug = field(body, "slug");
    const name = field(body, "name");
    const scopes = field(body, "scopes");
    const validScopes = Array.isArray(scopes) && scopes.length > 0 && scopes.every((x) => ["send", "read", "inbound", "admin", "emails:read", "emails:send", "emails:admin", "domains:read", "domains:write", "providers:read", "providers:admin", "webhooks:read", "webhooks:write", "inbound:read", "inbound:write", "inbound:admin", "contacts:read", "contacts:write", "suppressions:read", "suppressions:write", "templates:read", "templates:write", "templates:send", "events:read", "events:send", "triggers:read", "triggers:write", "broadcasts:read", "broadcasts:write", "stats:read", "search:read", "dmarc:read", "tlsrpt:read", "instance:read", "audit:admin", "settings:admin", "projects:admin", "members:admin", "apikeys:admin", "sms:read", "sms:send", "sms:admin", "push:read", "push:send", "push:write", "verifications:read", "verifications:write", "voice:read", "voice:send", "voice:admin"].includes(String(x)));
    if (scopes !== undefined && !validScopes) throw new HttpError(400, "invalid_request", "scopes must contain at least one valid scope.");
    if (typeof slug !== "string" || !/^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/.test(slug) || typeof name !== "string" || name.trim() === "" || [...name].length > 120) {
      throw new HttpError(400, "invalid_request", "slug must be lowercase letters, digits and hyphens, and name is required.");
    }
    if (stores.has(slug)) throw new HttpError(409, "already_exists", "A project with that slug already exists.");
    const personal = personalProjectFor(req);
    const s = addProject(slug, name.trim(), { member: personal === undefined });
    if (personal) {
      const extra = personalExtraProjects.get(personal.project.slug) ?? new Set<string>();
      extra.add(slug);
      personalExtraProjects.set(personal.project.slug, extra);
    }
    const plain = `hk_live_${newId("")}`;
    const apiKey: S["CreateApiKeyResponse"] = {
      id: newId("key_"),
      name: "First key",
      prefix: plain.slice(0, 12),
      mode: "live",
      // SAFETY: validScopes checked every entry is a scope enum string.
      scopes: validScopes ? (scopes as S["CreateApiKeyResponse"]["scopes"]) : ["admin"],
      created_at: s.created_at,
      last_used_at: null,
      revoked_at: null,
      key: plain,
    };
    return [201, { project: projectRecord(s), api_key: apiKey }];
  }],
  ["DELETE", /^\/v1\/projects\/([\w-]+)$/, ([, slug = ""], req) => {
    const current = requireCurrentProjectAdmin(req).project.slug;
    if (!stores.has(slug)) throw new HttpError(404, "not_found", "There is no project with that slug.");
    assertProjectAdmin(req, slug);
    if (slug === current) throw new HttpError(400, "cannot_delete_current_project", "Switch to another project before deleting this one.");
    if (stores.size <= 1) throw new HttpError(400, "cannot_delete_last_project", "The instance's last project cannot be deleted.");
    removeProject(slug);
    return [204, "", "text/plain"];
  }],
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
      const evs = s.events.get(call.id) ?? [];
      // SAFETY: voice.test is documented in v1.8 and joins the generated EventType enum after schema generation.
      const voiceEventType = (mode === "test" ? "voice.test" : "voice.queued") as S["Event"]["type"];
      const voiceEvent: S["Event"] = {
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
      };
      evs.push(voiceEvent);
      s.events.set(call.id, evs);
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
    // SAFETY: verification.* event names are emitted by the API; they join the generated enum with the v1.8 schema update.
    const createdType = "verification.created" as S["Event"]["type"];
    s.events.set(record.id, [{
      id: newId("ev_"),
      type: createdType,
      subject_type: "verification",
      subject_id: record.id,
      created_at: record.created_at,
      detail: `Verification code created for ${record.to} over ${record.channel}`,
      response: null,
      actor_api_key_id: null,
      actor_api_key_name: null,
      actor_user_id: null,
      actor_user_name: null,
    }]);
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
    const out: S["CheckVerificationResult"] = {
      id: found.id,
      status: found.status,
      valid,
      attempts: found.attempts,
      max_attempts: found.max_attempts,
      remaining_attempts: found.status === "pending" ? Math.max(0, found.max_attempts - found.attempts) : 0,
      verified_at: found.verified_at,
    };
    if (valid || found.status === "failed" || found.status === "expired" || found.status === "canceled") {
      // SAFETY: verification outcome event names are emitted by the API and join the generated enum with v1.8.
      const outcomeType = (valid ? "verification.verified" : found.status === "failed" ? "verification.failed" : found.status === "expired" ? "verification.expired" : "verification.canceled") as S["Event"]["type"];
      const evs = s.events.get(found.id) ?? [];
      evs.push({
        id: newId("ev_"),
        type: outcomeType,
        subject_type: "verification",
        subject_id: found.id,
        created_at: new Date().toISOString(),
        detail: valid ? "Verification code matched" : "Verification code rejected",
        response: null,
        actor_api_key_id: null,
        actor_api_key_name: null,
        actor_user_id: null,
        actor_user_name: null,
      });
      s.events.set(found.id, evs);
    }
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
    // SAFETY: verification.canceled is emitted by the API and joins the generated enum with v1.8.
    const cancelType = "verification.canceled" as S["Event"]["type"];
    const evs = s.events.get(found.id) ?? [];
    evs.push({
      id: newId("ev_"),
      type: cancelType,
      subject_type: "verification",
      subject_id: found.id,
      created_at: new Date().toISOString(),
      detail: "Verification canceled",
      response: null,
      actor_api_key_id: null,
      actor_api_key_name: null,
      actor_user_id: null,
      actor_user_name: null,
    });
    s.events.set(found.id, evs);
    const { secretCode: _sc, test_code: _tc, ...rest } = found;
    return [200, rest];
  }],
  ...createVoiceRoutes({ storeFor, readJson, HttpError, newId, iso, page }),
];

/** GET /v1/events/stream: SSE tail over the in-memory log, mirroring the
 *  Go handler — live-only without `after`, oldest first, `: heartbeat`
 *  comments, and a 400 invalid_cursor for a resume id this project lacks. */
function streamEvents(req: IncomingMessage, res: ServerResponse, url: URL) {
  let s: ProjectStore;
  try {
    s = storeFor(req);
  } catch (e) {
    if (e instanceof HttpError) send(res, e.status, { error: { code: e.code, message: e.message } });
    else send(res, 500, { error: { code: "mock_error", message: "Mock failed" } });
    return;
  }
  const collectAll = (): S["Event"][] => {
    for (const e of s.emails) settle(s, e);
    const all = [...s.events.values()].flat();
    all.sort((a, b) => a.created_at.localeCompare(b.created_at) || a.id.localeCompare(b.id));
    return all;
  };
  const subject = url.searchParams.get("subject_id") ?? "";
  const type = url.searchParams.get("type") ?? "";
  const catalog = ["email.scheduled","email.queued","email.attempted","email.suppression_checked","email.sent","email.delayed","email.delivered","email.bounced","email.complained","email.failed","email.suppressed","email.test","email.canceled","inbound.received","inbound.stored","inbound.duplicate","inbound.failed","inbound.routed","inbound.route_failed","domain.verified","domain.failed","domain.degraded","webhook.test","webhook.endpoint_disabled","contact.created","contact.updated","contact.deleted","broadcast.started","broadcast.completed","member.invited","member.invite_revoked","member.joined","member.role_changed","member.removed","voice.queued","voice.scheduled","voice.dialing","voice.ringing","voice.in_progress","voice.completed","voice.busy","voice.no_answer","voice.failed","voice.suppressed","voice.canceled","voice.inbound","voice.test","voice_sender.created","voice_sender.updated","voice_sender.deleted","verification.created","verification.verified","verification.failed","verification.expired","verification.canceled"];
  const reserved = ["email", "inbound", "domain", "webhook", "contact", "broadcast", "member"];
  const validType = type === "" || type.endsWith(".*") ? type === "" || !type.slice(0, -2).includes(".") : catalog.includes(type) || (type.includes(".") && !reserved.includes(type.split(".")[0] ?? ""));
  if (!validType) {
    send(res, 400, { error: { code: "invalid_filter", message: "That event type is not in the catalog." } });
    return;
  }
  const matches = (e: S["Event"]) =>
    (subject === "" || e.subject_id === subject) && (type === "" || (type.endsWith(".*") ? e.type.startsWith(type.slice(0, -1)) : e.type === type));
  // Mock events are regenerated (new ids) as an email settles, and parallel
  // tests send mail whose settle events carry future timestamps, so a
  // created_at cursor would skip frames. Diff stable signatures instead:
  // subject + type + created_at survives regeneration.
  const initial = collectAll();
  const seen = new Set<string>();
  const after = url.searchParams.get("after") ?? "";
  if (after) {
    const found = initial.find((e) => e.id === after);
    if (!found) {
      send(res, 400, { error: { code: "invalid_cursor", message: "That cursor is unknown or belongs to another project." } });
      return;
    }
    const upto = keyOfEvent(found);
    for (const e of initial) if (keyOfEvent(e) <= upto) seen.add(sigOfEvent(e));
  } else {
    for (const e of initial) seen.add(sigOfEvent(e));
  }
  res.statusCode = 200;
  res.setHeader("content-type", "text/event-stream");
  res.setHeader("cache-control", "no-cache");
  res.setHeader("connection", "keep-alive");
  res.setHeader("x-request-id", `req_mock_${Math.random().toString(36).slice(2, 10)}`);
  res.write(": connected\n\n");
  let lastWrite = Date.now();
  const tick = () => {
    for (const e of collectAll()) {
      if (seen.has(sigOfEvent(e))) continue;
      seen.add(sigOfEvent(e));
      if (!matches(e)) continue;
      try {
        res.write(`id: ${e.id}\nevent: ${e.type}\ndata: ${JSON.stringify(e)}\n\n`);
      } catch {
        clearInterval(timer);
        return;
      }
      lastWrite = Date.now();
    }
    if (Date.now() - lastWrite >= 15_000) {
      try {
        res.write(": heartbeat\n\n");
      } catch {
        clearInterval(timer);
        return;
      }
      lastWrite = Date.now();
    }
  };
  const timer = setInterval(tick, 250);
  // res close, not req close: the request side completes as soon as its
  // (empty) body is read, which would kill the tick under load.
  res.on("close", () => clearInterval(timer));
}

const handle: Connect.NextHandleFunction = (req, res, next) => {
  const url = new URL(req.url ?? "/", "http://mock");
  if (!url.pathname.startsWith("/v1/")) return next();
  if (req.method === "GET" && url.pathname === "/v1/events/stream") return streamEvents(req, res, url);
  const route = routes.find(([m, re]) => m === req.method && re.test(url.pathname));
  if (!route) return send(res, 404, { error: { code: "not_found", message: `${req.method} ${url.pathname} is not in api/openapi.yaml.` } });
  const [, re, fn] = route;
  const match = re.exec(url.pathname) ?? [];
  // A little latency so loading states are real.
  setTimeout(() => {
    Promise.resolve()
      .then(() => fn([...match], req, url))
      .then(([status, body, type, headers]) => send(res, status, body, type, headers))
      .catch((e: unknown) => {
        if (e instanceof HttpError) send(res, e.status, { error: { code: e.code, message: e.message } });
        else send(res, 500, { error: { code: "mock_error", message: e instanceof Error ? e.message : "Mock failed" } });
      });
  }, 60 + Math.random() * 140);
};

export function heraldMock(opts: { preview: boolean }): Plugin {
  return {
    name: "herald-mock",
    configureServer(server) {
      server.middlewares.use(handle);
    },
    configurePreviewServer(server) {
      if (opts.preview) server.middlewares.use(handle);
    },
  };
}
