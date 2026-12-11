// Dev-only mock of the herald API, served by Vite on /v1 so the dashboard runs
// without the Go server. Implements api/openapi.yaml over the fixtures in
// data.ts; mutations change the in-memory store until the dev server restarts.
// Not part of the production build (vite.config.ts only adds it to `serve`,
// and to `preview` when HERALD_MOCK=1 for the e2e smoke).
import { randomBytes } from "node:crypto";
import type { IncomingMessage, ServerResponse } from "node:http";

import type { Connect, Plugin } from "vite";

import type { components } from "../src/api/schema";

import { addDomain, addEmail, attempt, broadcastOut, checkDns, domainInstructions, fanOut, iso, me, newId, reprocess, segmentMatches, segmentOut, settle, stats, stores, testDelivery, type ProjectStore } from "./data.ts";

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
    if (key !== "email_contains" && key !== "properties" && key !== "topic") {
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
  return {
    ...(typeof emailContains === "string" && emailContains !== "" ? { email_contains: emailContains } : {}),
    ...(Object.keys(properties).length > 0 ? { properties } : {}),
    ...(topic ? { topic } : {}),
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
  ["GET", /^\/v1\/templates$/, (_m, req) => [200, { data: storeFor(req).templates } satisfies S["TemplateList"]]],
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
    const b: S["Broadcast"] = {
      id: newId("bc_"),
      name,
      template_id: templateId,
      from,
      segment_id: typeof segmentId === "string" ? segmentId : null,
      topic_id: typeof topicId === "string" ? topicId : null,
      status: scheduledAt !== null && Date.parse(scheduledAt) > Date.now() ? "scheduled" : "draft",
      scheduled_at: scheduledAt,
      recipient_count: 0,
      suppressed_count: 0,
      failed_count: 0,
      pending_count: 0,
      sent_count: 0,
      delivered_count: 0,
      bounced_count: 0,
      complained_count: 0,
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
      .map(({ id: eid, status: st, from, to, subject, tags, created_at, last_event_at }): S["EmailSummary"] => ({ id: eid, status: st, from, to, subject, tags, created_at, last_event_at }));
    return [200, page(list, url)];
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
