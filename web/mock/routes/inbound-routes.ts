import type { Route, S } from "../shared.ts";
import { evaluateInboundRoutes, iso, newId } from "../data.ts";
import { HttpError, MAILBOX_RE, field, find, forbidTestMode, inboundSourceOut, isObj, newSourceToken, parseInboundRoute, parseInboundSource, readJson, storeFor } from "../shared.ts";

function mailboxList(raw: unknown, name: string, required: boolean): string[] {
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
}

function optText(raw: unknown, name: string): string {
  if (raw === undefined) return "";
  if (typeof raw !== "string" || [...raw].length > 1000) throw new HttpError(400, "invalid_request", `${name} must be at most 1000 characters.`);
  return raw.trim();
}

export const routes: Route[] = [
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
    const recipients = mailboxList(field(v, "recipients"), "recipients", true);
    const to = mailboxList(field(v, "to"), "to", false);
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
  ["POST", /^\/v1\/inbound-sources\/([\w-]+)\/test$/, ([, id = ""], req) => {
    forbidTestMode(req);
    const s = storeFor(req);
    const src = find(s.inboundSources, id, "inbound source");
    if (src.type !== "ses") throw new HttpError(400, "invalid_request", "Only an ses inbound source has an S3 bucket to probe; other source types are proven by delivering a test message.");
    const creds = s.inboundSourceCreds.get(src.id) ?? {};
    const bucket = typeof creds.bucket_name === "string" ? creds.bucket_name.trim() : "";
    if (!(typeof creds.access_key_id === "string" && creds.access_key_id.trim() && typeof creds.secret_access_key === "string" && creds.secret_access_key.trim())) {
      return [200, { id: src.id, type: src.type, ok: false, latency_ms: 8, detail: "AWS credentials are not configured for this source." }];
    }
    if (!bucket) {
      return [200, { id: src.id, type: src.type, ok: false, latency_ms: 8, detail: "Set the S3 bucket allowlist to the receipt bucket so herald can verify bucket access." }];
    }
    return [200, { id: src.id, type: src.type, ok: true, latency_ms: 12, detail: `S3 bucket "${bucket}" is reachable in ${typeof creds.region === "string" && creds.region ? creds.region : "us-east-1"}.` }];
  }],
  ["POST", /^\/v1\/inbound-sources\/([\w-]+)\/rotate-token$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const src = find(s.inboundSources, id, "inbound source");
    if (src.type !== "push" && src.type !== "ses" && src.type !== "mailgun" && src.type !== "postmark" && src.type !== "sendgrid" && src.type !== "webhook") throw new HttpError(400, "invalid_request", "Only a push, ses, mailgun, postmark, sendgrid or webhook source has a token to rotate.");
    const { token, prefix } = newSourceToken();
    src.token_prefix = prefix;
    src.updated_at = iso(Date.now());
    return [200, { token, token_prefix: prefix }];
  }],
];
