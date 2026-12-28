import type { ProjectStore } from "./data.ts";
import type { S } from "./shared.ts";
import { settle } from "./data.ts";
import { HttpError, keyOfEvent, send, sigOfEvent, storeFor } from "./shared.ts";
import type { IncomingMessage, ServerResponse } from "node:http";

/** GET /v1/events/stream: SSE tail over the in-memory log, mirroring the
 *  Go handler — live-only without `after`, oldest first, `: heartbeat`
 *  comments, and a 400 invalid_cursor for a resume id this project lacks. */
export function streamEvents(req: IncomingMessage, res: ServerResponse, url: URL) {
  let s: ProjectStore;
  try {
    s = storeFor(req);
  } catch (e) {
    if (e instanceof HttpError) send(res, e.status, { error: { code: e.code, message: e.message } });
    else send(res, 500, { error: { code: "mock_error", message: "Mock failed" } });
    return;
  }
  const collectAll = (): S["Event"][] => {
    for (const e of s.emails) settle(s, e);
    const all = [...s.events.values()].flat();
    all.sort((a, b) => a.created_at.localeCompare(b.created_at) || a.id.localeCompare(b.id));
    return all;
  };
  const subject = url.searchParams.get("subject_id") ?? "";
  const type = url.searchParams.get("type") ?? "";
  const catalog = ["email.scheduled","email.queued","email.attempted","email.suppression_checked","email.sent","email.delayed","email.delivered","email.bounced","email.complained","email.failed","email.suppressed","email.test","email.canceled","inbound.received","inbound.stored","inbound.duplicate","inbound.failed","inbound.routed","inbound.route_failed","domain.verified","domain.failed","domain.degraded","webhook.test","webhook.endpoint_disabled","contact.created","contact.updated","contact.deleted","contact.subscribed","contact.unsubscribed","broadcast.started","broadcast.completed","broadcast.paused","settings.campaigns_changed","email.opened","email.clicked","email.replied","member.invited","member.invite_revoked","member.joined","member.role_changed","member.removed","voice.queued","voice.scheduled","voice.dialing","voice.ringing","voice.in_progress","voice.completed","voice.busy","voice.no_answer","voice.failed","voice.suppressed","voice.canceled","voice.inbound","voice.test","voice_sender.created","voice_sender.updated","voice_sender.deleted","verification.created","verification.verified","verification.failed","verification.expired","verification.canceled"];
  const reserved = ["email", "inbound", "domain", "webhook", "contact", "broadcast", "member"];
  const validType = type === "" || type.endsWith(".*") ? type === "" || !type.slice(0, -2).includes(".") : catalog.includes(type) || (type.includes(".") && !reserved.includes(type.split(".")[0] ?? ""));
  if (!validType) {
    send(res, 400, { error: { code: "invalid_filter", message: "That event type is not in the catalog." } });
    return;
  }
  const matches = (e: S["Event"]) =>
    (subject === "" || e.subject_id === subject) && (type === "" || (type.endsWith(".*") ? e.type.startsWith(type.slice(0, -1)) : e.type === type));
  // Mock events are regenerated (new ids) as an email settles, and parallel
  // tests send mail whose settle events carry future timestamps, so a
  // created_at cursor would skip frames. Diff stable signatures instead:
  // subject + type + created_at survives regeneration.
  const initial = collectAll();
  const seen = new Set<string>();
  const after = url.searchParams.get("after") ?? "";
  if (after) {
    const found = initial.find((e) => e.id === after);
    if (!found) {
      send(res, 400, { error: { code: "invalid_cursor", message: "That cursor is unknown or belongs to another project." } });
      return;
    }
    const upto = keyOfEvent(found);
    for (const e of initial) if (keyOfEvent(e) <= upto) seen.add(sigOfEvent(e));
  } else {
    for (const e of initial) seen.add(sigOfEvent(e));
  }
  res.statusCode = 200;
  res.setHeader("content-type", "text/event-stream");
  res.setHeader("cache-control", "no-cache");
  res.setHeader("connection", "keep-alive");
  res.setHeader("x-request-id", `req_mock_${Math.random().toString(36).slice(2, 10)}`);
  res.write(": connected\n\n");
  let lastWrite = Date.now();
  const tick = () => {
    for (const e of collectAll()) {
      if (seen.has(sigOfEvent(e))) continue;
      seen.add(sigOfEvent(e));
      if (!matches(e)) continue;
      try {
        res.write(`id: ${e.id}\nevent: ${e.type}\ndata: ${JSON.stringify(e)}\n\n`);
      } catch {
        clearInterval(timer);
        return;
      }
      lastWrite = Date.now();
    }
    if (Date.now() - lastWrite >= 15_000) {
      try {
        res.write(": heartbeat\n\n");
      } catch {
        clearInterval(timer);
        return;
      }
      lastWrite = Date.now();
    }
  };
  const timer = setInterval(tick, 250);
  // res close, not req close: the request side completes as soon as its
  // (empty) body is read, which would kill the tick under load.
  res.on("close", () => clearInterval(timer));
}
