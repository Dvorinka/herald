import type { Route, S } from "../shared.ts";
import { iso, me, newId } from "../data.ts";
import { HttpError, apiKeyFields, apiKeySecret, find, readJson, senderDomain, storeFor } from "../shared.ts";

export const routes: Route[] = [
  ["POST", /^\/v1\/api-keys$/, async (_m, req) => {
    const s = storeFor(req);
    const body = apiKeyFields(await readJson(req));
    const secret = apiKeySecret(body.mode);
    const key: S["ApiKey"] = {
      id: newId("key_"),
      name: body.name,
      prefix: secret.slice(0, 12),
      mode: body.mode,
      scopes: body.scopes ?? ["read"],
      created_at: iso(Date.now()),
      last_used_at: null,
      last_mcp_at: null,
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
];
