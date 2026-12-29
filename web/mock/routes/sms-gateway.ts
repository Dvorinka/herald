import type { Route } from "../shared.ts";
import { iso, newId } from "../data.ts";
import { HttpError, field, find, isObj, mockE164, normSmsPeer, page, readJson, readText, smsInboundKeyword, storeFor } from "../shared.ts";

export const routes: Route[] = [
  ["POST", /^\/v1\/sms-gateway\/poll$/, () => [204, "", "text/plain"]],
  ["POST", /^\/v1\/sms-gateway\/heartbeat$/, async (_m, req) => {
    const s = storeFor(req);
    const v = await readJson(req);
    const auth = req.headers.authorization ?? "";
    const token = auth.replace(/^Bearer\s+/i, "");
    for (const [senderId, stored] of s.smsDeviceTokens) {
      if (stored === token) {
        const sender = s.smsSenders.find((x) => x.id === senderId);
        if (sender) {
          sender.last_seen_at = iso(Date.now());
          if (isObj(v)) {
            const batteryField = field(v, "battery_percent");
            if (typeof batteryField === "number") sender.battery_percent = batteryField;
            const signalField = field(v, "signal_dbm");
            if (typeof signalField === "number") sender.signal_dbm = signalField;
            if (typeof field(v, "app_version") === "string") sender.app_version = String(field(v, "app_version"));
          }
        }
      }
    }
    return [200, { min_interval_seconds: 30 }];
  }],
  ["POST", /^\/v1\/sms-gateway\/result$/, async (_m, req) => {
    const s = storeFor(req);
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    const m = s.smsMessages.find((x) => x.id === String(field(v, "message_id") ?? ""));
    if (!m) throw new HttpError(404, "not_found", "Unknown SMS message.");
    m.attempts += 1;
    if (field(v, "status") === "sent") {
      m.status = "sent";
      m.sent_at = iso(Date.now());
      m.provider_message_id = typeof field(v, "provider_message_id") === "string" ? String(field(v, "provider_message_id")) : m.provider_message_id;
    } else {
      m.status = "failed";
      m.last_error = typeof field(v, "error") === "string" ? String(field(v, "error")) : "The device reported a failure.";
    }
    m.updated_at = iso(Date.now());
    return [200, { ok: true }];
  }],
  ["GET", /^\/v1\/sms\/conversations$/, (_m, req, url) => {
    const s = storeFor(req);
    const senderId = url.searchParams.get("sender_id") ?? "";
    const q = (url.searchParams.get("q") ?? "").trim().toLowerCase();
    const norm = normSmsPeer;
    const byPeer = new Map<string, {
      peer_number: string; sender_id: string | null; last_direction: "outbound" | "inbound";
      last_body: string; last_status: string | null; last_action: string | null; last_at: string;
      message_count: number; outbound_count: number; inbound_count: number; suppressed: boolean;
    }>();
    const ingest = (peer: string, sid: string | null, dir: "outbound" | "inbound", body: string, status: string | null, action: string | null, at: string) => {
      if (senderId && sid !== senderId) return;
      const key = norm(peer);
      const cur = byPeer.get(key);
      const suppressed = s.suppressions.some((sup) => sup.type === "sms" && sup.address && norm(sup.address) === key);
      if (!cur) {
        byPeer.set(key, {
          peer_number: peer, sender_id: sid, last_direction: dir, last_body: body,
          last_status: status, last_action: action, last_at: at,
          message_count: 1, outbound_count: dir === "outbound" ? 1 : 0, inbound_count: dir === "inbound" ? 1 : 0,
          suppressed,
        });
        return;
      }
      cur.message_count += 1;
      if (dir === "outbound") cur.outbound_count += 1; else cur.inbound_count += 1;
      if (at >= cur.last_at) {
        cur.peer_number = peer;
        cur.sender_id = sid;
        cur.last_direction = dir;
        cur.last_body = body;
        cur.last_status = status;
        cur.last_action = action;
        cur.last_at = at;
      }
    };
    for (const m of s.smsMessages) ingest(m.to, m.sender_id, "outbound", m.body, m.status, null, m.created_at);
    for (const i of s.smsInboundMessages) ingest(i.from_number, i.sender_id, "inbound", i.body, null, i.action, i.received_at || i.created_at);
    const data = [...byPeer.values()]
      .filter((c) => !q || c.peer_number.toLowerCase().includes(q) || c.last_body.toLowerCase().includes(q))
      .toSorted((a, b) => b.last_at.localeCompare(a.last_at));
    return [200, { data }];
  }],
  ["GET", /^\/v1\/sms\/conversations\/([^/]+)$/, ([, rawPeer = ""], req) => {
    const s = storeFor(req);
    const peer = decodeURIComponent(rawPeer);
    const norm = normSmsPeer;
    const target = norm(peer);
    const messages = [
      ...s.smsMessages
        .filter((m) => norm(m.to) === target)
        .map((m) => ({
          id: m.id, direction: "outbound" as const, sender_id: m.sender_id,
          from_number: null, to_number: m.to, body: m.body, media_urls: m.media_urls ?? [],
          status: m.status, action: null, keyword: null, provider_message_id: m.provider_message_id,
          last_error: m.last_error, created_at: m.created_at, sent_at: m.sent_at, delivered_at: m.delivered_at ?? null,
        })),
      ...s.smsInboundMessages
        .filter((i) => norm(i.from_number) === target)
        .map((i) => ({
          id: i.id, direction: "inbound" as const, sender_id: i.sender_id,
          from_number: i.from_number, to_number: i.to_number, body: i.body, media_urls: i.media_urls ?? [],
          status: null, action: i.action, keyword: i.keyword, provider_message_id: i.provider_message_id,
          last_error: null, created_at: i.received_at || i.created_at, sent_at: null, delivered_at: null,
        })),
    ].toSorted((a, b) => a.created_at.localeCompare(b.created_at) || a.id.localeCompare(b.id));
    const suppressed = s.suppressions.some((sup) => sup.type === "sms" && sup.address && norm(sup.address) === target);
    return [200, { peer_number: peer, suppressed, messages }];
  }],
  ["GET", /^\/v1\/sms\/inbound$/, (_m, req, url) => {
    const s = storeFor(req);
    const senderId = url.searchParams.get("sender_id") ?? "";
    const fromRaw = (url.searchParams.get("from_number") ?? "").trim();
    const fromNorm = fromRaw ? mockE164(fromRaw) : "";
    const action = url.searchParams.get("action") ?? "";
    const q = (url.searchParams.get("q") ?? "").trim().toLowerCase();
    const senderName = (m: (typeof s.smsInboundMessages)[number]) => s.smsSenders.find((x) => x.id === m.sender_id)?.name ?? "";
    const items = [...s.smsInboundMessages]
      .toSorted((a, b) => b.created_at.localeCompare(a.created_at))
      .filter((m) => (!senderId || m.sender_id === senderId)
        && (!action || m.action === action)
        && (!fromRaw || m.from_number === (fromNorm || fromRaw))
        && (!q || m.from_number.toLowerCase().includes(q) || m.body.toLowerCase().includes(q) || senderName(m).toLowerCase().includes(q)));
    return [200, page(items, url)];
  }],
  ["GET", /^\/v1\/sms\/inbound\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, find(s.smsInboundMessages, id, "Inbound SMS message")];
  }],
  ["POST", /^\/v1\/sms-gateway\/inbound$/, async (_m, req) => {
    const s = storeFor(req);
    const token = (req.headers.authorization ?? "").replace(/^Bearer\s+/i, "");
    let senderId = "";
    for (const [id, stored] of s.smsDeviceTokens) if (stored === token) senderId = id;
    const sender = s.smsSenders.find((x) => x.id === senderId);
    if (!sender || sender.kind !== "android" || !sender.enabled) throw new HttpError(404, "not_found", "No such SMS device.");
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    const from = typeof field(v, "from_number") === "string" ? String(field(v, "from_number")).trim() : "";
    const bodyText = typeof field(v, "body") === "string" ? String(field(v, "body")) : "";
    if (!from || !bodyText) throw new HttpError(400, "invalid_request", "from_number and body are required.");
    const { keyword, action } = smsInboundKeyword(bodyText);
    let suppressionId: string | null = null;
    if (action === "opt_out") {
      suppressionId = newId("sup_");
      s.suppressions.unshift({ id: suppressionId, type: "sms", address: from, domain: null, reason: `sms opt-out keyword ${keyword}`, notes: `keyword ${keyword}, sender ${sender.id}`, created_at: iso(Date.now()) });
    } else if (action === "opt_in") {
      s.suppressions = s.suppressions.filter((x) => !(x.type === "sms" && x.address === from));
    }
    const now = iso(Date.now());
    const m = {
      id: newId("smsin_"), sender_id: sender.id, from_number: from,
      to_number: typeof field(v, "to_number") === "string" ? String(field(v, "to_number")) : null,
      body: bodyText, keyword, action, suppression_id: suppressionId,
      provider_message_id: typeof field(v, "provider_message_id") === "string" ? String(field(v, "provider_message_id")) : null,
      received_at: typeof field(v, "received_at") === "string" ? String(field(v, "received_at")) : now,
      created_at: now,
    };
    s.smsInboundMessages.unshift(m);
    sender.last_seen_at = now;
    return [201, m];
  }],
  ["POST", /^\/v1\/sms-gateway\/twilio\/([\w-]+)$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const sender = s.smsSenders.find((x) => x.id === id);
    if (!sender || sender.kind !== "twilio" || !sender.enabled) throw new HttpError(404, "not_found", "There is no enabled twilio SMS sender with that id.");
    // The mock stores no Twilio auth token to verify against; a missing
    // signature header is the failure it can honestly mirror.
    if (!req.headers["x-twilio-signature"]) throw new HttpError(401, "unauthorized", "The Twilio webhook signature is missing or wrong.");
    const params = new URLSearchParams(await readText(req));
    const from = (params.get("From") ?? "").trim();
    if (!from) throw new HttpError(400, "invalid_request", "From is required.");
    const bodyText = params.get("Body") ?? "";
    const { keyword, action } = smsInboundKeyword(bodyText);
    let suppressionId: string | null = null;
    if (action === "opt_out") {
      suppressionId = newId("sup_");
      s.suppressions.unshift({ id: suppressionId, type: "sms", address: from, domain: null, reason: `sms opt-out keyword ${keyword}`, notes: `keyword ${keyword}, sender ${sender.id}`, created_at: iso(Date.now()) });
    } else if (action === "opt_in") {
      s.suppressions = s.suppressions.filter((x) => !(x.type === "sms" && x.address === from));
    }
    const numMedia = Number.parseInt(params.get("NumMedia") ?? "", 10);
    const mediaUrls: string[] = [];
    const mediaCount = Number.isFinite(numMedia) && numMedia > 0 ? Math.min(numMedia, 10) : params.get("MediaUrl0") ? 1 : 0;
    for (let i = 0; i < mediaCount; i += 1) {
      const u = (params.get(`MediaUrl${i}`) ?? "").trim();
      if (/^https?:\/\/\S+$/.test(u)) mediaUrls.push(u);
    }
    const now = iso(Date.now());
    s.smsInboundMessages.unshift({
      id: newId("smsin_"), sender_id: sender.id, from_number: from,
      to_number: params.get("To") ?? null, body: bodyText, ...(mediaUrls.length > 0 ? { media_urls: mediaUrls } : {}), keyword, action,
      suppression_id: suppressionId, provider_message_id: params.get("MessageSid") ?? null,
      received_at: now, created_at: now,
    });
    return [200, "", "text/plain"];
  }],
  ["POST", /^\/v1\/sms-gateway\/twilio\/([\w-]+)\/status$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const sender = s.smsSenders.find((x) => x.id === id);
    if (!sender || sender.kind !== "twilio" || !sender.enabled) throw new HttpError(404, "not_found", "There is no enabled twilio SMS sender with that id.");
    if (!req.headers["x-twilio-signature"]) throw new HttpError(401, "unauthorized", "The Twilio webhook signature is missing or wrong.");
    const params = new URLSearchParams(await readText(req));
    const sid = (params.get("MessageSid") ?? "").trim();
    const status = (params.get("MessageStatus") ?? "").trim().toLowerCase();
    if (!sid || !status) throw new HttpError(400, "invalid_request", "MessageSid and MessageStatus are required.");
    const m = s.smsMessages.find((x) => x.sender_id === id && x.provider_message_id === sid);
    // Unknown MessageSid: 200 ignored (callback races are normal), as on the server.
    if (!m) return [200, "", "text/plain"];
    const terminal = m.status === "delivered" || m.status === "failed" || m.status === "suppressed" || m.status === "canceled";
    const now = iso(Date.now());
    if (!terminal && status === "delivered") {
      m.status = "delivered";
      m.delivered_at = now;
      m.sent_at = m.sent_at ?? now;
      m.updated_at = now;
    } else if (!terminal && (status === "failed" || status === "undelivered")) {
      const code = (params.get("ErrorCode") ?? "").trim();
      const detail = (params.get("ErrorMessage") ?? "").trim();
      m.status = "failed";
      m.last_error = detail ? `twilio ${code}: ${detail}` : code ? `twilio ${code}` : "twilio reported a delivery failure";
      m.updated_at = now;
      if (["30006", "30007", "21610", "21614"].includes(code) && !s.suppressions.some((x) => x.type === "sms" && x.address === m.to)) {
        s.suppressions.unshift({ id: newId("sup_"), type: "sms", address: m.to, domain: null, reason: `sms provider permanent rejection: ${m.last_error}`, notes: null, created_at: now });
      }
    } else if (!terminal && status === "sent" && !m.sent_at) {
      m.sent_at = now;
      m.updated_at = now;
    }
    return [200, "", "text/plain"];
  }],
];
