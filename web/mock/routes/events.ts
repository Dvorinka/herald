import type { Route } from "../shared.ts";
import { settle } from "../data.ts";
import { HttpError, find, page, storeFor } from "../shared.ts";

export const routes: Route[] = [
  ["GET", /^\/v1\/events$/, (_m, req, url) => {
    const s = storeFor(req);
    const subject = url.searchParams.get("subject_id") ?? "";
    const type = url.searchParams.get("type") ?? "";
    const catalog = ["email.scheduled","email.queued","email.attempted","email.suppression_checked","email.sent","email.delayed","email.delivered","email.bounced","email.complained","email.failed","email.suppressed","email.test","email.canceled","inbound.received","inbound.stored","inbound.duplicate","inbound.failed","inbound.routed","inbound.route_failed","domain.verified","domain.failed","domain.degraded","webhook.test","webhook.endpoint_disabled","contact.created","contact.updated","contact.deleted","contact.subscribed","contact.unsubscribed","broadcast.started","broadcast.completed","broadcast.paused","settings.campaigns_changed","email.opened","email.clicked","email.replied","member.invited","member.invite_revoked","member.joined","member.role_changed","member.removed","voice.queued","voice.scheduled","voice.dialing","voice.ringing","voice.in_progress","voice.completed","voice.busy","voice.no_answer","voice.failed","voice.suppressed","voice.canceled","voice.inbound","voice.test","voice_sender.created","voice_sender.updated","voice_sender.deleted","verification.created","verification.verified","verification.failed","verification.expired","verification.canceled"];
    const reserved = ["email", "inbound", "domain", "webhook", "contact", "broadcast", "member"];
    const validType = type === "" || type.endsWith(".*") ? type === "" || !type.slice(0, -2).includes(".") : catalog.includes(type) || (type.includes(".") && !reserved.includes(type.split(".")[0] ?? ""));
    if (!validType) throw new HttpError(400, "invalid_filter", "That event type is not in the catalog.");
    const matchType = (t: string) => type === "" || (type.endsWith(".*") ? t.startsWith(type.slice(0, -1)) : t === type);
    if (subject) {
      const email = s.emails.find((e) => e.id === subject);
      if (email) settle(s, email);
      return [200, page((s.events.get(subject) ?? []).filter((e) => matchType(e.type)), url)];
    }
    for (const e of s.emails) settle(s, e);
    const all = [...s.events.values()].flat().filter((e) => matchType(e.type));
    all.sort((a, b) => b.created_at.localeCompare(a.created_at) || b.id.localeCompare(a.id));
    return [200, page(all, url)];
  }],
  ["GET", /^\/v1\/audit-log\/verify$/, (_m, req) => [200, { ok: true, checked_records: storeFor(req).auditLog.length }]],
  ["GET", /^\/v1\/audit-log$/, (_m, req, url) => {
    const s = storeFor(req);
    const type = url.searchParams.get("type") ?? "";
    const actorType = url.searchParams.get("actor_type") ?? "";
    const actorId = url.searchParams.get("actor_id") ?? "";
    const from = url.searchParams.get("from") ?? "";
    const to = url.searchParams.get("to") ?? "";
    const catalog = ["apikey.created","apikey.revoked","member.invited","member.invite_revoked","member.joined","member.role_changed","member.removed","project.created","project.updated","domain.created","domain.updated","domain.deleted","domain.provider_changed","inbound_source.created","inbound_source.updated","inbound_source.deleted","inbound_source.token_rotated","webhook_endpoint.created","webhook_endpoint.updated","webhook_endpoint.deleted","webhook_endpoint.secret_rotated","provider.created","provider.updated","provider.deleted","settings.retention_changed","settings.tracking_changed","settings.rate_limits_changed","settings.alert_thresholds_changed"];
    const namespaces = [...new Set(catalog.map((t) => t.split(".")[0]))];
    const validType = type === "" || (type.endsWith(".*") ? namespaces.includes(type.slice(0, -2)) : catalog.includes(type));
    if (!validType || (actorType !== "" && actorType !== "user" && actorType !== "api_key") || (from && Number.isNaN(Date.parse(from))) || (to && Number.isNaN(Date.parse(to))) || (from && to && from > to)) {
      throw new HttpError(400, "invalid_filter", "That audit filter is not valid.");
    }
    const matchType = (t: string) => type === "" || (type.endsWith(".*") ? t.startsWith(type.slice(0, -1)) : t === type);
    const rows = s.auditLog.filter((e) =>
      matchType(e.type) &&
      (actorType === "" || (actorType === "user" ? !!e.actor_user_id : !!e.actor_api_key_id)) &&
      (actorId === "" || e.actor_user_id === actorId || e.actor_api_key_id === actorId) &&
      (!from || e.created_at >= from) &&
      (!to || e.created_at <= to));
    rows.sort((a, b) => b.created_at.localeCompare(a.created_at) || b.id.localeCompare(a.id));
    return [200, page(rows, url)];
  }],
  ["GET", /^\/v1\/events\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, find([...s.events.values()].flat(), id, "event")];
  }],
  ["GET", /^\/v1\/events\/([\w-]+)\/deliveries$/, ([, id = ""], req, url) => {
    const s = storeFor(req);
    find([...s.events.values()].flat(), id, "event");
    return [200, page(s.deliveries.filter((d) => d.event_id === id), url)];
  }],
];
