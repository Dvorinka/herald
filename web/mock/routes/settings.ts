import type { Route, S } from "../shared.ts";
import { newId, projectRecord, stores } from "../data.ts";
import { HttpError, assertProjectAdmin, field, isObj, readJson, requireCurrentProjectAdmin, storeFor, strValue, validRate, webhookURL } from "../shared.ts";

export const routes: Route[] = [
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
    const expire = field(body, "expire_attachments");
    if (expire !== undefined) {
      if (typeof expire !== "boolean") throw new HttpError(400, "invalid_request", "expire_attachments must be boolean.");
      next.expire_attachments = expire;
    }
    if (expire === undefined && field(body, "inbound_days") === undefined && field(body, "outbound_days") === undefined) throw new HttpError(400, "invalid_request", "inbound_days and/or outbound_days (integer days, 0-36500) are required.");
    s.retention = next;
    return [200, s.retention];
  }],
  ["GET", /^\/v1\/settings\/campaigns$/, (_m, req) => [200, storeFor(req).campaign]],
  ["PATCH", /^\/v1\/settings\/campaigns$/, async (_m, req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    if (!isObj(body) || Object.keys(body).length === 0) throw new HttpError(400, "invalid_request", "Give at least one campaign setting to change.");
    const privacy = field(body, "privacy_url");
    if (typeof privacy === "string" && privacy !== "" && !/^https?:\/\/[^/]+/.test(privacy)) throw new HttpError(400, "invalid_request", "privacy_url must be an http or https URL.");
    s.campaign = { ...s.campaign, ...body };
    return [200, s.campaign];
  }],
  ["GET", /^\/v1\/settings\/usage-limits$/, (_m, req) => [200, storeFor(req).usageLimits]],
  ["PATCH", /^\/v1\/settings\/usage-limits$/, async (_m, req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    if (!isObj(body) || Object.keys(body).length === 0) throw new HttpError(400, "invalid_request", "Give at least one usage limit to change.");
    const checks = [
      ["monthly_message_limit", 100000000],
      ["sms_daily_limit", 100000],
      ["voice_daily_limit", 100000],
      ["usage_alert_percent", 100],
    ] as const;
    const next = { ...s.usageLimits };
    let changed = false;
    for (const [key, limit] of checks) {
      const v = field(body, key);
      if (v === undefined) continue;
      if (typeof v !== "number" || !Number.isInteger(v) || v < 0 || v > limit) {
        throw new HttpError(400, "invalid_request", "monthly_message_limit must be 0 to 100000000, sms_daily_limit and voice_daily_limit must be 0 to 100000, and usage_alert_percent must be 0 to 100.");
      }
      next[key] = v;
      changed = true;
    }
    if (!changed) throw new HttpError(400, "invalid_request", "Give at least one usage limit to change.");
    s.usageLimits = next;
    return [200, s.usageLimits];
  }],
  ["GET", /^\/v1\/tracking\/links$/, (_m, req, url) => {
    const s = storeFor(req);
    const messageId = url.searchParams.get("message_id") ?? "";
    const channel = url.searchParams.get("channel") ?? "";
    const data = s.trackingLinks.filter((l) => (messageId === "" || l.subject_id === messageId) && (channel === "" || l.channel === channel));
    return [200, { data }];
  }],
  ["GET", /^\/v1\/deliverability\/reports$/, (_m, req, url) => {
    const s = storeFor(req);
    const domain = url.searchParams.get("domain") ?? "";
    const kind = url.searchParams.get("kind") ?? "";
    const data = s.deliverabilityReports.filter((r) => (domain === "" || r.domain === domain) && (kind === "" || r.kind === kind));
    return [200, { data }];
  }],
  ["POST", /^\/v1\/deliverability\/reports$/, async (_m, req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    if (!isObj(body)) throw new HttpError(400, "invalid_json", "The request body is not valid JSON.");
    const domain = strValue(body, "domain").trim().toLowerCase();
    const kind = field(body, "kind");
    if (kind !== "postmaster" && kind !== "seed") throw new HttpError(400, "invalid_request", "kind must be postmaster or seed.");
    if (!/^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/.test(domain)) throw new HttpError(400, "invalid_request", "domain must be a DNS domain such as example.com.");
    if (!s.domains.some((d) => d.name.toLowerCase() === domain)) throw new HttpError(422, "domain_not_registered", "Register the domain in this project before importing deliverability reports for it.");
    const summary = field(body, "summary");
    const payload = field(body, "payload");
    // SAFETY: domain/kind/period were validated above and summary/payload are
    // checked JSON objects before this schema-typed report is built.
    const report = {
      id: newId("drp"), domain, kind,
      period_start: strValue(body, "period_start"), period_end: strValue(body, "period_end"),
      source: strValue(body, "source"),
      summary: isObj(summary) ? summary : {}, payload: isObj(payload) ? payload : {},
      created_at: new Date().toISOString(),
    } as S["DeliverabilityReport"];
    s.deliverabilityReports = [report, ...s.deliverabilityReports];
    return [201, report];
  }],
  ["GET", /^\/v1\/settings\/tracking$/, (_m, req) => [200, storeFor(req).tracking]],
  ["PATCH", /^\/v1\/settings\/tracking$/, async (_m, req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    if (!isObj(body)) throw new HttpError(400, "invalid_json", "The request body is not valid JSON.");
    const next = { ...s.tracking };
    const flagKeys = ["tracking_open", "tracking_click", "tracking_plaintext", "tracking_metadata", "tracking_require_consent"] as const;
    const boolKeys = ["tracking_enabled", ...flagKeys] as const;
    const vals: Partial<Record<(typeof boolKeys)[number], boolean>> = {};
    for (const key of boolKeys) {
      if (!(key in body)) continue;
      const v = field(body, key);
      if (typeof v !== "boolean") throw new HttpError(400, "invalid_request", `${key} must be a boolean.`);
      vals[key] = v;
    }
    const hasEnabled = "tracking_enabled" in body;
    const flagPresent = flagKeys.some((key) => key in body);
    const hasDomain = "tracking_domain" in body;
    if (!hasEnabled && !flagPresent && !hasDomain) throw new HttpError(400, "invalid_request", "Send a tracking flag and/or tracking_domain.");
    if (vals.tracking_enabled === false && flagKeys.some((key) => vals[key] === true)) {
      throw new HttpError(400, "invalid_request", "tracking_enabled cannot be false while a tracking option is true.");
    }
    if (hasEnabled || flagPresent) {
      let flags = { open: next.tracking_open, click: next.tracking_click, plaintext: next.tracking_plaintext, metadata: next.tracking_metadata, requireConsent: next.tracking_require_consent };
      if (hasEnabled) {
        if (vals.tracking_enabled === false) flags = { open: false, click: false, plaintext: false, metadata: false, requireConsent: flags.requireConsent };
        else if (!flagPresent) flags = { open: true, click: true, plaintext: false, metadata: true, requireConsent: flags.requireConsent };
      }
      if (vals.tracking_open !== undefined) flags.open = vals.tracking_open;
      if (vals.tracking_click !== undefined) flags.click = vals.tracking_click;
      if (vals.tracking_plaintext !== undefined) flags.plaintext = vals.tracking_plaintext;
      if (vals.tracking_metadata !== undefined) flags.metadata = vals.tracking_metadata;
      if (vals.tracking_require_consent !== undefined) flags.requireConsent = vals.tracking_require_consent;
      if (!flags.open && !flags.click) {
        flags.plaintext = false;
        flags.metadata = false;
      }
      next.tracking_open = flags.open;
      next.tracking_click = flags.click;
      next.tracking_plaintext = flags.plaintext;
      next.tracking_metadata = flags.metadata;
      next.tracking_require_consent = flags.requireConsent;
      next.tracking_enabled = flags.open || flags.click;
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
    const minSample = isObj(body) ? field(body, "min_sample_size") : undefined;
    const emails = isObj(body) ? field(body, "alert_emails") : undefined;
    const webhook = isObj(body) ? field(body, "alert_webhook_url") : undefined;
    if (bounce === undefined && complaint === undefined && minSample === undefined && emails === undefined && webhook === undefined) throw new HttpError(400, "invalid_request", "bounce_rate, complaint_rate, min_sample_size, alert_emails and/or alert_webhook_url are required.");
    if (!validRate(bounce) || !validRate(complaint)) throw new HttpError(400, "invalid_request", "Alert rates must be greater than 0 and at most 1.");
    if (minSample !== undefined && (typeof minSample !== "number" || !Number.isInteger(minSample) || minSample < 1 || minSample > 100000)) {
      throw new HttpError(400, "invalid_request", "min_sample_size must be between 1 and 100000.");
    }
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
    if (typeof minSample === "number") s.thresholds.min_sample_size = minSample;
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
  ["GET", /^\/v1\/settings\/security$/, (_m, req) => {
    const s = storeFor(req);
    return [200, mockSecurity.get(s.project.id) ?? defaultMockSecurity];
  }],
  ["PATCH", /^\/v1\/settings\/security$/, async (_m, req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    if (!isObj(body)) throw new HttpError(400, "invalid_json", "The request body is not valid JSON.");
    const cur = { ...(mockSecurity.get(s.project.id) ?? defaultMockSecurity) };
    const reqTotp = field(body, "require_totp");
    const encBodies = field(body, "encrypt_bodies_at_rest");
    const siemOn = field(body, "siem_enabled");
    const siemUrl = field(body, "siem_webhook_url");
    if (typeof reqTotp === "boolean") cur.require_totp = reqTotp;
    if (typeof encBodies === "boolean") cur.encrypt_bodies_at_rest = encBodies;
    if (typeof siemOn === "boolean") cur.siem_enabled = siemOn;
    if (typeof siemUrl === "string") {
      const trimmed = siemUrl.trim();
      if (trimmed === "") {
        cur.siem_webhook_set = false;
      } else {
        if (webhookURL(trimmed)) throw new HttpError(400, "invalid_url", "That SIEM webhook URL is not allowed.");
        cur.siem_webhook_set = true;
      }
    }
    mockSecurity.set(s.project.id, cur);
    return [200, cur];
  }],
  ["GET", /^\/v1\/audit-log\/checkpoint$/, () => [200, {
    seq: 42,
    record_id: "aud_mock_042",
    record_hash: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
    count: 42,
    signed_at: new Date().toISOString(),
    signed: false,
  }]],
  ["GET", /^\/v1\/settings\/schema$/, () => [200, {
    groups: MOCK_GROUPS,
    settings: mockInstanceEntries().map(({ key, env_var, group, type, default: def, secret, bootstrap_only, hot_reloadable, description, enum: enums }) => ({
      key, env_var, group, type, default: def, secret, bootstrap_only, hot_reloadable, description, ...(enums ? { enum: enums } : {}),
    })),
  }]],
  ["GET", /^\/v1\/settings\/instance$/, () => [200, mockInstanceSnapshot()]],
  ["PATCH", /^\/v1\/settings\/instance$/, async (_m, req) => {
    const body = await readJson(req);
    if (!isObj(body)) throw new HttpError(400, "invalid_json", "Provide values map.");
    const values = field(body, "values");
    if (!isObj(values)) throw new HttpError(400, "invalid_json", "Provide values map.");
    const dryRun = field(body, "dry_run") === true;
    const entries = mockInstanceEntries();
    const changes: S["SettingChange"][] = [];
    for (const [k, raw] of Object.entries(values)) {
      const item = entries.find((e) => e.key === k);
      if (!item) throw new HttpError(400, "unknown_setting", `Unknown setting key: ${k}`);
      if (item.bootstrap_only) throw new HttpError(400, "bootstrap_only", `${item.env_var} is bootstrap-only.`);
      const val = String(raw ?? "");
      changes.push({
        key: item.key,
        env_var: item.env_var,
        before: item.secret ? (item.secret_set ? "(set)" : "(not set)") : item.value,
        after: item.secret ? (val ? "(set)" : "(not set)") : val,
        secret: item.secret,
        restart_required: !item.hot_reloadable,
      });
      if (!dryRun) mockInstanceOverrides.set(k, val);
    }
    return [200, { ...mockInstanceSnapshot(), dry_run: dryRun, changes }];
  }],
  ["DELETE", /^\/v1\/settings\/instance\/([\w.-]+)$/, ([, key = ""]) => {
    const removed = mockInstanceOverrides.delete(key);
    return [200, { ...mockInstanceSnapshot(), removed }];
  }],
  ["POST", /^\/v1\/settings\/instance\/sync$/, () => [200, { env_sync: { status: "synced", path: "/etc/herald/herald.env", last_synced_at: new Date().toISOString() }, restart_required: mockInstanceSnapshot().restart_required }]],
];

const defaultMockSecurity: S["SecuritySettings"] = {
  require_totp: false,
  encrypt_bodies_at_rest: false,
  instance_encrypt_bodies_at_rest: false,
  siem_enabled: false,
  siem_webhook_set: false,
  siem_last_seq: 0,
};
const mockSecurity = new Map<string, S["SecuritySettings"]>();

const MOCK_GROUPS: S["SettingsGroup"][] = [
  { id: "core", label: "Core & bootstrap" },
  { id: "security", label: "Security & post-quantum" },
  { id: "mail", label: "Outbound mail" },
  { id: "observability", label: "Observability & logging" },
];

const mockInstanceOverrides = new Map<string, string>();

function mockInstanceEntries(): S["ResolvedSetting"][] {
  const defs: Omit<S["ResolvedSetting"], "source" | "secret_set" | "restart_required" | "drifted" | "value">[] = [
    { key: "database_url", env_var: "HERALD_DATABASE_URL", group: "core", type: "string", default: "", secret: true, bootstrap_only: true, hot_reloadable: false, description: "PostgreSQL connection string (ENV-only)." },
    { key: "tls_pq_mode", env_var: "HERALD_TLS_PQ_MODE", group: "security", type: "enum", enum: ["hybrid", "strict", "classic"], default: "hybrid", secret: false, bootstrap_only: false, hot_reloadable: true, description: "Post-quantum TLS key-exchange preference." },
    { key: "encrypt_bodies_at_rest", env_var: "HERALD_ENCRYPT_BODIES_AT_REST", group: "security", type: "bool", default: "false", secret: false, bootstrap_only: false, hot_reloadable: true, description: "Encrypt all new email and inbound bodies with hbenc1:." },
    { key: "smtp_host", env_var: "HERALD_SMTP_HOST", group: "mail", type: "string", default: "", secret: false, bootstrap_only: false, hot_reloadable: false, description: "Default SMTP relay hostname." },
    { key: "smtp_password", env_var: "HERALD_SMTP_PASSWORD", group: "mail", type: "string", default: "", secret: true, bootstrap_only: false, hot_reloadable: false, description: "Default SMTP relay password." },
    { key: "log_level", env_var: "HERALD_LOG_LEVEL", group: "observability", type: "enum", enum: ["debug", "info", "warn", "error"], default: "info", secret: false, bootstrap_only: false, hot_reloadable: true, description: "Structured JSON log level." },
  ];
  return defs.map((d) => {
    const hasOv = mockInstanceOverrides.has(d.key);
    const eff = hasOv ? (mockInstanceOverrides.get(d.key) ?? "") : d.default;
    return {
      ...d,
      value: d.secret ? "" : eff,
      source: hasOv ? "override" : "default",
      secret_set: d.secret ? eff !== "" : false,
      restart_required: hasOv && !d.hot_reloadable && !d.bootstrap_only,
      drifted: false,
    };
  });
}

function mockInstanceSnapshot(): S["InstanceSettingsSnapshot"] {
  const settings = mockInstanceEntries();
  return {
    settings,
    env_sync: { status: "synced", path: "/etc/herald/herald.env" },
    restart_required: settings.some((s) => s.restart_required),
  };
}
