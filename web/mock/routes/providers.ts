import type { Route, S } from "../shared.ts";
import { SES_PROVIDER_ID, SMTP_PROVIDER_ID, iso, newId } from "../data.ts";
import { HttpError, find, parseProvider, parseWarmupFields, providerOut, readJson, storeFor, warmupOut, warmupValues } from "../shared.ts";

export const routes: Route[] = [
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
  ["GET", /^\/v1\/providers\/([\w-]+)\/monitoring$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const p = find(s.providers, id, "provider");
    if (p.type !== "ses" && p.type !== "sesv2") {
      throw new HttpError(400, "invalid_request", "Only Amazon SES providers expose live monitoring.");
    }
    const now = Date.now();
    return [200, {
      provider_id: p.id,
      provider_type: p.type,
      region: p.region ?? "",
      max_24_hour_send: 50000,
      max_send_rate: 14,
      sent_last_24_hours: 127,
      month_to_date_sent: 4128,
      sending_enabled: true,
      production_access_enabled: true,
      enforcement_status: "HEALTHY",
      usage_metric_at: iso(now - 3_600_000),
      checked_at: iso(now),
    } satisfies S["SESMonitoring"]];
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
];
