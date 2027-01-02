import type { SmsBroadcast, SmsMessage, SmsSender, SmsTemplate } from "../../src/lib/sms.ts";
import type { Route, S } from "../shared.ts";
import { asJsonObject } from "../../src/lib/contacts.ts";
import { iso, newId, templateVariables } from "../data.ts";
import { HttpError, digitsOnly, field, find, forbidTestMode, isObj, mockE164, page, readJson, readText, renderSmsMock, smsConfigMap, smsFromMockError, smsSenderView, storeFor, strValue } from "../shared.ts";
import { randomBytes } from "node:crypto";

export const routes: Route[] = [
  // --- SMS phase 2: templates, batch, lookup, broadcasts ---
  ["GET", /^\/v1\/sms\/templates$/, (_m, req) => {
    const s = storeFor(req);
    return [200, { data: s.smsTemplates }];
  }],
  ["POST", /^\/v1\/sms\/templates$/, async (_m, req) => {
    const s = storeFor(req);
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_json", "Expected a JSON object.");
    const name = strValue(v, "name").trim();
    const tplBody = strValue(v, "body");
    if (!name || name.length > 120) throw new HttpError(400, "invalid_request", "name must be 1–120 characters.");
    if (!tplBody || [...tplBody].length > 1600) throw new HttpError(400, "invalid_template", "body must be 1–1600 characters.");
    if (s.smsTemplates.some((x) => x.name === name)) throw new HttpError(409, "sms_template_exists", "An SMS template with that name already exists in this project.");
    const variables = templateVariables([tplBody]);
    const now = iso(Date.now());
    const tpl: SmsTemplate = { id: newId("smst_"), name, version: 1, body: tplBody, variables, created_at: now, updated_at: now };
    s.smsTemplates.unshift(tpl);
    return [201, tpl];
  }],
  ["GET", /^\/v1\/sms\/templates\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, find(s.smsTemplates, id, "SMS template")];
  }],
  ["PATCH", /^\/v1\/sms\/templates\/([\w-]+)$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const tpl = find(s.smsTemplates, id, "SMS template");
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_json", "Expected a JSON object.");
    if (typeof field(v, "name") === "string") {
      const name = strValue(v, "name").trim();
      if (!name || name.length > 120) throw new HttpError(400, "invalid_request", "name must be 1–120 characters.");
      if (s.smsTemplates.some((x) => x.id !== id && x.name === name)) throw new HttpError(409, "sms_template_exists", "An SMS template with that name already exists in this project.");
      tpl.name = name;
    }
    if (typeof field(v, "body") === "string") {
      const tplBody = strValue(v, "body");
      if (!tplBody || [...tplBody].length > 1600) throw new HttpError(400, "invalid_template", "body must be 1–1600 characters.");
      if (tplBody !== tpl.body) {
        tpl.version += 1;
        tpl.body = tplBody;
        tpl.variables = templateVariables([tplBody]);
      }
    }
    tpl.updated_at = iso(Date.now());
    return [200, tpl];
  }],
  ["DELETE", /^\/v1\/sms\/templates\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.smsTemplates, id, "SMS template");
    s.smsTemplates = s.smsTemplates.filter((x) => x.id !== id);
    return [204, ""];
  }],
  ["GET", /^\/v1\/sms\/templates\/([\w-]+)\/versions$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const tpl = find(s.smsTemplates, id, "SMS template");
    return [200, { data: [{ version: tpl.version, body: tpl.body, variables: tpl.variables, created_at: tpl.updated_at }] }];
  }],
  ["POST", /^\/v1\/sms\/templates\/([\w-]+)\/preview$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const tpl = find(s.smsTemplates, id, "SMS template");
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_json", "Expected a JSON object.");
    const rendered = renderSmsMock(tpl.body, field(v, "variables"));
    return [200, { body: rendered, version: tpl.version, chars: [...rendered].length }];
  }],
  ["POST", /^\/v1\/sms\/lookup$/, async (_m, req) => {
    forbidTestMode(req);
    const s = storeFor(req);
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_json", "Expected a JSON object.");
    const raw = strValue(v, "number").trim();
    const norm = mockE164(raw);
    if (!/^\+[1-9][0-9]{6,14}$/.test(norm)) {
      return [200, { input: raw, valid: false, e164: null, country_code: null, carrier: null, line_type: null, source: "validation", reason: "not a valid E.164 number" }];
    }
    const senderId = strValue(v, "sender_id");
    const sender = senderId ? s.smsSenders.find((x) => x.id === senderId) : undefined;
    if (senderId && !sender) throw new HttpError(404, "sms_sender_not_found", "No such SMS sender in this project.");
    if (sender && (sender.kind === "twilio" || sender.kind === "telnyx")) {
      return [200, { input: raw, valid: true, e164: norm, country_code: "US", carrier: "Example Carrier", line_type: "mobile", source: sender.kind }];
    }
    return [200, { input: raw, valid: true, e164: norm, country_code: null, carrier: null, line_type: null, source: "validation" }];
  }],
  ["POST", /^\/v1\/sms\/batch$/, async (_m, req) => {
    forbidTestMode(req);
    const s = storeFor(req);
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_json", "Expected a JSON object.");
    const rawMessages = field(v, "messages");
    if (!Array.isArray(rawMessages) || rawMessages.length === 0 || rawMessages.length > 100) {
      throw new HttpError(400, "invalid_request", "A batch must contain between 1 and 100 messages.");
    }
    const data = rawMessages.map((rawItem) => {
      if (!isObj(rawItem)) return { error: { code: "invalid_request", message: "Each message must be an object." } };
      const to = mockE164(strValue(rawItem, "to"));
      if (!/^\+[1-9][0-9]{6,14}$/.test(to)) return { error: { code: "invalid_request", message: "to must be an E.164 number like +14155550132." } };
      let msgBody = strValue(rawItem, "body");
      const templateId = strValue(rawItem, "template_id");
      let tplVersion: number | undefined;
      if (templateId) {
        const tpl = s.smsTemplates.find((x) => x.id === templateId);
        if (!tpl) return { error: { code: "sms_template_not_found", message: "There is no SMS template with that id in this project." } };
        msgBody = renderSmsMock(tpl.body, field(rawItem, "variables"));
        tplVersion = tpl.version;
      }
      if (!msgBody || [...msgBody].length > 1600) return { error: { code: "invalid_request", message: "body must be 1–1600 characters." } };
      const requestedSender = strValue(rawItem, "sender_id");
      const sender = requestedSender ? s.smsSenders.find((x) => x.id === requestedSender) : s.smsSenders.find((x) => x.enabled);
      if (!sender) return { error: { code: "no_sms_sender", message: "This project has no enabled SMS sender; create one at POST /v1/sms/senders first." } };
      const suppressed = s.suppressions.some((x) => x.type === "sms" && x.address && digitsOnly(x.address) === digitsOnly(to));
      const scheduledRaw = strValue(rawItem, "scheduled_at");
      const scheduled = scheduledRaw !== "" && Date.parse(scheduledRaw) > Date.now();
      const now = iso(Date.now());
      const metadata = asJsonObject(field(rawItem, "metadata"));
      const msg: SmsMessage = {
        id: newId("sms_"), sender_id: sender.id, to, body: msgBody,
        status: suppressed ? "suppressed" : scheduled ? "scheduled" : "queued",
        attempts: 0, provider_message_id: null, last_error: null, created_at: now, updated_at: now, sent_at: null,
        ...(scheduled ? { scheduled_at: scheduledRaw } : {}),
        ...(templateId ? { template_id: templateId, template_version: tplVersion } : {}),
        ...(Object.keys(metadata).length > 0 ? { metadata } : {}),
      };
      s.smsMessages.unshift(msg);
      return msg;
    });
    return [202, { data }];
  }],
  ["GET", /^\/v1\/sms\/broadcasts$/, (_m, req) => {
    const s = storeFor(req);
    return [200, { data: s.smsBroadcasts }];
  }],
  ["POST", /^\/v1\/sms\/broadcasts$/, async (_m, req) => {
    forbidTestMode(req);
    const s = storeFor(req);
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_json", "Expected a JSON object.");
    const name = strValue(v, "name").trim();
    if (!name || name.length > 120) throw new HttpError(400, "invalid_request", "name must be 1–120 characters.");
    const rawRecipients = field(v, "recipients");
    if (!Array.isArray(rawRecipients) || rawRecipients.length === 0 || rawRecipients.length > 1000) {
      throw new HttpError(400, "invalid_request", "recipients must contain between 1 and 1000 E.164 numbers.");
    }
    const recips: string[] = [];
    for (const raw of rawRecipients) {
      const n = mockE164(String(raw));
      if (!/^\+[1-9][0-9]{6,14}$/.test(n)) throw new HttpError(400, "invalid_request", "Every recipient must be an E.164 number like +14155550132.");
      if (!recips.includes(n)) recips.push(n);
    }
    let bodyText = strValue(v, "body");
    const templateId = strValue(v, "template_id");
    if (templateId) {
      const tpl = s.smsTemplates.find((x) => x.id === templateId);
      if (!tpl) throw new HttpError(404, "sms_template_not_found", "There is no SMS template with that id in this project.");
      bodyText = renderSmsMock(tpl.body, field(v, "variables"));
    }
    if (!bodyText || [...bodyText].length > 1600) throw new HttpError(400, "invalid_request", "body must be 1–1600 characters.");
    const senderId = strValue(v, "sender_id") || null;
    if (senderId && !s.smsSenders.some((x) => x.id === senderId)) throw new HttpError(400, "sms_sender_not_found", "No such SMS sender in this project.");
    const scheduled = strValue(v, "scheduled_at") || null;
    const rawVersion = field(v, "template_version");
    const tplVer = typeof rawVersion === "number" ? rawVersion : null;
    const variables = asJsonObject(field(v, "variables"));
    const now = iso(Date.now());
    const bc: SmsBroadcast = {
      id: newId("smsbc_"), name, body: bodyText, status: scheduled ? "scheduled" : "draft", sender_id: senderId,
      scheduled_at: scheduled, template_id: templateId || null, template_version: tplVer,
      variables, counts: { total: recips.length, pending: recips.length, queued: 0, suppressed: 0, failed: 0, canceled: 0 },
      recipients: recips.map((to) => ({ to, status: "pending", sms_message_id: null, detail: "" })),
      created_at: now, updated_at: now,
    };
    s.smsBroadcasts.unshift(bc);
    return [201, bc];
  }],
  ["GET", /^\/v1\/sms\/broadcasts\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, find(s.smsBroadcasts, id, "SMS broadcast")];
  }],
  ["DELETE", /^\/v1\/sms\/broadcasts\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const bc = find(s.smsBroadcasts, id, "SMS broadcast");
    if (bc.status === "sending") throw new HttpError(409, "sms_broadcast_active", "An active broadcast cannot be deleted; cancel it or leave it for history.");
    s.smsBroadcasts = s.smsBroadcasts.filter((x) => x.id !== id);
    return [204, ""];
  }],
  ["POST", /^\/v1\/sms\/broadcasts\/([\w-]+)\/send$/, ([, id = ""], req) => {
    forbidTestMode(req);
    const s = storeFor(req);
    const bc = find(s.smsBroadcasts, id, "SMS broadcast");
    if (bc.status !== "draft" && bc.status !== "scheduled") throw new HttpError(409, "sms_broadcast_not_sendable", "Only a draft or scheduled broadcast can be sent.");
    const sender = bc.sender_id ? s.smsSenders.find((x) => x.id === bc.sender_id) : s.smsSenders.find((x) => x.enabled);
    if (!sender) throw new HttpError(400, "no_sms_sender", "This project has no enabled SMS sender; create one at POST /v1/sms/senders first.");
    const now = iso(Date.now());
    let queued = 0;
    let suppressedCount = 0;
    for (const r of bc.recipients ?? []) {
      const suppressed = s.suppressions.some((x) => x.type === "sms" && x.address && digitsOnly(x.address) === digitsOnly(r.to));
      const msg: SmsMessage = {
        id: newId("sms_"), sender_id: suppressed ? null : sender.id, to: r.to, body: bc.body,
        status: suppressed ? "suppressed" : "queued", attempts: 0, provider_message_id: null, last_error: null,
        created_at: now, updated_at: now, sent_at: null, broadcast_id: bc.id,
      };
      s.smsMessages.unshift(msg);
      r.status = suppressed ? "suppressed" : "queued";
      r.sms_message_id = msg.id;
      r.detail = suppressed ? "suppressed before handoff" : "";
      if (suppressed) suppressedCount += 1;
      else queued += 1;
    }
    bc.status = "sending";
    bc.updated_at = now;
    bc.counts = { total: bc.counts.total, pending: 0, queued, suppressed: suppressedCount, failed: 0, canceled: 0 };
    return [200, bc];
  }],
  ["POST", /^\/v1\/sms\/broadcasts\/([\w-]+)\/cancel$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const bc = find(s.smsBroadcasts, id, "SMS broadcast");
    if (bc.status !== "draft" && bc.status !== "scheduled") throw new HttpError(409, "sms_broadcast_not_cancelable", "Only a draft or scheduled broadcast can be canceled.");
    bc.status = "canceled";
    bc.updated_at = iso(Date.now());
    for (const r of bc.recipients ?? []) {
      if (r.status === "pending") {
        r.status = "canceled";
        r.detail = "broadcast canceled";
      }
    }
    bc.counts = { ...bc.counts, pending: 0, canceled: bc.counts.total };
    return [200, bc];
  }],
  ["GET", /^\/v1\/sms\/senders$/, (_m, req) => {
    const s = storeFor(req);
    return [200, { data: s.smsSenders.map(smsSenderView) }];
  }],
  ["POST", /^\/v1\/sms\/senders$/, async (_m, req) => {
    const s = storeFor(req);
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    const kind = field(v, "kind");
    if (kind !== "twilio" && kind !== "http" && kind !== "android" && kind !== "sns" && kind !== "vonage" && kind !== "plivo" && kind !== "telnyx") throw new HttpError(400, "invalid_request", "kind must be twilio, http, sns, vonage, plivo, telnyx or android.");
    const name = field(v, "name");
    if (typeof name !== "string" || name.trim() === "") throw new HttpError(400, "invalid_request", "An SMS sender needs a name.");
    const fromRaw = field(v, "from_number");
    const fromStr = typeof fromRaw === "string" ? fromRaw : "";
    if (fromStr.trim() !== "") {
      const fromErr = smsFromMockError(String(kind), fromStr);
      if (fromErr) throw new HttpError(400, "invalid_request", fromErr);
    }
    if (kind === "twilio" && fromStr.trim() === "") throw new HttpError(400, "invalid_request", "A twilio sender needs from_number.");
    if (kind === "vonage") {
      const credsObj = field(v, "credentials");
      const credStr = (k: string) => {
        const raw = isObj(credsObj) ? field(credsObj, k) : undefined;
        return typeof raw === "string" ? raw : "";
      };
      if (fromStr.trim() === "") throw new HttpError(400, "invalid_request", "A vonage sender needs from_number.");
      if (credStr("api_key").trim() === "" || credStr("api_secret").trim() === "") throw new HttpError(400, "invalid_request", "A vonage sender needs credentials.api_key, credentials.api_secret and from_number.");
    }
    if (kind === "plivo") {
      const credsObj = field(v, "credentials");
      const credStr = (k: string) => {
        const raw = isObj(credsObj) ? field(credsObj, k) : undefined;
        return typeof raw === "string" ? raw : "";
      };
      if (fromStr.trim() === "") throw new HttpError(400, "invalid_request", "A plivo sender needs from_number.");
      if (credStr("account_sid").trim() === "" || credStr("auth_token").trim() === "") throw new HttpError(400, "invalid_request", "A plivo sender needs credentials.account_sid (the Plivo Auth ID), credentials.auth_token and from_number.");
    }
    if (kind === "telnyx") {
      const credsObj = field(v, "credentials");
      const credStr = (k: string) => {
        const raw = isObj(credsObj) ? field(credsObj, k) : undefined;
        return typeof raw === "string" ? raw : "";
      };
      if (fromStr.trim() === "") throw new HttpError(400, "invalid_request", "A telnyx sender needs from_number.");
      if (credStr("api_key").trim() === "") throw new HttpError(400, "invalid_request", "A telnyx sender needs credentials.api_key and from_number.");
    }
    if (kind === "sns") {
      const cfgObj = field(v, "config");
      const credsObj = field(v, "credentials");
      // The server's typed config decode drops a wrong-typed field to its zero value.
      const cfgStr = (k: string) => {
        const raw = isObj(cfgObj) ? field(cfgObj, k) : undefined;
        return typeof raw === "string" ? raw : "";
      };
      const credStr = (k: string) => {
        const raw = isObj(credsObj) ? field(credsObj, k) : undefined;
        return typeof raw === "string" ? raw : "";
      };
      if (fromStr.trim() === "" || cfgStr("region").trim() === "") throw new HttpError(400, "invalid_request", "An sns sender needs from_number and config.region; config.sms_type must be transactional or promotional and config.max_price, when set, a non-negative number.");
      const smsType = cfgStr("sms_type").trim().toLowerCase();
      if (smsType !== "" && smsType !== "transactional" && smsType !== "promotional") throw new HttpError(400, "invalid_request", "An sns sender needs from_number and config.region; config.sms_type must be transactional or promotional and config.max_price, when set, a non-negative number.");
      const maxPrice = cfgStr("max_price").trim();
      if (maxPrice !== "" && !(Number(maxPrice) >= 0)) throw new HttpError(400, "invalid_request", "An sns sender needs from_number and config.region; config.sms_type must be transactional or promotional and config.max_price, when set, a non-negative number.");
      if (credStr("access_key_id").trim() === "" || credStr("secret_access_key").trim() === "") throw new HttpError(400, "invalid_request", "An sns sender needs credentials.access_key_id, credentials.secret_access_key, config.region and from_number.");
    }
    const now = iso(Date.now());
    // SAFETY: kind was checked against the four contract values just above, so the narrowing holds.
    const sender: SmsSender = {
      id: newId("smss_"), kind: kind as SmsSender["kind"], name: name.trim(), enabled: true,
      from_number: typeof field(v, "from_number") === "string" ? String(field(v, "from_number")) : null,
      credentials_set: kind === "android" || isObj(field(v, "credentials")),
      config: smsConfigMap(field(v, "config")) ?? {},
      last_seen_at: null, battery_percent: null, signal_dbm: null, app_version: null,
      created_at: now, updated_at: now,
    };
    let token: string | undefined;
    if (kind === "android") {
      token = `smst_${randomBytes(18).toString("base64url")}`;
      s.smsDeviceTokens.set(sender.id, token);
    }
    s.smsSenders.push(sender);
    return [201, token ? { ...smsSenderView(sender), token } : smsSenderView(sender)];
  }],
  ["POST", /^\/v1\/sms\/senders\/([\w-]+)\/rotate-token$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const sender = find(s.smsSenders, id, "SMS sender");
    if (sender.kind !== "android") throw new HttpError(400, "invalid_request", "Only android senders have a device token to rotate.");
    const token = `smst_${randomBytes(18).toString("base64url")}`;
    s.smsDeviceTokens.set(id, token);
    sender.updated_at = iso(Date.now());
    return [200, { ...sender, token }];
  }],
  ["POST", /^\/v1\/sms\/senders\/([\w-]+)\/test$/, ([, id = ""], req) => {
    forbidTestMode(req);
    const s = storeFor(req);
    const sender = find(s.smsSenders, id, "SMS sender");
    if (sender.kind === "android") throw new HttpError(400, "invalid_request", "Android devices are tested by sending them a message.");
    return [200, { ok: sender.credentials_set, latency_ms: 18, detail: sender.credentials_set ? undefined : "No credentials are stored for this sender." }];
  }],
  ["GET", /^\/v1\/sms\/senders\/([\w-]+)\/monitoring$/, () => {
    throw new HttpError(410, "monitoring_disabled", "Live AWS monitoring is disabled because Herald does not call paid AWS monitoring APIs. Use /v1/costs for local usage and estimates.");
  }],
  ["GET", /^\/v1\/sms\/senders\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, smsSenderView(find(s.smsSenders, id, "SMS sender"))];
  }],
  ["PATCH", /^\/v1\/sms\/senders\/([\w-]+)$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const sender = find(s.smsSenders, id, "SMS sender");
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    const enabledField = field(v, "enabled");
    if (typeof enabledField === "boolean") sender.enabled = enabledField;
    if (typeof field(v, "name") === "string" && String(field(v, "name")).trim()) sender.name = String(field(v, "name")).trim();
    if ("from_number" in v) {
      const rawFrom = field(v, "from_number");
      if (typeof rawFrom === "string" && rawFrom.trim() !== "") {
        const fromErr = smsFromMockError(sender.kind, rawFrom);
        if (fromErr) throw new HttpError(400, "invalid_request", fromErr);
      }
      sender.from_number = rawFrom === null ? null : String(rawFrom);
    }
    const configField = smsConfigMap(field(v, "config"));
    if (configField) {
      const merged: SmsSender["config"] = { ...sender.config };
      for (const [key, value] of Object.entries(configField)) {
        if (value === null) delete merged[key];
        else merged[key] = value;
      }
      sender.config = merged;
    }
    if (isObj(field(v, "credentials"))) sender.credentials_set = true;
    sender.updated_at = iso(Date.now());
    return [200, smsSenderView(sender)];
  }],
  ["DELETE", /^\/v1\/sms\/senders\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.smsSenders, id, "SMS sender");
    if (s.smsMessages.some((m) => m.sender_id === id && (m.status === "queued" || m.status === "sending"))) {
      throw new HttpError(409, "sms_sender_in_use", "Queued or sending SMS messages still use this sender; cancel them first.");
    }
    s.smsSenders = s.smsSenders.filter((x) => x.id !== id);
    s.smsDeviceTokens.delete(id);
    return [204, "", "text/plain"];
  }],
  ["POST", /^\/v1\/sms-gateway\/vonage\/([\w-]+)\/status$/, async ([, id = ""], req, url) => {
    const s = storeFor(req);
    const sender = s.smsSenders.find((x) => x.id === id);
    if (!sender || sender.kind !== "vonage" || !sender.enabled) throw new HttpError(404, "not_found", "There is no enabled vonage SMS sender with that id.");
    const params = new URLSearchParams(url.search);
    const bodyText = await readText(req);
    for (const [k, v] of new URLSearchParams(bodyText)) params.set(k, v);
    const secret = sender.config.callback_secret;
    if (secret && params.get("secret") !== secret) throw new HttpError(401, "unauthorized", "The Vonage callback secret is missing or wrong.");
    const messageId = (params.get("messageId") ?? "").trim();
    const status = (params.get("status") ?? "").trim().toLowerCase();
    const errCode = (params.get("err-code") ?? "").trim();
    if (!messageId || !status) throw new HttpError(400, "invalid_request", "messageId and status are required.");
    const m = s.smsMessages.find((x) => x.sender_id === id && x.provider_message_id === messageId);
    if (!m) return [200, "", "text/plain"];
    const terminal = ["delivered", "failed", "suppressed", "canceled"].includes(m.status);
    const now = iso(Date.now());
    if (!terminal && status === "delivered") {
      m.status = "delivered";
      m.delivered_at = now;
      m.sent_at = m.sent_at ?? now;
      m.updated_at = now;
    } else if (!terminal && (status === "failed" || status === "rejected" || status === "expired")) {
      m.status = "failed";
      m.last_error = errCode ? `vonage ${errCode}` : "vonage: delivery failed";
      m.updated_at = now;
      if (errCode === "3" || errCode === "4" || errCode === "9") {
        s.suppressions.unshift({ id: newId("sup_"), type: "sms", address: m.to, domain: null, reason: m.last_error, notes: `vonage err-code ${errCode}`, created_at: now });
      }
    } else if (!terminal && (status === "sent" || status === "accepted") && !m.sent_at) {
      m.sent_at = now;
      m.updated_at = now;
    }
    return [200, "", "text/plain"];
  }],
  ["GET", /^\/v1\/sms\/messages$/, (_m, req, url) => {
    const s = storeFor(req);
    const status = url.searchParams.get("status") ?? "";
    const senderId = url.searchParams.get("sender_id") ?? "";
    const q = (url.searchParams.get("q") ?? "").trim().toLowerCase();
    const toRaw = (url.searchParams.get("to") ?? "").trim();
    const toNorm = toRaw ? mockE164(toRaw) : "";
    const senderName = (m: SmsMessage) => s.smsSenders.find((x) => x.id === m.sender_id)?.name ?? "";
    const items = [...s.smsMessages]
      .toSorted((a, b) => b.created_at.localeCompare(a.created_at))
      .filter((m) => (!status || m.status === status)
        && (!senderId || m.sender_id === senderId)
        && (!toRaw || m.to === (toNorm || toRaw))
        && (!q || m.to.toLowerCase().includes(q) || m.body.toLowerCase().includes(q) || senderName(m).toLowerCase().includes(q)));
    return [200, page(items, url)];
  }],
  ["POST", /^\/v1\/sms\/messages$/, async (_m, req) => {
    forbidTestMode(req);
    const s = storeFor(req);
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    let body = typeof field(v, "body") === "string" ? String(field(v, "body")) : "";
    const templateId = typeof field(v, "template_id") === "string" ? String(field(v, "template_id")).trim() : "";
    let tplVer = field(v, "template_version");
    if (templateId) {
      if (body.trim() !== "") throw new HttpError(400, "invalid_request", "Send either body or template_id, not both.");
      const tpl = s.smsTemplates.find((x) => x.id === templateId);
      if (!tpl) throw new HttpError(404, "sms_template_not_found", "There is no SMS template with that id in this project.");
      body = renderSmsMock(tpl.body, field(v, "variables"));
      tplVer = tpl.version;
    }
    if (body.trim() === "") throw new HttpError(400, "invalid_request", "An SMS needs a body.");
    if ([...body].length > 1600) throw new HttpError(400, "invalid_request", "body must be 1–1600 characters.");
    const mediaRaw = field(v, "media_urls");
    let mediaUrls: string[] = [];
    if (mediaRaw !== undefined) {
      if (!Array.isArray(mediaRaw) || mediaRaw.length > 10 || mediaRaw.some((u) => typeof u !== "string" || !/^https?:\/\/\S+$/.test(u.trim()))) {
        throw new HttpError(400, "invalid_request", "media_urls must be at most 10 http(s) URLs.");
      }
      mediaUrls = mediaRaw.map((u) => String(u).trim());
    }
    const requested = typeof field(v, "sender_id") === "string" ? String(field(v, "sender_id")) : "";
    const inReplyTo = typeof field(v, "in_reply_to") === "string" ? String(field(v, "in_reply_to")).trim() : "";
    let to = typeof field(v, "to") === "string" ? String(field(v, "to")).trim() : "";
    let sender = requested ? s.smsSenders.find((x) => x.id === requested) : undefined;
    let replyInbound: (typeof s.smsInboundMessages)[number] | undefined;
    if (inReplyTo) {
      replyInbound = s.smsInboundMessages.find((x) => x.id === inReplyTo);
      if (!replyInbound) throw new HttpError(404, "sms_inbound_not_found", "No such inbound SMS message in this project.");
      if (!/^\+[\d ]+$/.test(replyInbound.from_number.trim())) {
        throw new HttpError(409, "sms_reply_not_possible", "That inbound message did not come from a phone number, so there is no number to reply to.");
      }
      if (to && digitsOnly(to) !== digitsOnly(replyInbound.from_number)) {
        throw new HttpError(400, "invalid_request", "to does not match the inbound message's from_number; with in_reply_to, to must be absent or equal to it.");
      }
      to = replyInbound.from_number.trim();
      sender = s.smsSenders.find((x) => x.id === replyInbound?.sender_id);
      if (!sender) throw new HttpError(409, "sms_reply_not_possible", "The sender that received that inbound message no longer exists, so there is no identity to reply from.");
      if (sender.from_number && !sender.from_number.trim().startsWith("+")) {
        throw new HttpError(409, "sms_reply_not_possible", "That message arrived on an alphanumeric Sender ID, which cannot receive replies; there is no number to reply from.");
      }
      if (requested && requested !== sender.id) {
        throw new HttpError(400, "invalid_request", "sender_id does not match the inbound message's receiving sender; with in_reply_to, sender_id must be absent or equal to it.");
      }
    }
    if (!sender) sender = s.smsSenders.find((x) => x.enabled);
    if (!to) throw new HttpError(400, "invalid_request", "An SMS needs a destination number (or in_reply_to).");
    if (!sender) throw new HttpError(409, "no_sms_sender", "No enabled SMS sender is configured for this project.");
    if (!sender.enabled) throw new HttpError(409, "sms_sender_disabled", "The chosen SMS sender is disabled.");
    const suppressed = s.suppressions.some((x) => x.type === "sms" && x.address && digitsOnly(x.address) === digitsOnly(to));
    if (mediaUrls.length > 0 && !suppressed && sender.kind !== "twilio" && sender.kind !== "plivo" && sender.kind !== "telnyx" && sender.kind !== "http") {
      throw new HttpError(400, "unsupported_media", "MMS media_urls are only supported by twilio, plivo, telnyx and http senders; the sns, vonage and android kinds cannot carry attachments.");
    }
    const now = iso(Date.now());
    const viaDevice = sender.kind === "android";
    const metadata = asJsonObject(field(v, "metadata"));
    if (replyInbound) metadata.reply_to = replyInbound.id;
    const scheduledRaw = typeof field(v, "scheduled_at") === "string" ? String(field(v, "scheduled_at")) : "";
    const scheduledAt = scheduledRaw && Date.parse(scheduledRaw) > Date.now() ? scheduledRaw : "";
    if (scheduledRaw && !scheduledAt) throw new HttpError(400, "invalid_request", "scheduled_at must be a future RFC 3339 timestamp.");
    const scheduled = !suppressed && scheduledAt !== "";
    const m = {
      id: newId("sms_"), sender_id: sender.id, to: to.trim(), body,
      ...(mediaUrls.length > 0 ? { media_urls: mediaUrls } : {}),
      ...(Object.keys(metadata).length > 0 ? { metadata } : {}),
      ...(scheduled ? { scheduled_at: scheduledAt } : {}),
      ...(templateId ? { template_id: templateId, template_version: Number(tplVer) } : {}),
      status: suppressed ? "suppressed" : scheduled ? "scheduled" : viaDevice ? "queued" : "sent",
      attempts: scheduled ? 0 : viaDevice ? 0 : 1,
      provider_message_id: scheduled || viaDevice ? null : `SMmock${Date.now().toString(36)}`,
      last_error: null, created_at: now, updated_at: now, sent_at: scheduled || viaDevice ? null : now,
    };
    s.smsMessages.unshift(m);
    return [201, m];
  }],
  ["POST", /^\/v1\/sms\/messages\/([\w-]+)\/resend$/, ([, id = ""], req) => {
    forbidTestMode(req);
    const s = storeFor(req);
    const src = find(s.smsMessages, id, "SMS message");
    if (src.status !== "sent" && src.status !== "delivered" && src.status !== "failed") {
      throw new HttpError(409, "sms_not_resendable", "Only a sent, delivered or failed SMS message can be resent.");
    }
    const sender = s.smsSenders.find((x) => x.id === src.sender_id) ?? s.smsSenders.find((x) => x.enabled);
    const now = iso(Date.now());
    const viaDevice = sender?.kind === "android";
    const m = {
      ...src,
      id: newId("sms_"), sender_id: sender?.id ?? src.sender_id,
      status: viaDevice ? "queued" : "sent",
      attempts: viaDevice ? 0 : 1,
      provider_message_id: viaDevice ? null : `SMmock${Date.now().toString(36)}`,
      last_error: null, sent_at: viaDevice ? null : now, delivered_at: null,
      metadata: { ...src.metadata, resend_of: src.id },
      created_at: now, updated_at: now,
    };
    s.smsMessages.unshift(m);
    return [201, m];
  }],
  ["POST", /^\/v1\/sms\/messages\/([\w-]+)\/cancel$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const m = find(s.smsMessages, id, "SMS message");
    if (m.status !== "queued" && m.status !== "scheduled") throw new HttpError(409, "sms_not_cancellable", `A ${m.status} SMS message cannot be cancelled.`);
    m.status = "canceled";
    m.updated_at = iso(Date.now());
    return [200, m];
  }],
  ["GET", /^\/v1\/sms\/messages\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [200, find(s.smsMessages, id, "SMS message")];
  }],
  ["GET", /^\/v1\/sms\/conversations$/, (_m, req, url) => {
    const s = storeFor(req);
    const q = (url.searchParams.get("q") ?? "").trim().toLowerCase();
    const qDigits = phoneDigits(q);
    const senderId = (url.searchParams.get("sender_id") ?? "").trim();
    const byPeer = new Map<string, S["SMSConversationSummary"]>();
    const bump = (peer: string, sender: string | null, dir: "outbound" | "inbound", body: string, at: string, status: string | null, action: string | null) => {
      if (senderId && sender !== senderId) return;
      const cur = byPeer.get(peer);
      const unreadKey = `${s.project.id}:${peer}`;
      const clearedAt = mockConvReadAt.get(unreadKey);
      const isUnread = dir === "inbound" && (!clearedAt || at > clearedAt);
      if (!cur) {
        byPeer.set(peer, {
          peer_number: peer,
          sender_id: sender,
          last_direction: dir,
          last_body: body,
          last_status: status,
          last_action: action,
          last_at: at,
          message_count: 1,
          outbound_count: dir === "outbound" ? 1 : 0,
          inbound_count: dir === "inbound" ? 1 : 0,
          unread_count: isUnread ? 1 : 0,
          suppressed: s.suppressions.some((sup) => sup.type === "sms" && (sup.address ?? "").toLowerCase() === peer.toLowerCase()),
        });
      } else {
        cur.message_count += 1;
        if (dir === "outbound") cur.outbound_count += 1;
        else cur.inbound_count += 1;
        if (isUnread) cur.unread_count = (cur.unread_count ?? 0) + 1;
        if (at >= cur.last_at) {
          cur.last_at = at;
          cur.last_direction = dir;
          cur.last_body = body;
          cur.last_status = status;
          cur.last_action = action;
          cur.sender_id = sender;
        }
      }
    };
    for (const m of s.smsMessages) bump(m.to, m.sender_id ?? null, "outbound", m.body, m.created_at, m.status, null);
    for (const i of s.smsInboundMessages) bump(i.from_number, i.sender_id ?? null, "inbound", i.body, i.received_at ?? i.created_at, null, i.action ?? null);
    let data = [...byPeer.values()].toSorted((a, b) => (b.last_at > a.last_at ? 1 : -1));
    if (q) {
      data = data.filter((item) => {
        if (item.peer_number.toLowerCase().includes(q) || item.last_body.toLowerCase().includes(q)) return true;
        return qDigits.length >= 3 && phoneDigits(item.peer_number).includes(qDigits);
      });
    }
    return [200, { data, next_cursor: null }];
  }],
  ["GET", /^\/v1\/sms\/conversations\/([^/]+)$/, ([, rawNum = ""], req) => {
    const s = storeFor(req);
    const peer = decodeURIComponent(rawNum);
    const out: S["SMSConversationItem"][] = [
      ...s.smsMessages
        .filter((m) => m.to.toLowerCase() === peer.toLowerCase())
        .map((m) => ({
          id: m.id, direction: "outbound" as const, sender_id: m.sender_id ?? null,
          from_number: null, to_number: m.to, body: m.body, media_urls: m.media_urls ?? [],
          status: m.status, action: null, keyword: null, provider_message_id: m.provider_message_id ?? null,
          last_error: m.last_error ?? null, created_at: m.created_at, sent_at: m.sent_at ?? null, delivered_at: m.delivered_at ?? null,
        })),
      ...s.smsInboundMessages
        .filter((i) => i.from_number.toLowerCase() === peer.toLowerCase())
        .map((i) => ({
          id: i.id, direction: "inbound" as const, sender_id: i.sender_id ?? null,
          from_number: i.from_number, to_number: i.to_number ?? null, body: i.body, media_urls: i.media_urls ?? [],
          status: null, action: i.action ?? null, keyword: i.keyword ?? null, provider_message_id: i.provider_message_id ?? null,
          last_error: null, created_at: i.received_at ?? i.created_at, sent_at: null, delivered_at: null,
        })),
    ].toSorted((a, b) => (a.created_at > b.created_at ? 1 : -1));
    return [200, {
      peer_number: peer,
      suppressed: s.suppressions.some((sup) => sup.type === "sms" && (sup.address ?? "").toLowerCase() === peer.toLowerCase()),
      messages: out,
      next_cursor: null,
    }];
  }],
  ["POST", /^\/v1\/sms\/conversations\/([^/]+)\/read$/, ([, rawNum = ""], req) => {
    const s = storeFor(req);
    const peer = decodeURIComponent(rawNum);
    mockConvReadAt.set(`${s.project.id}:${peer}`, new Date().toISOString());
    return [200, { peer_number: peer, unread_count: 0, updated: true }];
  }],
];

export function phoneDigits(s: string): string {
  return s.replace(/[^0-9]/g, "");
}

const mockConvReadAt = new Map<string, string>();
