import type { Route } from "../shared.ts";
import { projectRecord, stores } from "../data.ts";
import { HttpError, assertProjectAdmin, field, isObj, readJson, requireCurrentProjectAdmin, storeFor, validRate, webhookURL } from "../shared.ts";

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
  ["GET", /^\/v1\/settings\/tracking$/, (_m, req) => [200, storeFor(req).tracking]],
  ["PATCH", /^\/v1\/settings\/tracking$/, async (_m, req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    if (!isObj(body)) throw new HttpError(400, "invalid_json", "The request body is not valid JSON.");
    const next = { ...s.tracking };
    const hasEnabled = "tracking_enabled" in body;
    const hasDomain = "tracking_domain" in body;
    if (!hasEnabled && !hasDomain) throw new HttpError(400, "invalid_request", "Send tracking_enabled and/or tracking_domain.");
    if (hasEnabled) {
      const v = field(body, "tracking_enabled");
      if (typeof v !== "boolean") throw new HttpError(400, "invalid_request", "tracking_enabled must be a boolean.");
      next.tracking_enabled = v;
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
    const emails = isObj(body) ? field(body, "alert_emails") : undefined;
    const webhook = isObj(body) ? field(body, "alert_webhook_url") : undefined;
    if (bounce === undefined && complaint === undefined && emails === undefined && webhook === undefined) throw new HttpError(400, "invalid_request", "bounce_rate, complaint_rate, alert_emails and/or alert_webhook_url are required.");
    if (!validRate(bounce) || !validRate(complaint)) throw new HttpError(400, "invalid_request", "Alert rates must be greater than 0 and at most 1.");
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
];
