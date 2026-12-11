// Dev-only mock of the herald API, served by Vite on /v1 so the dashboard runs
// without the Go server. Implements api/openapi.yaml over the fixtures in
// data.ts; mutations change the in-memory store until the dev server restarts.
// Not part of the production build (vite.config.ts only adds it to `serve`,
// and to `preview` when HERALD_MOCK=1 for the e2e smoke).
import { randomBytes } from "node:crypto";
import type { IncomingMessage, ServerResponse } from "node:http";

import type { Connect, Plugin } from "vite";

import type { components } from "../src/api/schema";

import { asJsonObject, asJsonValue, type ContactProperties } from "../src/lib/contacts.ts";

import { addDomain, addEmail, attempt, checkDns, domainInstructions, iso, me, newId, reprocess, settle, stats, stores, testDelivery, type ProjectStore } from "./data.ts";

type S = components["schemas"];

class HttpError extends Error {
  readonly status: number;
  readonly code: string;
  constructor(status: number, code: string, message: string) {
    super(message);
    this.status = status;
    this.code = code;
  }
}

function send(res: ServerResponse, status: number, body: unknown, type = "application/json") {
  res.statusCode = status;
  res.setHeader("content-type", type);
  res.setHeader("x-request-id", `req_mock_${Math.random().toString(36).slice(2, 10)}`);
  res.end(type === "application/json" ? JSON.stringify(body) : String(body));
}

async function readJson(req: IncomingMessage): Promise<unknown> {
  const chunks: Buffer[] = [];
  for await (const c of req) chunks.push(Buffer.isBuffer(c) ? c : Buffer.from(String(c)));
  if (chunks.length === 0) return {};
  try {
    return JSON.parse(Buffer.concat(chunks).toString("utf8"));
  } catch {
    throw new HttpError(400, "invalid_json", "The request body is not valid JSON.");
  }
}

function page<T extends { id: string }>(items: T[], url: URL) {
  const limit = Math.min(200, Math.max(1, Number(url.searchParams.get("limit") ?? 50)));
  const cursor = url.searchParams.get("cursor");
  const start = cursor ? items.findIndex((i) => i.id === cursor) + 1 : 0;
  if (cursor && start === 0) throw new HttpError(400, "invalid_cursor", "That cursor does not match a page. Start again without one.");
  const data = items.slice(start, start + limit);
  const last = data.at(-1);
  return { data, next_cursor: start + limit < items.length && last ? last.id : null };
}

function storeFor(req: IncomingMessage): ProjectStore {
  const slug = req.headers["herald-project"];
  const s = typeof slug === "string" ? stores.get(slug) : stores.values().next().value;
  if (!s) throw new HttpError(404, "project_not_found", `There is no project called ${String(slug)}.`);
  return s;
}

function find<T extends { id: string }>(items: T[], id: string, what: string): T {
  const x = items.find((i) => i.id === id);
  if (!x) throw new HttpError(404, "not_found", `No ${what} with id ${id}.`);
  return x;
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

const isObj = (v: unknown): v is object => typeof v === "object" && v !== null;
/** One field of a parsed JSON body, still unchecked. */
const field = (v: object, k: string): unknown => (k in v ? Reflect.get(v, k) : undefined);

const controlledHeaders = new Set(["from", "to", "cc", "bcc", "subject", "date", "message-id", "reply-to", "mime-version", "content-type", "content-transfer-encoding", "dkim-signature"]);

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

function parseSend(v: unknown): S["SendEmailRequest"] {
  if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
  const [from, to, cc, bcc, subject, html, text, replyTo, headers, tags, scheduledAt] = ["from", "to", "cc", "bcc", "subject", "html", "text", "reply_to", "headers", "tags", "scheduled_at"].map((k) => field(v, k));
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
  if (typeof subject !== "string" || subject.trim() === "" || subject.length > 998) throw new HttpError(400, "invalid_request", "`subject` is required and must be at most 998 characters.");
  if (subject.includes("\n") || subject.includes("\r")) throw new HttpError(400, "invalid_subject", "subject must not contain newlines.");
  if ((html !== undefined && html !== null && typeof html !== "string") || (text !== undefined && text !== null && typeof text !== "string")) throw new HttpError(400, "invalid_request", "`html` and `text` must be strings.");
  if ((typeof html !== "string" || html === "") && (typeof text !== "string" || text === "")) throw new HttpError(400, "invalid_request", "Send html, text, or both.");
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
    subject,
    ...(typeof html === "string" && html !== "" ? { html } : {}),
    ...(typeof text === "string" && text !== "" ? { text } : {}),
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
  });
}

const webhookSecret = () => `whsec_${randomBytes(32).toString("base64")}`;

/** Validate one suppression entry the way the Go handler does; throws HttpError. */
function suppressionFields(v: unknown): S["CreateSuppressionRequest"] {
  if (!isObj(v)) throw new HttpError(400, "invalid_json", "The request body is not valid suppression JSON.");
  const rawType = field(v, "type");
  if (rawType !== undefined && rawType !== null && typeof rawType !== "string") {
    throw new HttpError(400, "invalid_json", "The request body is not valid suppression JSON.");
  }
  const type = typeof rawType === "string" && rawType !== "" ? rawType : "manual";
  if (type !== "bounce" && type !== "complaint" && type !== "manual") {
    throw new HttpError(400, "invalid_request", "type must be bounce, complaint or manual.");
  }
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
    const input = rawAddress.trim().toLowerCase();
    if (input.length > 320) throw new HttpError(400, "invalid_request", "address must be at most 320 characters.");
    const box = input.replace(/^.*<([^<>]+)>$/, "$1").trim();
    if (!/^[^@\s]+@[^@\s]+$/.test(box)) throw new HttpError(400, "invalid_request", "address must be a valid email address.");
    out.address = box;
  } else {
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

async function readText(req: IncomingMessage): Promise<string> {
  const chunks: Buffer[] = [];
  for await (const c of req) chunks.push(Buffer.isBuffer(c) ? c : Buffer.from(String(c)));
  return Buffer.concat(chunks).toString("utf8");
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

const suppressionTarget = (s: { address?: string | null; domain?: string | null }) =>
  s.address ? `a:${s.address}` : `d:${s.domain ?? ""}`;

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
  return ep;
}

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
  if (!present && partial) throw new HttpError(400, "invalid_request", "At least one of url, events or description is required.");
  if (!partial && (out.url === undefined || out.events === undefined)) throw new HttpError(400, "invalid_request", "url must be http or https and events must not be empty.");
  return out;
}

type Route = [method: string, pattern: RegExp, handler: (m: string[], req: IncomingMessage, url: URL) => Promise<[number, unknown, string?]> | [number, unknown, string?]];

const routes: Route[] = [
  ["GET", /^\/v1\/me$/, () => [200, me]],
  ["GET", /^\/v1\/instance\/health$/, () => [200, { status: "healthy", version: "0.2.0-dev", workers: { running: 4, total: 4 }, queue_depth: 12, oldest_job_seconds: 3 } satisfies S["InstanceHealth"]]],
  ["GET", /^\/v1\/stats$/, (_m, req, url) => {
    const r = url.searchParams.get("range");
    const range = r === "7d" || r === "30d" ? r : "24h";
    return [200, stats(storeFor(req), range)];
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
    const after = createdBound(url, "after");
    const before = createdBound(url, "before");
    const list = s.emails
      .map((e) => settle(s, e))
      .filter((e) => !status || e.status === status)
      .filter((e) => !tag || e.tags[tag[0]] === tag[1])
      .filter((e) => !toFilter || e.to.some((address) => address.toLowerCase() === toFilter.toLowerCase()))
      .filter((e) => {
        const created = new Date(e.created_at).getTime();
        return (after === null || created >= after) && (before === null || created < before);
      })
      .filter((e) => {
        if (!q) return true;
        const extra = s.extraRecipients.get(e.id);
        return [e.from, e.subject, ...e.to, ...(extra?.cc ?? []), ...(extra?.bcc ?? []), ...Object.values(e.tags)].some((x) => x.toLowerCase().includes(q));
      })
      .map(({ id, status: st, from, to, subject, tags, created_at, last_event_at }): S["EmailSummary"] => ({ id, status: st, from, to, subject, tags, created_at, last_event_at }));
    return [200, page(list, url)];
  }],
  ["POST", /^\/v1\/emails$/, async (_m, req) => {
    const s = storeFor(req);
    const body = parseSend(await readJson(req));
    const fingerprint = canonicalSend(body);
    const key = req.headers["idempotency-key"];
    if (typeof key === "string" && key.length > 255) throw new HttpError(400, "invalid_idempotency_key", "Idempotency-Key may be at most 255 characters.");
    const prior = typeof key === "string" && key !== "" ? s.idempotency.get(key) : undefined;
    if (prior && prior.expiresAt > Date.now()) {
      if (prior.body !== fingerprint) throw new HttpError(409, "idempotency_conflict", "That Idempotency-Key was already used with a different payload.");
      const email = s.emails.find((e) => e.id === prior.response.id);
      const status = email ? settle(s, email).status : prior.response.status;
      return [200, { id: prior.response.id, status } satisfies S["SendEmailResponse"]];
    }
    if (prior && typeof key === "string") s.idempotency.delete(key);
    const e = addEmail(s, body);
    const out: S["SendEmailResponse"] = { id: e.id, status: e.status };
    if (typeof key === "string" && key !== "") s.idempotency.set(key, { body: fingerprint, response: out, expiresAt: Date.now() + 24 * 60 * 60 * 1000 });
    return [202, out];
  }],
  ["POST", /^\/v1\/emails\/([\w-]+)\/cancel$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const e = settle(s, find(s.emails, id, "email"));
    if (e.status !== "scheduled") throw new HttpError(409, "email_not_cancellable", "Only a scheduled email can be canceled.");
    e.status = "canceled";
    const now = new Date().toISOString();
    const evs = s.events.get(e.id) ?? [];
    evs.push({ id: `ev_${Math.random().toString(36).slice(2, 14)}`, type: "email.canceled", subject_id: e.id, created_at: now, detail: "Canceled by the API before its scheduled time", response: null, actor_api_key_id: e.api_key_id ?? null, actor_api_key_name: e.api_key_name ?? null, actor_user_id: null, actor_user_name: null });
    s.events.set(e.id, evs);
    e.last_event_at = now;
    return [200, { id: e.id, status: e.status } satisfies S["SendEmailResponse"]];
  }],
  ["GET", /^\/v1\/emails\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, settle(s, find(s.emails, id, "email"))];
  }],
  ["GET", /^\/v1\/events$/, (_m, req, url) => {
    const s = storeFor(req);
    const subject = url.searchParams.get("subject_id") ?? "";
    const email = s.emails.find((e) => e.id === subject);
    if (email) settle(s, email);
    return [200, page(s.events.get(subject) ?? [], url)];
  }],
  ["GET", /^\/v1\/inbound$/, (_m, req, url) => {
    const s = storeFor(req);
    const status = url.searchParams.get("status");
    const list = s.inbound
      .filter((m) => !status || m.status === status)
      .map(({ id, status: st, from, to, cc, recipients, subject, date, size_bytes, received_at }): S["InboundSummary"] => ({ id, status: st, from, to, cc, recipients, subject, date, size_bytes, received_at }));
    return [200, page(list, url)];
  }],
  ["GET", /^\/v1\/inbound\/([\w-]+)$/, ([, id = ""], req) => [200, find(storeFor(req).inbound, id, "inbound message")]],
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
  ["POST", /^\/v1\/inbound\/([\w-]+)\/reprocess$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const m = reprocess(s, find(s.inbound, id, "inbound message"));
    return [202, { id: m.id, status: m.status, from: m.from, to: m.to, cc: m.cc, recipients: m.recipients, subject: m.subject, date: m.date, size_bytes: m.size_bytes, received_at: m.received_at } satisfies S["InboundSummary"]];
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
      if (requestedProvider !== "ses" && requestedProvider !== "smtp") throw new HttpError(400, "invalid_provider", "provider must be ses or smtp.");
      if (requestedProvider !== "ses") throw new HttpError(422, "provider_mismatch", "This mock instance sends through ses; per-domain providers arrive in v0.2.");
    }
    const rawRegion = isObj(body) ? field(body, "region") : undefined;
    const region = typeof rawRegion === "string" ? rawRegion.trim().toLowerCase() : "";
    if (rawRegion !== undefined && (region === "" || region.length > 64)) throw new HttpError(400, "invalid_region", "region must be a non-empty value of at most 64 characters.");
    if (s.domains.some((d) => d.name === name)) throw new HttpError(409, "domain_exists", `${name} is already in this project.`);
    return [201, addDomain(s, name, region || undefined)];
  }],
  ["GET", /^\/v1\/domains\/([\w-]+)\/records$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const d = find(s.domains, id, "domain");
    return [200, s.dnsClock.has(d.id) ? checkDns(s, d) : { domain: d, records: s.records.get(d.id) ?? [], instructions: domainInstructions(d) }];
  }],
  ["POST", /^\/v1\/domains\/([\w-]+)\/verify$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, checkDns(s, find(s.domains, id, "domain"))];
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
    const q = (url.searchParams.get("q") ?? "").toLowerCase();
    if ([...q].length > 200) throw new HttpError(400, "invalid_filter", "q must be at most 200 characters.");
    const list = storeFor(req).suppressions.filter(
      (s) =>
        (type === null || s.type === type) &&
        (q === "" || (s.address ?? "").toLowerCase().includes(q) || (s.domain ?? "").toLowerCase().includes(q)),
    );
    return [200, { data: list }];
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
  ["POST", /^\/v1\/webhook-deliveries\/([\w-]+)\/replay$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [202, attempt(s, find(s.deliveries, id, "delivery"))];
  }],
];

const handle: Connect.NextHandleFunction = (req, res, next) => {
  const url = new URL(req.url ?? "/", "http://mock");
  if (!url.pathname.startsWith("/v1/")) return next();
  const route = routes.find(([m, re]) => m === req.method && re.test(url.pathname));
  if (!route) return send(res, 404, { error: { code: "not_found", message: `${req.method} ${url.pathname} is not in api/openapi.yaml.` } });
  const [, re, fn] = route;
  const match = re.exec(url.pathname) ?? [];
  // A little latency so loading states are real.
  setTimeout(() => {
    Promise.resolve()
      .then(() => fn([...match], req, url))
      .then(([status, body, type]) => send(res, status, body, type))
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
