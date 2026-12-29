import type { ContactProperties } from "../../src/lib/contacts.ts";
import type { Route, S } from "../shared.ts";
import { asJsonObject, asJsonValue } from "../../src/lib/contacts.ts";
import { iso, settle } from "../data.ts";
import { HttpError, addContact, asProps, contactEvent, contactFields, contactMailbox, csvCell, csvRecords, field, find, isObj, page, readJson, readText, storeFor } from "../shared.ts";

export const routes: Route[] = [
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
    const optOut = field(body, "unsubscribed");
    if (rawEmail === undefined && rawProps === undefined && optOut === undefined) {
      throw new HttpError(400, "invalid_request", "Give email_address, properties and/or unsubscribed to update.");
    }
    if (typeof optOut === "boolean") c.unsubscribed = optOut;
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
];
