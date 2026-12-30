import type { Route, S } from "../shared.ts";
import { addDomain, checkDns, domainInstructions, iso } from "../data.ts";
import { HttpError, field, find, isObj, page, readJson, storeFor } from "../shared.ts";

function defaultDomainTracking(id: string): S["DomainTrackingSettings"] {
  return {
    domain_id: id, tracking_open: null, tracking_click: null, tracking_plaintext: null,
    tracking_metadata: null, tracking_require_consent: null, tracking_domain: null,
    tracking_domain_status: "unset", tracking_domain_checked_at: null,
    tracking_target_host: "mail.example.com", tracking_domain_caa: [],
  };
}

export const routes: Route[] = [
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
    const rawSending = isObj(body) ? field(body, "sending") : undefined;
    const rawReceiving = isObj(body) ? field(body, "receiving") : undefined;
    if (rawSending !== undefined && typeof rawSending !== "boolean") throw new HttpError(400, "invalid_request", "sending must be a boolean.");
    if (rawReceiving !== undefined && typeof rawReceiving !== "boolean") throw new HttpError(400, "invalid_request", "receiving must be a boolean.");
    const sending = typeof rawSending === "boolean" ? rawSending : true;
    const receiving = typeof rawReceiving === "boolean" ? rawReceiving : true;
    if (!sending && !receiving) throw new HttpError(400, "invalid_domain_switches", "Enable sending, receiving, or both.");
    const created = addDomain(s, name, region || undefined, { sending, receiving });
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
  ["GET", /^\/v1\/domains\/([\w-]+)\/tracking$/, ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.domains, id, "domain");
    const cur = s.domainTracking.get(id) ?? defaultDomainTracking(id);
    return [200, cur];
  }],
  ["PATCH", /^\/v1\/domains\/([\w-]+)\/tracking$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.domains, id, "domain");
    const body = await readJson(req);
    if (!isObj(body)) throw new HttpError(400, "invalid_json", "The request body is not valid tracking JSON.");
    const cur = s.domainTracking.get(id) ?? defaultDomainTracking(id);
    const next = { ...cur };
    for (const key of ["tracking_open", "tracking_click", "tracking_plaintext", "tracking_metadata", "tracking_require_consent"] as const) {
      if (!(key in body)) continue;
      const v = field(body, key);
      if (v !== null && typeof v !== "boolean") throw new HttpError(400, "invalid_request", `${key} must be a boolean or null.`);
      next[key] = v;
    }
    if ("tracking_domain" in body) {
      const v = field(body, "tracking_domain");
      if (v === null) { next.tracking_domain = null; next.tracking_domain_status = "unset"; next.tracking_domain_checked_at = null; }
      else if (typeof v === "string" && /^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/.test(v.trim().toLowerCase())) {
        if (v.trim().toLowerCase() !== next.tracking_domain) { next.tracking_domain_status = "pending"; next.tracking_domain_checked_at = null; }
        next.tracking_domain = v.trim().toLowerCase();
      } else throw new HttpError(400, "invalid_tracking_domain", "tracking_domain must be a lowercase DNS domain such as track.example.com.");
    }
    s.domainTracking.set(id, next);
    return [200, next];
  }],
  ["POST", /^\/v1\/domains\/([\w-]+)\/tracking\/verify$/, ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.domains, id, "domain");
    const cur = s.domainTracking.get(id);
    if (!cur?.tracking_domain) throw new HttpError(422, "tracking_domain_not_set", "Set tracking_domain before verifying it.");
    const next: S["DomainTrackingSettings"] = { ...cur, tracking_domain_status: "verified", tracking_domain_checked_at: new Date().toISOString(), tracking_domain_caa: [] };
    s.domainTracking.set(id, next);
    return [200, next];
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
];
