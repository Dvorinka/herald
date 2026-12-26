import type { Route } from "../shared.ts";
import { PUSH_VAPID_PUBLIC_KEY, iso, newId } from "../data.ts";
import { HttpError, field, find, forbidTestMode, isObj, page, readJson, storeFor } from "../shared.ts";

export const routes: Route[] = [
  // --- Push channel (WebPush contract) ---
  ["GET", /^\/v1\/push\/vapid-public-key$/, () => [200, { public_key: PUSH_VAPID_PUBLIC_KEY }]],
  ["GET", /^\/v1\/push\/senders$/, (_m, req) => {
    const s = storeFor(req);
    return [200, { data: [...s.pushSenders], next_cursor: null }];
  }],
  ["POST", /^\/v1\/push\/senders$/, async (_m, req) => {
    const s = storeFor(req);
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    const name = field(v, "name");
    const kind = field(v, "kind");
    if (typeof name !== "string" || !name.trim() || (kind !== "fcm" && kind !== "apns" && kind !== "ntfy" && kind !== "gotify")) {
      throw new HttpError(400, "invalid_request", "name and a kind of fcm, apns, ntfy or gotify are required.");
    }
    const credsObj = field(v, "credentials");
    const credStr = (k: string) => {
      const raw = isObj(credsObj) ? field(credsObj, k) : undefined;
      return typeof raw === "string" ? raw : "";
    };
    const cfgObj = field(v, "config");
    const cfgStr = (k: string) => {
      const raw = isObj(cfgObj) ? field(cfgObj, k) : undefined;
      return typeof raw === "string" ? raw : "";
    };
    const email = credStr("service_account_email") || credStr("client_email");
    const privateKey = credStr("private_key");
    if (kind === "fcm") {
      if (!cfgStr("project_id").trim() || !email.trim() || !privateKey.trim()) {
        throw new HttpError(400, "invalid_request", "An fcm push sender needs config.project_id, credentials.service_account_email and credentials.private_key.");
      }
    } else if (kind === "ntfy") {
      if (!cfgStr("server_url").trim()) {
        throw new HttpError(400, "invalid_request", "A ntfy push sender needs config.server_url.");
      }
    } else if (kind === "gotify") {
      if (!cfgStr("server_url").trim()) {
        throw new HttpError(400, "invalid_request", "A gotify push sender needs config.server_url.");
      }
      if (!credStr("token").trim()) {
        throw new HttpError(400, "invalid_request", "A gotify push sender needs credentials.token (the Gotify application token).");
      }
    } else if (!cfgStr("team_id").trim() || !cfgStr("key_id").trim() || !cfgStr("bundle_id").trim() || !privateKey.trim()) {
      throw new HttpError(400, "invalid_request", "An apns push sender needs config.team_id, config.key_id, config.bundle_id and credentials.private_key.");
    }
    const now = iso(Date.now());
    const snd = {
      id: newId("pushsnd_"), kind, name: name.trim(),
      enabled: typeof field(v, "enabled") === "boolean" ? Boolean(field(v, "enabled")) : true,
      config: kind === "fcm"
        ? { project_id: cfgStr("project_id").trim() }
        : kind === "ntfy"
          ? { server_url: cfgStr("server_url").trim(), ...(cfgStr("topic").trim() !== "" ? { topic: cfgStr("topic").trim() } : {}) }
          : kind === "gotify"
            ? { server_url: cfgStr("server_url").trim() }
            : {
              team_id: cfgStr("team_id").trim(), key_id: cfgStr("key_id").trim(),
              bundle_id: cfgStr("bundle_id").trim(),
              production: isObj(cfgObj) ? field(cfgObj, "production") === true : false,
            },
      credentials_set: true, created_at: now, updated_at: now,
    };
    s.pushSenders.push(snd);
    return [201, snd];
  }],
  ["GET", /^\/v1\/push\/senders\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, find(s.pushSenders, id, "Push sender")];
  }],
  ["PATCH", /^\/v1\/push\/senders\/([\w-]+)$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const snd = find(s.pushSenders, id, "Push sender");
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    if (typeof field(v, "name") === "string" && String(field(v, "name")).trim()) snd.name = String(field(v, "name")).trim();
    if (typeof field(v, "enabled") === "boolean") snd.enabled = Boolean(field(v, "enabled"));
    const patchCfg = field(v, "config");
    if (isObj(patchCfg)) {
      for (const k of ["project_id", "team_id", "key_id", "bundle_id"] as const) {
        const val = field(patchCfg, k);
        if (typeof val === "string") snd.config = { ...snd.config, [k]: val };
      }
      const prod = field(patchCfg, "production");
      if (typeof prod === "boolean") snd.config = { ...snd.config, production: prod };
    }
    snd.updated_at = iso(Date.now());
    return [200, snd];
  }],
  ["DELETE", /^\/v1\/push\/senders\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.pushSenders, id, "Push sender");
    if (s.pushMessages.some((m) => m.sender_id === id && (m.status === "queued" || m.status === "sending"))
      || s.pushSubscriptions.some((x) => x.sender_id === id)) {
      throw new HttpError(409, "push_sender_in_use", "Queued or sending push messages, or bound subscriptions, still use this push sender; cancel them first.");
    }
    s.pushSenders = s.pushSenders.filter((x) => x.id !== id);
    return [204, "", "text/plain"];
  }],
  ["POST", /^\/v1\/push\/senders\/([\w-]+)\/test$/, ([, id = ""], req) => {
    forbidTestMode(req);
    const s = storeFor(req);
    const snd = find(s.pushSenders, id, "Push sender");
    if (!snd.credentials_set) throw new HttpError(502, "push_probe_rejected", "The provider probe failed: no credentials stored.");
    // Mock probe: FCM would exchange a token, APNs signs locally; dev returns ok.
    return [200, { id: snd.id, kind: snd.kind, ok: true }];
  }],
  ["GET", /^\/v1\/push\/subscriptions$/, (_m, req, url) => {
    const s = storeFor(req);
    const senderId = url.searchParams.get("sender_id") ?? "";
    const items = [...s.pushSubscriptions]
      .toSorted((a, b) => b.created_at.localeCompare(a.created_at))
      .filter((x) => !senderId || x.sender_id === senderId);
    return [200, page(items, url)];
  }],
  ["POST", /^\/v1\/push\/subscriptions$/, async (_m, req) => {
    const s = storeFor(req);
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    const endpoint = field(v, "endpoint");
    if (typeof endpoint !== "string" || !endpoint.trim()) {
      throw new HttpError(400, "invalid_request", "endpoint is required.");
    }
    const ep = endpoint.trim();
    const senderId = typeof field(v, "sender_id") === "string" ? String(field(v, "sender_id")).trim() : "";
    const isURL = /^https?:\/\//.test(ep);
    let boundSender: string | null = null;
    if (isURL) {
      if (senderId) throw new HttpError(400, "invalid_request", "sender_id must be absent for WebPush subscriptions (an https endpoint).");
      const keys = field(v, "keys");
      if (!isObj(keys) || typeof field(keys, "p256dh") !== "string" || typeof field(keys, "auth") !== "string") {
        throw new HttpError(400, "invalid_request", "endpoint and keys.p256dh/keys.auth are required.");
      }
    } else {
      if (!senderId) throw new HttpError(400, "invalid_request", "sender_id is required for FCM/APNs device subscriptions.");
      const snd = s.pushSenders.find((x) => x.id === senderId);
      if (!snd) throw new HttpError(404, "push_sender_not_found", "No such push sender in this project.");
      if (!snd.enabled) throw new HttpError(400, "invalid_request", "That push sender is disabled.");
      boundSender = snd.id;
    }
    const now = iso(Date.now());
    const ua = typeof field(v, "user_agent") === "string" ? String(field(v, "user_agent")) : null;
    const existing = s.pushSubscriptions.find((x) => x.endpoint === ep);
    if (existing) {
      existing.user_agent = ua ?? existing.user_agent ?? null;
      existing.sender_id = boundSender;
      existing.status = "active";
      existing.expires_at = null;
      existing.updated_at = now;
      return [200, existing];
    }
    const sub = {
      id: newId("pushsub_"), endpoint: ep, sender_id: boundSender, user_agent: ua, status: "active",
      last_used_at: null, expires_at: null, created_at: now, updated_at: now,
    };
    s.pushSubscriptions.unshift(sub);
    return [201, sub];
  }],
  ["GET", /^\/v1\/push\/subscriptions\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, find(s.pushSubscriptions, id, "Push subscription")];
  }],
  ["DELETE", /^\/v1\/push\/subscriptions\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.pushSubscriptions, id, "Push subscription");
    if (s.pushMessages.some((m) => m.subscription_id === id && (m.status === "queued" || m.status === "sending"))) {
      throw new HttpError(409, "push_subscription_in_use", "Queued or sending push messages still use this subscription; cancel them first.");
    }
    s.pushSubscriptions = s.pushSubscriptions.filter((x) => x.id !== id);
    return [204, "", "text/plain"];
  }],
  ["GET", /^\/v1\/push\/messages$/, (_m, req, url) => {
    const s = storeFor(req);
    const status = url.searchParams.get("status") ?? "";
    const subId = url.searchParams.get("subscription_id") ?? "";
    const senderId = url.searchParams.get("sender_id") ?? "";
    const items = [...s.pushMessages]
      .toSorted((a, b) => b.created_at.localeCompare(a.created_at))
      .filter((m) => (!status || m.status === status) && (!subId || m.subscription_id === subId) && (!senderId || m.sender_id === senderId));
    return [200, page(items, url)];
  }],
  ["POST", /^\/v1\/push\/messages$/, async (_m, req) => {
    forbidTestMode(req);
    const s = storeFor(req);
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    const subId = field(v, "subscription_id");
    const title = field(v, "title");
    const body = field(v, "body");
    if (typeof subId !== "string" || typeof title !== "string" || title.trim() === "" || typeof body !== "string" || body.trim() === "") {
      throw new HttpError(400, "invalid_request", "A push needs subscription_id, title and body.");
    }
    const sub = s.pushSubscriptions.find((x) => x.id === subId);
    if (!sub) throw new HttpError(404, "push_subscription_not_found", "No such push subscription in this project.");
    if (sub.status === "gone") throw new HttpError(409, "push_subscription_gone", "That push subscription is gone.");
    const requestedSender = typeof field(v, "sender_id") === "string" ? String(field(v, "sender_id")).trim() : "";
    if (requestedSender && requestedSender !== (sub.sender_id ?? null)) {
      throw new HttpError(400, "invalid_request", "sender_id does not match the subscription's bound push sender.");
    }
    const now = iso(Date.now());
    // Mock delivery: sent at once, like the SMS twilio mock (no worker in dev).
    const m = {
      id: newId("push_"), subscription_id: subId, sender_id: sub.sender_id ?? null, title: title.trim(), body,
      url: typeof field(v, "url") === "string" ? String(field(v, "url")) : null,
      status: "sent", attempts: 1,
      provider_message_id: `mock-location-${Date.now().toString(36)}`,
      last_error: null, created_at: now, updated_at: now, sent_at: now,
    };
    sub.last_used_at = now;
    s.pushMessages.unshift(m);
    return [201, m];
  }],
  ["POST", /^\/v1\/push\/messages\/([\w-]+)\/cancel$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const m = find(s.pushMessages, id, "Push message");
    if (m.status !== "queued") throw new HttpError(409, "push_not_cancellable", `A ${m.status} push message cannot be cancelled.`);
    m.status = "canceled";
    m.updated_at = iso(Date.now());
    return [200, m];
  }],
  ["GET", /^\/v1\/push\/messages\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, find(s.pushMessages, id, "Push message")];
  }],
];
