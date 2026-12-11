// Dev-only mock of the herald API, served by Vite on /v1 so the dashboard runs
// without the Go server. Implements api/openapi.yaml over the fixtures in
// data.ts; mutations change the in-memory store until the dev server restarts.
// Not part of the production build (vite.config.ts only adds it to `serve`,
// and to `preview` when HERALD_MOCK=1 for the e2e smoke).
import { randomBytes } from "node:crypto";
import type { IncomingMessage, ServerResponse } from "node:http";

import type { Connect, Plugin } from "vite";

import type { components } from "../src/api/schema";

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

type ProviderCreds = { access_key_id?: string; secret_access_key?: string; username?: string; password?: string };

function providerOut(s: ProjectStore, p: S["Provider"]): S["Provider"] {
  const c = s.providerCreds.get(p.id);
  return { ...p, credentials_set: Boolean(c?.access_key_id || c?.secret_access_key || c?.username || c?.password) };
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
  if (type !== undefined && type !== "ses" && type !== "smtp") throw new HttpError(400, "invalid_request", "name and a type of ses or smtp are required.");
  if (!partial && (name === undefined || name === "" || [...(name ?? "")].length > 120 || type === undefined)) {
    throw new HttpError(400, "invalid_request", "name and a type of ses or smtp are required.");
  }
  if (partial && name !== undefined && (name === "" || [...name].length > 120)) {
    throw new HttpError(400, "invalid_request", "name must be non-blank and at most 120 characters.");
  }
  const kind = existing?.type ?? type;
  const out: ParsedProvider = { creds: {} };
  if (name !== undefined) out.name = name;
  if (type === "ses" || type === "smtp") out.type = type;
  const opt = (k: string, max: number, msg: string): string | undefined => {
    const raw = strField(v, k);
    if (raw === undefined) return undefined;
    if ([...raw].length > max) throw new HttpError(400, "invalid_request", msg);
    return raw;
  };
  if (kind === "ses") {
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
      throw new HttpError(400, "invalid_request", "An ses provider needs region, access_key_id and secret_access_key.");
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

type InboundSourceCreds = { password?: string; api_key?: string; signing_secret?: string };

function inboundSourceOut(s: ProjectStore, src: S["InboundSource"]): S["InboundSource"] {
  const c = s.inboundSourceCreds.get(src.id);
  const push = src.type === "push";
  return { ...src, credentials_set: push ? false : Boolean(c?.password || c?.api_key || c?.signing_secret) };
}

interface ParsedInboundSource {
  name?: string; type?: S["InboundSourceType"]; domainId?: string | null; enabled?: boolean;
  host?: string | null; port?: number; username?: string | null; creds: InboundSourceCreds | null;
}

const SOURCE_TYPES: readonly string[] = ["push", "smtp", "provider", "imap"];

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
  if (type !== undefined && !SOURCE_TYPES.includes(type)) throw new HttpError(400, "invalid_request", "name and a type of push, smtp, provider or imap are required.");
  if (!partial && (name === undefined || name === "" || [...(name ?? "")].length > 120 || type === undefined)) {
    throw new HttpError(400, "invalid_request", "name and a type of push, smtp, provider or imap are required.");
  }
  if (partial && name !== undefined && (name === "" || [...name].length > 120)) {
    throw new HttpError(400, "invalid_request", "name must be non-blank and at most 120 characters.");
  }
  const checkedType: S["InboundSourceType"] | undefined =
    type === "push" || type === "smtp" || type === "provider" || type === "imap" ? type : undefined;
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
    for (const k of ["password", "api_key", "signing_secret"] as const) {
      const raw = field(credsRaw, k);
      if (raw === undefined) continue;
      if (typeof raw !== "string" || [...raw].length > 512) throw new HttpError(400, "invalid_request", "Each credential must be at most 512 characters.");
      creds[k] = raw;
    }
    out.creds = creds;
  }
  return out;
}

function newSourceToken() {
  const token = `ins_${randomBytes(24).toString("base64url")}`;
  return { token, prefix: token.slice(0, 8) };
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
    find(s.inbound, id, "inbound message");
    return [200, s.raw.get(id) ?? "", "message/rfc822"];
  }],
  ["POST", /^\/v1\/inbound\/([\w-]+)\/reprocess$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const m = reprocess(s, find(s.inbound, id, "inbound message"));
    return [202, { id: m.id, status: m.status, from: m.from, to: m.to, cc: m.cc, recipients: m.recipients, subject: m.subject, date: m.date, size_bytes: m.size_bytes, received_at: m.received_at } satisfies S["InboundSummary"]];
  }],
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
    const rawProviderId = isObj(body) ? field(body, "provider_id") : undefined;
    let selected: S["Provider"] | undefined;
    if (rawProviderId !== undefined) {
      if (typeof rawProviderId !== "string" || rawProviderId.trim() === "") throw new HttpError(400, "invalid_provider_id", "provider_id must be a provider id or null.");
      selected = s.providers.find((p) => p.id === rawProviderId.trim());
      if (!selected) throw new HttpError(400, "invalid_provider_id", "provider_id does not name a provider in this project.");
      if (requestedProvider !== undefined && requestedProvider !== selected.type) throw new HttpError(422, "provider_mismatch", `provider does not match the selected provider's type ${selected.type}.`);
    }
    if (s.domains.some((d) => d.name === name)) throw new HttpError(409, "domain_exists", `${name} is already in this project.`);
    const created = addDomain(s, name, region || undefined);
    if (selected) {
      created.provider_id = selected.id;
      created.provider = selected.type;
      if (selected.type === "ses") created.region = selected.region ?? created.region;
    }
    return [201, created];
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
  ["PATCH", /^\/v1\/domains\/([\w-]+)$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const d = find(s.domains, id, "domain");
    const body = await readJson(req);
    if (!isObj(body) || !("provider_id" in body)) throw new HttpError(400, "invalid_request", "provider_id is required (null clears the selection).");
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
      if (p.type === "ses") d.region = p.region ?? d.region;
    }
    d.status = "pending";
    d.checked_at = iso(Date.now());
    return [200, d];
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
      host: parsed.type === "smtp" ? parsed.host ?? null : null,
      port: parsed.type === "smtp" ? parsed.port ?? 587 : null,
      security: parsed.type === "smtp" ? parsed.security ?? "starttls" : null,
      helo: parsed.type === "smtp" ? parsed.helo ?? null : null,
      credentials_set: false,
      created_at: now,
      updated_at: now,
    };
    s.providers.push(p);
    s.providerCreds.set(p.id, parsed.creds);
    return [201, providerOut(s, p)];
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
    if (p.type === "ses") {
      if ((parsed.region ?? p.region ?? "") === "") throw new HttpError(400, "invalid_request", "An ses provider needs a region.");
      if (!creds.access_key_id || !creds.secret_access_key) throw new HttpError(400, "invalid_request", "An ses provider needs access_key_id and secret_access_key.");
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
    if (s.domains.some((d) => d.provider_id === id)) throw new HttpError(409, "provider_in_use", "A domain still selects this provider; change the domain's provider selection first.");
    s.providers = s.providers.filter((p) => p.id !== id);
    s.providerCreds.delete(id);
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
    const { token, prefix } = isPush ? newSourceToken() : { token: null, prefix: null };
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
    if (src.type !== "push") throw new HttpError(400, "invalid_request", "Only a push source has a token to rotate.");
    const { token, prefix } = newSourceToken();
    src.token_prefix = prefix;
    src.updated_at = iso(Date.now());
    return [200, { token, token_prefix: prefix }];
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
