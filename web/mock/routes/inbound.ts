import type { Route, S } from "../shared.ts";
import { acceptInbound, iso, newId, reprocess } from "../data.ts";
import { HttpError, addressView, domainFilter, domainOf, field, find, isObj, mailboxFilter, mailboxOf, page, parseVerdict, readJson, readText, storeFor } from "../shared.ts";
import { randomBytes } from "node:crypto";

export const routes: Route[] = [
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
    const matched = s.inbound
      .filter((m) => !q || [m.id, m.from, m.subject, m.message_id, ...m.to, ...m.cc, ...m.recipients].some((x) => x.toLowerCase().includes(q)))
      .filter((m) => !fromFilter || mailboxOf(m.from) === fromFilter)
      .filter((m) => !toFilter || [...m.to, ...m.recipients].some((address) => address.toLowerCase() === toFilter))
      .filter((m) => !domain || domainOf(m.from) === domain);
    const statusCounts: Record<string, number> = {};
    for (const m of matched) statusCounts[m.status] = Math.min((statusCounts[m.status] ?? 0) + 1, 10001);
    const list = matched
      .filter((m) => !status || m.status === status)
      .map(({ id, status: st, source, from, to, cc, recipients, subject, date, size_bytes, received_at, auth, route_rule_id }): S["InboundSummary"] => ({ id, status: st, source, from, to, cc, recipients, subject, date, size_bytes, received_at, auth, route_rule_id }));
    return [200, { ...page(list, url), status_counts: statusCounts }];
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
];
