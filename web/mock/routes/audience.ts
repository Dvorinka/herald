import type { Route, S } from "../shared.ts";
import { insights, preflight } from "../campaigns.ts";
import { addEmail, broadcastOut, fanOut, iso, newId, segmentMatches, segmentOut, settle } from "../data.ts";
import { HttpError, field, find, isObj, mailbox, namedField, page, readJson, segmentDefinition, storeFor, triggerFilter, validAppEventName } from "../shared.ts";

export const routes: Route[] = [
  ["GET", /^\/v1\/topics$/, (_m, req) => {
    const list = storeFor(req).topics.toSorted((a, b) => a.name.localeCompare(b.name) || a.id.localeCompare(b.id));
    return [200, { data: list }];
  }],
  ["POST", /^\/v1\/topics$/, async (_m, req) => {
    const s = storeFor(req);
    const name = namedField(await readJson(req), "name");
    if (s.topics.some((t) => t.name === name)) throw new HttpError(409, "topic_exists", "A topic with that name already exists in this project.");
    const t: S["Topic"] = { id: newId("top_"), name, created_at: iso(Date.now()) };
    s.topics.push(t);
    return [201, t];
  }],
  ["GET", /^\/v1\/topics\/([\w-]+)$/, ([, id = ""], req) => [200, find(storeFor(req).topics, id, "topic")]],
  ["PATCH", /^\/v1\/topics\/([\w-]+)$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const t = find(s.topics, id, "topic");
    const name = namedField(await readJson(req), "name");
    if (s.topics.some((x) => x.id !== id && x.name === name)) throw new HttpError(409, "topic_exists", "A topic with that name already exists in this project.");
    t.name = name;
    return [200, t];
  }],
  ["DELETE", /^\/v1\/topics\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.topics, id, "topic");
    s.topics = s.topics.filter((t) => t.id !== id);
    s.subscriptions = s.subscriptions.filter((x) => x.topic_id !== id);
    return [204, "", "text/plain"];
  }],
  ["GET", /^\/v1\/segments$/, (_m, req) => {
    const s = storeFor(req);
    return [200, { data: s.segments.map((seg) => segmentOut(s, seg)) }];
  }],
  ["POST", /^\/v1\/segments\/preview$/, async (_m, req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    const def = segmentDefinition(isObj(body) ? field(body, "definition") : undefined);
    const rawLimit = isObj(body) ? field(body, "limit") : undefined;
    const limit = typeof rawLimit === "number" && rawLimit > 0 ? Math.min(200, rawLimit) : 50;
    const matched = segmentMatches(s, def);
    return [200, { count: matched.length, contacts: matched.slice(0, limit) } satisfies S["SegmentPreview"]];
  }],
  ["POST", /^\/v1\/segments$/, async (_m, req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    const name = namedField(body, "name");
    const definition = segmentDefinition(isObj(body) ? field(body, "definition") : undefined);
    if (s.segments.some((x) => x.name === name)) throw new HttpError(409, "segment_exists", "A segment with that name already exists in this project.");
    const seg: S["Segment"] = { id: newId("sg_"), name, definition, contact_count: 0, created_at: iso(Date.now()), updated_at: iso(Date.now()) };
    s.segments.unshift(seg);
    return [201, segmentOut(s, seg)];
  }],
  ["GET", /^\/v1\/segments\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, segmentOut(s, find(s.segments, id, "segment"))];
  }],
  ["PATCH", /^\/v1\/segments\/([\w-]+)$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const seg = find(s.segments, id, "segment");
    const body = await readJson(req);
    const bodyObj = isObj(body) ? body : null;
    const hasName = bodyObj !== null && field(bodyObj, "name") !== undefined;
    const hasDef = bodyObj !== null && field(bodyObj, "definition") !== undefined;
    if (!hasName && !hasDef) throw new HttpError(400, "invalid_request", "Give name and/or definition to update.");
    const name = hasName ? namedField(body, "name") : undefined;
    const definition = hasDef && bodyObj ? segmentDefinition(field(bodyObj, "definition")) : undefined;
    if (name !== undefined && s.segments.some((x) => x.id !== id && x.name === name)) {
      throw new HttpError(409, "segment_exists", "A segment with that name already exists in this project.");
    }
    if (name !== undefined) seg.name = name;
    if (definition !== undefined) seg.definition = definition;
    seg.updated_at = iso(Date.now());
    return [200, segmentOut(s, seg)];
  }],
  ["DELETE", /^\/v1\/segments\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.segments, id, "segment");
    s.segments = s.segments.filter((x) => x.id !== id);
    return [204, "", "text/plain"];
  }],
  ["GET", /^\/v1\/segments\/([\w-]+)\/contacts$/, ([, id = ""], req, url) => {
    const s = storeFor(req);
    const seg = find(s.segments, id, "segment");
    return [200, page(segmentMatches(s, seg.definition), url)];
  }],
  ["GET", /^\/v1\/broadcasts$/, (_m, req) => {
    const s = storeFor(req);
    return [200, { data: s.broadcasts.map((b) => broadcastOut(s, b)) }];
  }],
  ["POST", /^\/v1\/broadcasts$/, async (_m, req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    const name = namedField(body, "name");
    const segmentId = isObj(body) ? field(body, "segment_id") : undefined;
    const topicId = isObj(body) ? field(body, "topic_id") : undefined;
    if ((segmentId === undefined || segmentId === null) && (topicId === undefined || topicId === null)) {
      throw new HttpError(400, "invalid_request", "Give a segment_id and/or topic_id audience.");
    }
    const templateId = isObj(body) ? field(body, "template_id") : undefined;
    if (typeof templateId !== "string" || !s.templates.some((t) => t.id === templateId)) {
      throw new HttpError(400, "invalid_request", "template_id does not exist in this project.");
    }
    if (segmentId != null && (typeof segmentId !== "string" || !s.segments.some((x) => x.id === segmentId))) {
      throw new HttpError(400, "invalid_request", "segment_id does not exist in this project.");
    }
    if (topicId != null && (typeof topicId !== "string" || !s.topics.some((x) => x.id === topicId))) {
      throw new HttpError(400, "invalid_request", "topic_id does not exist in this project.");
    }
    const from = mailbox(isObj(body) ? field(body, "from") : undefined);
    if (!from) throw new HttpError(400, "invalid_request", "from must be a valid email address.");
    const dom = s.domains.find((d) => d.name === (from.split("@")[1] ?? ""));
    if (!dom || dom.status !== "verified" || !dom.sending) {
      throw new HttpError(422, "domain_not_verified", "The from domain must be a verified, sending-enabled domain in this project.");
    }
    const rawScheduled = isObj(body) ? field(body, "scheduled_at") : undefined;
    let scheduledAt: string | null = null;
    if (rawScheduled !== undefined && rawScheduled !== null) {
      if (typeof rawScheduled !== "string" || !Number.isFinite(Date.parse(rawScheduled))) {
        throw new HttpError(400, "invalid_request", "scheduled_at must be a valid date-time.");
      }
      scheduledAt = new Date(rawScheduled).toISOString();
    }
    // Spike guardrail, mirroring internal/api/broadcasts.go: warn when the
    // segment now matches more than twice the largest previous audience.
    let warning: string | null = null;
    if (typeof segmentId === "string") {
      const seg = s.segments.find((x) => x.id === segmentId);
      if (seg) {
        const prev = Math.max(0, ...s.broadcasts.filter((x) => x.segment_id === segmentId).map((x) => broadcastOut(s, x).recipient_count));
        const count = segmentMatches(s, seg.definition).length;
        if (prev > 0 && count > 2 * prev) {
          warning = `Segment audience grew sharply: ${prev} recipients on the largest previous broadcast, ${count} contacts match now.`;
        }
      }
    }
    const utm = isObj(body) ? field(body, "utm") : undefined;
    const pace = isObj(body) ? field(body, "throttle_per_hour") : undefined;
    const b: S["Broadcast"] = {
      id: newId("bc_"),
      utm: isObj(utm) ? utm : null,
      throttle_per_hour: typeof pace === "number" ? pace : null,
      name,
      template_id: templateId,
      from,
      segment_id: typeof segmentId === "string" ? segmentId : null,
      topic_id: typeof topicId === "string" ? topicId : null,
      status: scheduledAt !== null && Date.parse(scheduledAt) > Date.now() ? "scheduled" : "draft",
      warning,
      scheduled_at: scheduledAt,
      recipient_count: 0,
      suppressed_count: 0,
      failed_count: 0,
      pending_count: 0,
      sent_count: 0,
      delivered_count: 0,
      bounced_count: 0,
      complained_count: 0,
      unsubscribed_count: 0,
      opened_count: 0,
      clicked_count: 0,
      created_at: iso(Date.now()),
      updated_at: iso(Date.now()),
    };
    s.broadcasts.unshift(b);
    return [201, broadcastOut(s, b)];
  }],
  ["GET", /^\/v1\/broadcasts\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, broadcastOut(s, find(s.broadcasts, id, "broadcast"))];
  }],
  ["PATCH", /^\/v1\/broadcasts\/([\w-]+)$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const b = find(s.broadcasts, id, "broadcast");
    const body = await readJson(req);
    if (!isObj(body) || Object.keys(body).length === 0) throw new HttpError(400, "invalid_request", "Give at least one broadcast field to change.");
    if (b.status !== "draft" && b.status !== "scheduled") throw new HttpError(409, "broadcast_state_conflict", "Only a draft or scheduled broadcast can be changed.");
    const next = { ...b, ...body, id: b.id };
    if (!next.segment_id && !next.topic_id) throw new HttpError(400, "invalid_request", "A broadcast needs a segment_id and/or topic_id audience.");
    Object.assign(b, next, { status: next.scheduled_at ? "scheduled" : "draft", updated_at: iso(Date.now()) });
    return [200, broadcastOut(s, b)];
  }],
  ["GET", /^\/v1\/broadcasts\/([\w-]+)\/preflight$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, preflight(s, find(s.broadcasts, id, "broadcast"))];
  }],
  ["GET", /^\/v1\/broadcasts\/([\w-]+)\/insights$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, insights(s, find(s.broadcasts, id, "broadcast"))];
  }],
  ["POST", /^\/v1\/broadcasts\/([\w-]+)\/test$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const b = find(s.broadcasts, id, "broadcast");
    const body = await readJson(req);
    const raw = isObj(body) ? field(body, "to") : undefined;
    const to = Array.isArray(raw) ? raw.map((x) => mailbox(x)) : [];
    if (to.length < 1 || to.length > 5) throw new HttpError(400, "invalid_request", "to must contain between 1 and 5 addresses.");
    if (to.some((x) => !x)) throw new HttpError(400, "invalid_request", "to must contain valid email addresses.");
    const sample = preflight(s, b).sample;
    const data = to.map((addr) => {
      const e = addEmail(s, { from: b.from, to: [addr ?? ""], subject: `[Test] ${sample?.subject ?? b.name}`, html: sample?.html ?? undefined, text: sample?.text ?? undefined, tags: { broadcast_test: b.id } });
      return { to: addr, email_id: e.id, status: "queued" };
    });
    return [202, { data }];
  }],
  ...(["start", "pause", "resume", "cancel"] as const).map(
    (action): Route => [
      "POST",
      new RegExp(`^\\/v1\\/broadcasts\\/([\\w-]+)\\/${action}$`),
      ([, id = ""], req) => {
        const s = storeFor(req);
        const b = find(s.broadcasts, id, "broadcast");
        const to: S["BroadcastStatus"] | undefined =
          action === "start"
            ? b.status === "draft" || b.status === "scheduled"
              ? "sending"
              : undefined
            : action === "pause"
              ? b.status === "sending"
                ? "paused"
                : undefined
              : action === "resume"
                ? b.status === "paused"
                  ? "sending"
                  : undefined
                : ["draft", "scheduled", "sending", "paused"].includes(b.status)
                  ? "canceled"
                  : undefined;
        if (!to) throw new HttpError(409, "broadcast_state_conflict", "That action does not fit the broadcast's current status.");
        b.status = to;
        b.updated_at = iso(Date.now());
        if (action === "start") fanOut(s, b);
        return [200, broadcastOut(s, b)];
      },
    ],
  ),
  ["GET", /^\/v1\/triggers$/, (_m, req) => [200, { data: storeFor(req).triggers }]],
  ["POST", /^\/v1\/triggers$/, async (_m, req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    const filter = triggerFilter(isObj(body) ? field(body, "filter") : undefined);
    const name = namedField(body, "name");
    const eventName = isObj(body) ? field(body, "event_name") : undefined;
    if (typeof eventName !== "string" || !validAppEventName(eventName)) {
      throw new HttpError(400, "invalid_request", "event_name must be a dotted lowercase event name like user.signed_up without a reserved system prefix.");
    }
    const templateId = isObj(body) ? field(body, "template_id") : undefined;
    if (typeof templateId !== "string" || !s.templates.some((t) => t.id === templateId)) {
      throw new HttpError(400, "invalid_request", "template_id does not exist in this project.");
    }
    const from = mailbox(isObj(body) ? field(body, "from") : undefined);
    if (!from) throw new HttpError(400, "invalid_request", "from must be a valid email address.");
    const topicId = isObj(body) ? field(body, "topic_id") : undefined;
    if (topicId !== undefined && topicId !== null && (typeof topicId !== "string" || !s.topics.some((t) => t.id === topicId))) {
      throw new HttpError(400, "invalid_request", "topic_id does not exist in this project.");
    }
    const delay = isObj(body) ? field(body, "delay_seconds") : undefined;
    if (delay !== undefined && (typeof delay !== "number" || !Number.isInteger(delay) || delay < 0 || delay > 2_592_000)) {
      throw new HttpError(400, "invalid_request", "delay_seconds must be between 0 and 2592000.");
    }
    if (s.triggers.some((t) => t.name === name)) throw new HttpError(409, "trigger_exists", "A trigger with that name already exists in this project.");
    const enabledRaw = isObj(body) ? field(body, "enabled") : undefined;
    // SAFETY: the generated filter type is Record<string, never> for a free-form object; triggerFilter just validated a plain object.
    const trg: S["Trigger"] = {
      id: newId("trg_"),
      name,
      event_name: eventName,
      filter: filter as S["Trigger"]["filter"],
      template_id: templateId,
      from,
      topic_id: typeof topicId === "string" ? topicId : null,
      delay_seconds: typeof delay === "number" ? delay : 0,
      enabled: typeof enabledRaw === "boolean" ? enabledRaw : true,
      created_at: iso(Date.now()),
      updated_at: iso(Date.now()),
    };
    s.triggers.unshift(trg);
    return [201, trg];
  }],
  ["GET", /^\/v1\/triggers\/([\w-]+)$/, ([, id = ""], req) => [200, find(storeFor(req).triggers, id, "trigger")]],
  ["PATCH", /^\/v1\/triggers\/([\w-]+)$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const trg = find(s.triggers, id, "trigger");
    const body = await readJson(req);
    const templateId = isObj(body) ? field(body, "template_id") : undefined;
    if (templateId !== undefined && (typeof templateId !== "string" || !s.templates.some((t) => t.id === templateId))) {
      throw new HttpError(400, "invalid_request", "template_id does not exist in this project.");
    }
    const topicId = isObj(body) ? field(body, "topic_id") : undefined;
    if (topicId !== undefined && topicId !== null && (typeof topicId !== "string" || !s.topics.some((t) => t.id === topicId))) {
      throw new HttpError(400, "invalid_request", "topic_id does not exist in this project.");
    }
    const nameRaw = isObj(body) ? field(body, "name") : undefined;
    const name = nameRaw !== undefined ? namedField(body, "name") : undefined;
    const eventName = isObj(body) ? field(body, "event_name") : undefined;
    if (eventName !== undefined && (typeof eventName !== "string" || !validAppEventName(eventName))) {
      throw new HttpError(400, "invalid_request", "event_name must be a dotted lowercase event name like user.signed_up without a reserved system prefix.");
    }
    const filterRaw = isObj(body) ? field(body, "filter") : undefined;
    const filter = filterRaw !== undefined ? triggerFilter(filterRaw) : undefined;
    const fromRaw = isObj(body) ? field(body, "from") : undefined;
    const from = fromRaw !== undefined ? mailbox(fromRaw) : undefined;
    if (fromRaw !== undefined && !from) throw new HttpError(400, "invalid_request", "from must be a valid email address.");
    const delay = isObj(body) ? field(body, "delay_seconds") : undefined;
    if (delay !== undefined && (typeof delay !== "number" || !Number.isInteger(delay) || delay < 0 || delay > 2_592_000)) {
      throw new HttpError(400, "invalid_request", "delay_seconds must be between 0 and 2592000.");
    }
    if (name !== undefined && s.triggers.some((x) => x.id !== id && x.name === name)) {
      throw new HttpError(409, "trigger_exists", "A trigger with that name already exists in this project.");
    }
    if (name !== undefined) trg.name = name;
    if (typeof eventName === "string") trg.event_name = eventName;
    if (filter !== undefined) {
      // SAFETY: same generated free-form filter type; triggerFilter just validated a plain object.
      trg.filter = filter as S["Trigger"]["filter"];
    }
    if (typeof templateId === "string") trg.template_id = templateId;
    if (from) trg.from = from;
    if (topicId !== undefined) trg.topic_id = typeof topicId === "string" ? topicId : null;
    if (typeof delay === "number") trg.delay_seconds = delay;
    const enabledRaw = isObj(body) ? field(body, "enabled") : undefined;
    if (typeof enabledRaw === "boolean") trg.enabled = enabledRaw;
    trg.updated_at = iso(Date.now());
    return [200, trg];
  }],
  ["DELETE", /^\/v1\/triggers\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.triggers, id, "trigger");
    s.triggers = s.triggers.filter((t) => t.id !== id);
    return [204, "", "text/plain"];
  }],
  ["GET", /^\/v1\/triggers\/([\w-]+)\/firings$/, ([, id = ""], req, url) => {
    const s = storeFor(req);
    find(s.triggers, id, "trigger");
    const list = s.emails
      .filter((e) => e.tags["trigger"] === id)
      .map((e) => settle(s, e))
      .map(({ id: eid, status: st, mode, from, to, subject, tags, created_at, last_event_at }): S["EmailSummary"] => ({ id: eid, status: st, mode, from, to, subject, tags, created_at, last_event_at }));
    return [200, page(list, url)];
  }],
];
