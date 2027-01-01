import type { Route, S } from "../shared.ts";
import { addEmail, settle, simulateSandboxEmail } from "../data.ts";
import { HttpError, applyTemplate, canonicalSend, createdBound, domainFilter, domainOf, field, find, isObj, isSandboxOutcome, mailboxFilter, mailboxOf, parseSend, readJson, page, storeFor } from "../shared.ts";

export const routes: Route[] = [
  ["GET", /^\/v1\/emails$/, (_m, req, url) => {
    const s = storeFor(req);
    const status = url.searchParams.get("status");
    const q = (url.searchParams.get("q") ?? "").toLowerCase();
    const rawTag = url.searchParams.get("tag");
    const sep = rawTag?.indexOf("=") ?? -1;
    if (rawTag !== null && (sep <= 0 || sep === rawTag.length - 1)) throw new HttpError(400, "invalid_filter", "tag must be an exact key=value pair.");
    const tag: readonly [string, string] | null = rawTag === null ? null : [rawTag.slice(0, sep), rawTag.slice(sep + 1)];
    const toFilter = url.searchParams.get("to");
    if (toFilter !== null && !/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(toFilter)) throw new HttpError(400, "invalid_filter", "to must be one valid email address.");
    const fromFilter = mailboxFilter(url, "from");
    const domain = domainFilter(url);
    const provider = url.searchParams.get("provider");
    if (provider !== null && (provider.trim() === "" || /\s/.test(provider) || provider.length > 100)) throw new HttpError(400, "invalid_filter", "provider must be one provider name like ses.");
    const apiKeyId = url.searchParams.get("api_key_id");
    if (apiKeyId !== null && (apiKeyId.trim() === "" || /\s/.test(apiKeyId) || apiKeyId.length > 100)) throw new HttpError(400, "invalid_filter", "api_key_id must be one API key id like ak_...");
    const subjectQ = (url.searchParams.get("subject") ?? "").toLowerCase();
    const idFilter = url.searchParams.get("id");
    const after = createdBound(url, "after");
    const before = createdBound(url, "before");
    const modeParam = url.searchParams.get("mode");
    if (modeParam !== null && modeParam !== "live" && modeParam !== "test") throw new HttpError(400, "invalid_filter", "mode must be live or test.");
    const mode = modeParam ?? "live";
    const matched = s.emails
      .map((e) => settle(s, e))
      .filter((e) => e.mode === mode)
      .filter((e) => !tag || e.tags[tag[0]] === tag[1])
      .filter((e) => !toFilter || e.to.some((address) => address.toLowerCase() === toFilter.toLowerCase()))
      .filter((e) => !fromFilter || mailboxOf(e.from) === fromFilter)
      .filter((e) => !domain || domainOf(e.from) === domain)
      .filter((e) => !provider || (e.provider ?? "").toLowerCase() === provider.toLowerCase())
      .filter((e) => !apiKeyId || e.api_key_id === apiKeyId)
      .filter((e) => !subjectQ || e.subject.toLowerCase().includes(subjectQ))
      .filter((e) => !idFilter || e.id === idFilter)
      .filter((e) => {
        const created = new Date(e.created_at).getTime();
        return (after === null || created >= after) && (before === null || created < before);
      })
      .filter((e) => {
        if (!q) return true;
        const extra = s.extraRecipients.get(e.id);
        const mid = url.searchParams.get("q")?.trim();
        if (mid && e.message_id && (e.message_id === mid || e.message_id === `<${mid}>`)) return true;
        return [e.id, e.from, e.subject, e.provider_message_id ?? "", ...e.to, ...(extra?.cc ?? []), ...(extra?.bcc ?? []), ...Object.values(e.tags)].some((x) => x.toLowerCase().includes(q));
      })
    const statusCounts: Record<string, number> = {};
    for (const e of matched) statusCounts[e.status] = Math.min((statusCounts[e.status] ?? 0) + 1, 10001);
    const list = matched
      .filter((e) => !status || e.status === status)
      .map(({ id, status: st, mode: m, from, to, subject, tags, created_at, last_event_at, provider: handedTo, attempts, sent_at }): S["EmailSummary"] => ({ id, status: st, mode: m, from, to, subject, tags, created_at, last_event_at, provider: handedTo, attempts, sent_at }));
    return [200, { ...page(list, url), status_counts: statusCounts }];
  }],
  ["POST", /^\/v1\/sandbox\/simulate$/, async (_m, req) => {
    const s = storeFor(req);
    const raw = await readJson(req);
    if (!isObj(raw)) throw new HttpError(400, "invalid_json", "The request body is not valid simulator JSON.");
    const outcome = field(raw, "outcome");
    if (!isSandboxOutcome(outcome)) {
      throw new HttpError(400, "invalid_request", "outcome must be delivered, delayed, bounced, complained, failed or suppressed.");
    }
    const rawFrom = field(raw, "from");
    if (rawFrom !== undefined && typeof rawFrom !== "string") throw new HttpError(400, "invalid_sender", "from must be a valid RFC 5322 address.");
    const rawTo = field(raw, "to");
    if (rawTo !== undefined && (!Array.isArray(rawTo) || rawTo.some((x) => typeof x !== "string"))) throw new HttpError(400, "invalid_recipient", "to must be a list of email addresses.");
    const rawSubject = field(raw, "subject");
    if (rawSubject !== undefined && (typeof rawSubject !== "string" || /[\r\n]/.test(rawSubject))) throw new HttpError(400, "invalid_subject", "subject must be one line of at most 998 characters.");
    const rawHtml = field(raw, "html");
    const rawText = field(raw, "text");
    if (rawHtml !== undefined && rawHtml !== null && typeof rawHtml !== "string") throw new HttpError(400, "invalid_request", "html must be a string.");
    if (rawText !== undefined && rawText !== null && typeof rawText !== "string") throw new HttpError(400, "invalid_request", "text must be a string.");
    const body: S["SimulateSandboxEmailRequest"] = {
      outcome,
      ...(typeof rawFrom === "string" && rawFrom.trim() ? { from: rawFrom.trim() } : {}),
      ...(Array.isArray(rawTo) && rawTo.length > 0 ? { to: rawTo.map(String) } : {}),
      ...(typeof rawSubject === "string" && rawSubject.trim() ? { subject: rawSubject.trim() } : {}),
      ...(typeof rawHtml === "string" ? { html: rawHtml } : {}),
      ...(typeof rawText === "string" ? { text: rawText } : {}),
    };
    const { email, events } = simulateSandboxEmail(s, body);
    return [201, {
      id: email.id,
      status: email.status,
      mode: "test",
      outcome: body.outcome,
      events: events.map((ev) => ({ type: ev.type, detail: ev.detail ?? "", created_at: ev.created_at })),
    } satisfies S["SimulateSandboxEmailResponse"]];
  }],
  ["POST", /^\/v1\/emails$/, async (_m, req) => {
    const s = storeFor(req);
    const body = parseSend(await readJson(req));
    const fingerprint = canonicalSend(body);
    const key = req.headers["idempotency-key"];
    if (typeof key === "string" && key.length > 255) throw new HttpError(400, "invalid_idempotency_key", "Idempotency-Key may be at most 255 characters.");
    const auth = req.headers["authorization"];
    const mode: S["Mode"] = typeof auth === "string" && auth.startsWith("Bearer hk_test_") ? "test" : "live";
    const prior = typeof key === "string" && key !== "" ? s.idempotency.get(key) : undefined;
    if (prior && prior.expiresAt > Date.now()) {
      if (prior.body !== fingerprint) throw new HttpError(409, "idempotency_conflict", "That Idempotency-Key was already used with a different payload.");
      const email = s.emails.find((e) => e.id === prior.response.id);
      const status = email ? settle(s, email).status : prior.response.status;
      return [200, { ...prior.response, status, mode: email?.mode ?? prior.response.mode } satisfies S["SendEmailResponse"]];
    }
    if (prior && typeof key === "string") s.idempotency.delete(key);
    if (body.message_id && s.emails.some((e) => e.message_id === body.message_id)) {
      throw new HttpError(409, "message_id_exists", "This Message-ID is already in use.");
    }
    if (body.template_id) applyTemplate(s, body);
    const e = addEmail(s, body, mode);
    const out: S["SendEmailResponse"] = { id: e.id, status: e.status, mode: e.mode, message_id: e.message_id };
    if (typeof key === "string" && key !== "") s.idempotency.set(key, { body: fingerprint, response: out, expiresAt: Date.now() + 24 * 60 * 60 * 1000 });
    return [202, out];
  }],
  ["POST", /^\/v1\/emails\/clear-sandbox$/, (_m, req) => {
    const s = storeFor(req);
    const cleared = new Set(s.emails.filter((e) => e.mode === "test").map((e) => e.id));
    s.emails = s.emails.filter((e) => e.mode !== "test");
    for (const id of cleared) {
      s.extraRecipients.delete(id);
      s.outcomes.delete(id);
    }
    for (const [key, prior] of s.idempotency) {
      if (cleared.has(prior.response.id)) s.idempotency.delete(key);
    }
    // Event rows stay: the audit log is kept, like the real store.
    return [200, { deleted: cleared.size }];
  }],
  ["POST", /^\/v1\/emails\/([\w-]+)\/resend$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const src = settle(s, find(s.emails, id, "email"));
    const swept = src.body_present === false || (!src.html && !src.text);
    if (swept) throw new HttpError(409, "email_body_swept", "That email's bodies were removed by the retention policy; there is nothing to resend.");
    const auth = req.headers["authorization"];
    const mode: S["Mode"] = typeof auth === "string" && auth.startsWith("Bearer hk_test_") ? "test" : "live";
    const extra = s.extraRecipients.get(src.id);
    const headers: Record<string, string> = {};
    for (const hd of src.headers ?? []) headers[hd.name] = hd.value;
    const e = addEmail(s, {
      from: src.from, to: src.to, cc: extra?.cc ?? [], bcc: extra?.bcc ?? [],
      subject: src.subject, html: src.html ?? undefined, text: src.text ?? undefined,
      reply_to: src.reply_to ?? undefined, headers, tags: src.tags ?? {}, topic_id: src.topic_id ?? undefined,
    }, mode);
    // Attachment bytes are not mirrored into mock rows on sends; carry the
    // metadata over so the copy lists the same files.
    e.attachments = (src.attachments ?? []).map((a, i) => ({ index: i, filename: a.filename, content_type: a.content_type, size_bytes: a.size_bytes }));
    return [202, { id: e.id, status: e.status, mode: e.mode } satisfies S["SendEmailResponse"]];
  }],
  ["POST", /^\/v1\/emails\/([\w-]+)\/cancel$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const e = settle(s, find(s.emails, id, "email"));
    if (e.status !== "scheduled") throw new HttpError(409, "email_not_cancellable", "Only a scheduled email can be canceled.");
    e.status = "canceled";
    const now = new Date().toISOString();
    const evs = s.events.get(e.id) ?? [];
    evs.push({ id: `ev_${Math.random().toString(36).slice(2, 14)}`, type: "email.canceled", subject_type: "email", subject_id: e.id, created_at: now, detail: "Canceled by the API before its scheduled time", response: null, actor_api_key_id: e.api_key_id ?? null, actor_api_key_name: e.api_key_name ?? null, actor_user_id: null, actor_user_name: null });
    s.events.set(e.id, evs);
    e.last_event_at = now;
    return [200, { id: e.id, status: e.status, mode: e.mode } satisfies S["SendEmailResponse"]];
  }],
  ["GET", /^\/v1\/emails\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, settle(s, find(s.emails, id, "email"))];
  }],
  ["GET", /^\/v1\/emails\/([\w-]+)\/attachments\/(\d+)$/, ([, id = "", index = "0"], req) => {
    const s = storeFor(req);
    const e = settle(s, find(s.emails, id, "email"));
    const a = (e.attachments ?? [])[Number(index)];
    if (!a) throw new HttpError(404, "not_found", "There is no attachment at that index on this email.");
    return [200, `%PDF-mock-attachment-${a.filename}\n`, a.content_type];
  }],
];
