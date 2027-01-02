// Dev-only fixtures for the mock API (web/mock/plugin.ts). Fictional data only:
// example.com / example.net / example.org recipients, acme.test domains.
// Never imported by src/, never shipped.
import { PINNED_ID, defaultCampaignSettings, pinnedStats } from "./campaigns.ts";
import { createHash } from "node:crypto";

import { measureSmsBody } from "../src/lib/sms-segments.ts";
import type { components } from "../src/api/schema";
import type { ContactProperties } from "../src/lib/contacts";
import type { PushMessage, PushSender, PushSubscription } from "../src/lib/push";
import type { SmsBroadcast, SmsInboundMessage, SmsMessage, SmsSender, SmsTemplate } from "../src/lib/sms";

type S = components["schemas"];

export type MockVoiceCall = Omit<S["VoiceCall"], "status"> & {
  mode?: "live" | "test";
  status: S["VoiceCall"]["status"] | "test";
};

const T0 = Date.now();
const MIN = 60_000;
const HOUR = 60 * MIN;
const DAY = 24 * HOUR;
export const iso = (t: number) => new Date(t).toISOString();

// Deterministic randomness, so screens look the same on every start.
function rng(seed: number) {
  let a = seed >>> 0;
  return () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = a;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}
const rand = rng(7);
// SAFETY: every caller passes a non-empty literal array, so index 0 exists.
const pick = <T>(xs: readonly T[]): T => xs[Math.floor(rand() * xs.length)] ?? (xs[0] as T);
const B62 = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz";
export const newId = (prefix: string) => prefix + Array.from({ length: 12 }, () => pick([...B62])).join("");

export interface ProjectStore {
  project: S["Project"];
  created_at: string;
  emails: S["Email"][];
  events: Map<string, S["Event"][]>;
  inbound: S["Inbound"][];
  raw: Map<string, string>;
  domains: S["Domain"][];
  records: Map<string, S["DnsRecord"][]>;
  /** For domains added at runtime: when their records "appear" in DNS. */
  dnsClock: Map<string, number>;
  /** Daily health-check snapshots per domain id, newest first. */
  healthChecks: Map<string, S["DomainHealthCheck"][]>;
  endpoints: S["WebhookEndpoint"][];
  deliveries: S["WebhookDelivery"][];
  providers: S["Provider"][];
  warmupSchedules: S["DirectWarmupSchedule"][];
  smsSenders: SmsSender[];
  smsMessages: SmsMessage[];
  smsInboundMessages: SmsInboundMessage[];
  smsTemplates: SmsTemplate[];
  smsBroadcasts: SmsBroadcast[];
  pushSubscriptions: PushSubscription[];
  pushMessages: PushMessage[];
  pushSenders: PushSender[];
  voiceSenders: S["VoiceSender"][];
  voiceCalls: MockVoiceCall[];
  voiceInbound: S["VoiceInboundCall"][];
  voiceIdempotency: Map<string, { hash: string; callId: string }>;
  verifications: (S["Verification"] & { secretCode: string })[];
  /** Mock-only device tokens: the API returns a token only on create/rotate. */
  smsDeviceTokens: Map<string, string>;
  /** Mock-only credential store: the API never returns these, only credentials_set. */
  providerCreds: Map<string, { access_key_id?: string; secret_access_key?: string; username?: string; password?: string; server_token?: string; message_stream?: string; webhook_username?: string; webhook_password?: string; api_key?: string; signing_key?: string; domain?: string; project_id?: string; api_token?: string; account_id?: string; access_token?: string; user_id?: string; access_key?: string; sender_address?: string }>
  inboundSources: S["InboundSource"][];
  inboundRoutes: S["InboundRoute"][];
  inboundAddresses: S["InboundAddress"][];
  dmarc: S["DmarcReport"][];
  tlsrpt: S["TlsrptReport"][];
  /** Mock-only credential store for inbound sources: never returned, only credentials_set. */
  inboundSourceCreds: Map<string, { password?: string; oauth_client_id?: string; oauth_client_secret?: string; oauth_refresh_token?: string; oauth_provider?: string; api_key?: string; signing_secret?: string; access_key_id?: string; secret_access_key?: string; region?: string; topic_arn?: string; bucket_name?: string; signing_key?: string; public_key?: string; webhook_username?: string; webhook_password?: string; access_token?: string; mailbox_id?: string; account_id?: string }>;
  templates: TemplateRecord[];
  suppressions: S["Suppression"][];
  contacts: S["Contact"][];
  apiKeys: S["ApiKey"][];
  idempotency: Map<string, { body: string; response: S["SendEmailResponse"]; expiresAt: number }>;
  extraRecipients: Map<string, { cc: string[]; bcc: string[] }>;
  /** For emails sent at runtime: the status they settle on, and when. */
  outcomes: Map<string, { at: number }>;
  subscriptions: S["Subscription"][];
  topics: S["Topic"][];
  segments: S["Segment"][];
  broadcasts: S["Broadcast"][];
  /** One row per contact a broadcast has reached; email_id is null for suppressed/failed sends. */
  broadcastSends: { broadcast_id: string; contact_id: string; email_id: string | null; status: "suppressed" | "failed" | "queued" }[];
  triggers: S["Trigger"][];
  thresholds: S["AlertThresholds"];
  retention: S["RetentionSettings"];
  campaign: S["CampaignSettings"];
  usageLimits: S["UsageLimits"];
  tracking: S["TrackingSettings"];
  trackingLinks: S["TrackingLinkStat"][];
  deliverabilityReports: S["DeliverabilityReport"][];
  domainTracking: Map<string, S["DomainTrackingSettings"]>;
  members: S["Member"][];
  invites: S["Invite"][];
  inviteTokens: Map<string, string>;
  rateLimits: S["ProjectRateLimits"];
  record: S["ProjectRecord"];
  auditLog: S["AuditLogEntry"][];
  costEntries: S["CostEntry"][];
  senders: S["SenderIdentity"][];
}

export const me: S["Me"] = {
  user: { id: "usr_7Hq2", name: "Sam Ortiz", email: "sam.ortiz@example.com", created_at: "2026-05-20T12:00:00Z", totp_enabled: false },
  projects: [],
};

const FIRST = ["jordan.lee", "morgan.diaz", "alex.kim", "riley.chen", "casey.nguyen", "jamie.patel", "taylor.brooks", "drew.santos", "quinn.harper", "avery.cole", "rowan.price", "sky.martin"];
const HOSTS = ["example.com", "example.net", "example.org"];
const recipient = () => `${pick(FIRST)}@${pick(HOSTS)}`;

// ---------- Emails ----------
function emailEvents(e: S["Email"], created: number): S["Event"][] {
  const actor = {
    actor_api_key_id: e.api_key_id ?? null,
    actor_api_key_name: e.api_key_name ?? null,
    actor_user_id: null,
    actor_user_name: null,
  };
  const ev = (type: S["EventType"], dt: number, detail: string, response: string | null = null, withActor = false): S["Event"] => ({
    id: newId("ev_"),
    type,
    subject_type: "email",
    subject_id: e.id,
    created_at: iso(created + dt),
    detail,
    response,
    ...(withActor ? actor : { actor_api_key_id: null, actor_api_key_name: null, actor_user_id: null, actor_user_name: null }),
  });
  const to = e.to[0] ?? "";
  const host = to.split("@")[1] ?? "example.com";
  if (e.status === "test") return [ev("email.test", 0, "Accepted with a test-mode key; recorded in the sandbox, never handed to a provider", null, true)];
  if (e.status === "scheduled") return [ev("email.scheduled", 0, "Scheduled by the API", null, true)];
  const out = [ev("email.queued", 0, "Accepted by the API", null, true)];
  if (e.status === "suppressed") {
    out.push(ev("email.suppressed", 300, `${to} is on the suppression list (hard bounce, Nov 2), so herald did not send it`, null, true));
    return out;
  }
  if (e.status !== "queued") {
    out.push(ev("email.attempted", 300, "Provider handoff attempt 1 claimed"));
    out.push(ev("email.suppression_checked", 600, "Not on the suppression list"));
  }
  if (e.status === "queued" || e.status === "sending") return out;
  if (e.status === "failed") {
    out.push(ev("email.failed", 900, "SES rejected the message before sending", "MessageRejected: Email address is not verified."));
    return out;
  }
  out.push(ev("email.sent", 1200, "Handed to SES in eu-west-1", `250 Ok 0102018c${created.toString(16)}`));
  if (e.status === "sent") return out;
  if (e.status === "delayed") {
    out.push(ev("email.delayed", 4000, `${host} asked herald to try again later; next attempt in 15 min`, "451 4.7.1 Greylisted, please try again later"));
    return out;
  }
  if (e.status === "bounced") {
    out.push(ev("email.bounced", 4200, `${host} says the mailbox does not exist`, `550 5.1.1 <${to}>: Recipient address rejected: User unknown in virtual mailbox table`));
    return out;
  }
  out.push(ev("email.delivered", 3100, `Accepted by ${host}'s mail server`, "250 2.0.0 OK"));
  if (e.status === "complained") {
    out.push(ev("email.complained", 32 * MIN, `${to} marked it as spam`, "feedback-type: abuse"));
  }
  return out;
}

function emailBody(subject: string, tags: S["Tags"]) {
  const inv = tags["invoice"] ?? "INV-2026-0100";
  const html = `<!doctype html><html><body style="font-family:Inter,Arial,sans-serif;color:#111;margin:0;padding:32px;background:#fff"><h1 style="font-size:20px;margin:0 0 12px">${subject}</h1><p style="margin:0 0 16px;color:#5c5c5c">Hi, your invoice ${inv} for 1,240.00 EUR is ready. It is due on 20 December 2026.</p><p style="margin:0 0 24px"><a href="https://billing.acme.test/i/${inv}" style="background:#111;color:#fff;padding:10px 16px;border-radius:999px;text-decoration:none">View invoice</a></p><p style="margin:0;color:#6b6b6b;font-size:13px">Acme Billing, 1 Example Street</p></body></html>`;
  const text = `${subject}\n\nHi, your invoice ${inv} for 1,240.00 EUR is ready. It is due on 20 December 2026.\n\nView invoice: https://billing.acme.test/i/${inv}\n\nAcme Billing, 1 Example Street`;
  return { html, text };
}

/** The recipient row follows the email outcome (real store: queued -> sent on handoff, then feedback). */
const recipientStatus = (status: S["EmailStatus"]): S["EmailRecipient"]["status"] =>
  status === "delivered" || status === "bounced" || status === "complained" || status === "suppressed"
    ? status
    : status === "sent" || status === "delayed" || status === "sending"
      ? "sent"
      : "queued";

function makeEmail(id: string, status: S["EmailStatus"], created: number, to: string, subject: string, tags: S["Tags"]): S["Email"] {
  const from = "Acme Billing <billing@mail.acme.test>";
  const { html, text } = emailBody(subject, tags);
  const e: S["Email"] = {
    id,
    status,
    mode: "live",
    from,
    to: [to],
    subject,
    tags,
    created_at: iso(created),
    last_event_at: null,
    reply_to: "support@in.acme.test",
    scheduled_at: status === "scheduled" ? iso(T0 + 3 * HOUR) : null,
    sent_at: ["queued", "scheduled", "suppressed", "failed"].includes(status) ? null : iso(created + 1200),
    provider: "ses",
    message_id: `<${id}@mail.acme.test>`,
    provider_message_id: status === "queued" || status === "scheduled" ? null : `0102018c${created.toString(16)}-ses`,
    headers: [
      { name: "From", value: from },
      { name: "To", value: to },
      { name: "Subject", value: subject },
      { name: "Date", value: new Date(created).toUTCString() },
      { name: "Message-ID", value: `<${id}@mail.acme.test>` },
      { name: "Reply-To", value: "support@in.acme.test" },
      { name: "MIME-Version", value: "1.0" },
      { name: "Content-Type", value: 'multipart/alternative; boundary="herald-alt"' },
      { name: "List-Unsubscribe", value: "<https://billing.acme.test/u>, <mailto:unsubscribe@mail.acme.test>" },
      { name: "X-Herald-Id", value: id },
    ],
    html,
    text,
    bounce:
      status === "bounced"
        ? { type: "hard", smtp_code: "550 5.1.1", diagnostic: `Recipient address rejected: User unknown in virtual mailbox table`, suppressed: true }
        : null,
    recipients: [{ kind: "to", address: to, status: recipientStatus(status) }],
    attempts: ["queued", "scheduled", "suppressed"].includes(status) ? 0 : 1,
    next_attempt_at: status === "delayed" ? iso(T0 + 8 * MIN) : iso(created),
    updated_at: iso(created),
    last_error:
      status === "failed"
        ? "MessageRejected: Email address is not verified."
        : status === "delayed"
          ? "451 4.7.1 Greylisted, please try again later"
          : null,
    idempotency_key: null,
    size_bytes: html.length + text.length,
    api_key_id: "key_7Hq2mPx4K9",
    api_key_name: "Billing app",
    body_retention_days: 30,
    body_present: true,
  };
  return e;
}

const SUBJECTS: [string, (n: number) => S["Tags"]][] = [
  ["Your invoice INV-2026-0{n} is ready", (n) => ({ invoice: `INV-2026-0${n}` })],
  ["Payment received for INV-2026-0{n}", (n) => ({ invoice: `INV-2026-0${n}`, kind: "receipt" })],
  ["Reset your password", () => ({ kind: "auth" })],
  ["Your card ends soon", () => ({ kind: "dunning" })],
  ["Welcome to Acme Billing", () => ({ kind: "welcome" })],
];

function seedEmails(store: ProjectStore) {
  const statuses: [S["EmailStatus"], number][] = [
    ["delivered", 0.84], ["sent", 0.04], ["queued", 0.01], ["delayed", 0.02], ["bounced", 0.04],
    ["complained", 0.01], ["failed", 0.015], ["suppressed", 0.015], ["scheduled", 0.01],
  ];
  const statusOf = () => {
    let x = rand();
    for (const [s, w] of statuses) {
      if ((x -= w) <= 0) return s;
    }
    return "delivered" as const;
  };
  // The email the design follows: a hard bounce two hours ago.
  const pinned = makeEmail("em_2xK9fQ7mRw4k", "bounced", T0 - 2 * HOUR - 7 * MIN, "jordan.lee@example.com", "Your invoice INV-2026-0142 is ready", { invoice: "INV-2026-0142", customer: "cus_8812" });
  pinned.idempotency_key = "invoice-2026-0142-send";
  for (let k = 0; k < 160; k++) {
    const created = T0 - Math.floor((k + 1) * 9 * MIN * (0.6 + rand() * 0.8));
    let status = statusOf();
    if (k < 3 && (status === "delivered" || status === "scheduled")) status = k === 0 ? "sending" : "sent";
    const [tpl, tags] = pick(SUBJECTS);
    const n = 100 + Math.floor(rand() * 60);
    store.emails.push(makeEmail(newId("em_"), status, created, recipient(), tpl.replace("{n}", String(n)), tags(n)));
  }
  store.emails.push(pinned);
  // Pinned scheduled email: the cancel action on its detail page.
  store.emails.push(makeEmail("em_2xK9fQ7mRw4l", "scheduled", T0 - 5 * MIN, "jordan.lee@example.com", "Your invoice INV-2026-0143 is ready", { invoice: "INV-2026-0143", customer: "cus_8812" }));
  // Pinned swept email: bodies nulled by the retention sweeper after 30 days.
  const swept = makeEmail("em_2xK9fQ7mRw4m", "delivered", T0 - 45 * DAY, "jordan.lee@example.com", "Your invoice INV-2026-0099 is ready", { invoice: "INV-2026-0099", customer: "cus_8812" });
  swept.html = null;
  swept.text = null;
  swept.size_bytes = 0;
  swept.body_present = false;
  store.emails.push(swept);
  // Sandbox fixtures: test-mode sends, recorded but never delivered (ui.md section 3.18).
  const sandbox: [string, number, string, string, S["Tags"]][] = [
    ["em_7TstBoxA1b2C", T0 - 26 * MIN, "jordan.lee@example.com", "Your invoice INV-2026-0151 is ready", { invoice: "INV-2026-0151" }],
    ["em_8TstBoxD3e4F", T0 - 3 * HOUR, "morgan.diaz@example.net", "Welcome to Acme Billing", { kind: "welcome" }],
    ["em_9TstBoxG5h6I", T0 - DAY - 2 * HOUR, "alex.kim@example.org", "Reset your password", { kind: "auth" }],
  ];
  for (const [id, at, to, subject, tags] of sandbox) {
    const e = makeEmail(id, "test", at, to, subject, tags);
    e.mode = "test";
    e.sent_at = null;
    e.provider = null;
    e.provider_message_id = null;
    store.emails.push(e);
  }
  store.emails.sort((a, b) => b.created_at.localeCompare(a.created_at));
  for (const e of store.emails) {
    const evs = emailEvents(e, new Date(e.created_at).getTime());
    if (e.id === pinned.id) {
      // A delivery confirmation that lands after the bounce: recorded on
      // the timeline as late audit data, the status stays bounced.
      evs.push({
        id: newId("ev_"),
        type: "email.delivered",
        subject_type: "email",
        subject_id: e.id,
        created_at: iso(new Date(e.created_at).getTime() + 3600_000),
        detail: "Late delivery confirmation from the provider",
        response: "250 2.0.0 OK",
      });
    }
    store.events.set(e.id, evs);
    e.last_event_at = evs.at(-1)?.created_at ?? null;
  }
}

/** A runtime-sent email moves queued -> sent -> delivered over a few seconds. */
export function settle(store: ProjectStore, e: S["Email"]) {
  const o = store.outcomes.get(e.id);
  if (!o) return e;
  const dt = Date.now() - o.at;
  const status: S["EmailStatus"] = dt > 5000 ? "delivered" : dt > 1800 ? "sent" : "queued";
  if (status !== e.status) {
    e.status = status;
    for (const r of e.recipients ?? []) if (r.status === "queued" || r.status === "sent") r.status = recipientStatus(status);
    e.sent_at = status === "queued" ? null : iso(o.at + 1200);
    const evs = emailEvents(e, o.at).filter((ev) => new Date(ev.created_at).getTime() <= Date.now());
    store.events.set(e.id, evs);
    e.last_event_at = evs.at(-1)?.created_at ?? null;
  }
  return e;
}

export function addEmail(store: ProjectStore, body: S["SendEmailRequest"], mode: S["Mode"] = "live"): S["Email"] {
  const now = Date.now();
  // Template sends arrive already rendered (the plugin applies the template
  // before calling this, mirroring the server's queueEmail).
  const e = makeEmail(newId("em_"), mode === "test" ? "test" : "queued", now, body.to[0] ?? "", body.subject ?? "", body.tags ?? {});
  if (mode === "test") {
    e.mode = "test";
    e.sent_at = null;
    e.provider = null;
    e.provider_message_id = null;
  }
  e.from = body.from;
  e.message_id = body.message_id ?? `<${e.id}@${body.from.split("@").at(-1)?.replace(">", "").toLowerCase()}>`;
  for (const header of e.headers ?? []) if (header.name === "Message-ID") header.value = e.message_id;
  e.to = body.to;
  e.html = body.html ?? null;
  e.text = body.text ?? null;
  e.template_id = body.template_id ?? null;
  e.topic_id = body.topic_id ?? null;
  e.template_version = body.template_id ? (body.template_version ?? 1) : null;
  e.variables = body.variables ?? {};
  e.reply_to = body.reply_to ?? null;
  e.headers = [...(e.headers ?? []), ...Object.entries(body.headers ?? {}).map(([name, value]) => ({ name, value }))];
  e.recipients = [
    ...(body.to ?? []).map((address): S["EmailRecipient"] => ({ kind: "to", address, status: "queued" })),
    ...(body.cc ?? []).map((address): S["EmailRecipient"] => ({ kind: "cc", address, status: "queued" })),
    ...(body.bcc ?? []).map((address): S["EmailRecipient"] => ({ kind: "bcc", address, status: "queued" })),
  ];
  store.emails.unshift(e);
  store.extraRecipients.set(e.id, { cc: body.cc ?? [], bcc: body.bcc ?? [] });
  if (mode === "live") store.outcomes.set(e.id, { at: now });
  store.events.set(e.id, emailEvents(e, now).slice(0, 1));
  return e;
}

const SANDBOX_OUTCOME_EVENTS: Record<S["SimulateSandboxEmailRequest"]["outcome"], ReadonlyArray<readonly [S["Event"]["type"], string]>> = {
  delivered: [
    ["email.sent", "Simulated provider handoff accepted (sandbox); no provider was called"],
    ["email.delivered", "Simulated delivery confirmation (sandbox)"],
  ],
  delayed: [
    ["email.sent", "Simulated provider handoff accepted (sandbox); no provider was called"],
    ["email.delayed", "Simulated soft bounce; a live send would retry later"],
  ],
  bounced: [
    ["email.sent", "Simulated provider handoff accepted (sandbox); no provider was called"],
    ["email.bounced", "Simulated hard bounce (sandbox); no suppression row was added"],
  ],
  complained: [
    ["email.sent", "Simulated provider handoff accepted (sandbox); no provider was called"],
    ["email.delivered", "Simulated delivery confirmation (sandbox)"],
    ["email.complained", "Simulated spam complaint (sandbox); no suppression row was added"],
  ],
  failed: [["email.failed", "Simulated provider failure (sandbox); no provider was called"]],
  suppressed: [["email.suppressed", "Simulated suppression (sandbox); no suppression row was added"]],
};

/** Record a sandbox simulation: the email lands in the outcome's terminal status with its events. */
export function simulateSandboxEmail(store: ProjectStore, body: S["SimulateSandboxEmailRequest"]) {
  const now = Date.now();
  const outcome = body.outcome;
  const status: S["EmailStatus"] = outcome;
  const to = body.to && body.to.length > 0 ? body.to.map((x) => x.trim().toLowerCase()) : [`${outcome}@herald.test`];
  const e = makeEmail(newId("em_"), status, now, to[0] ?? "", body.subject?.trim() || `Sandbox simulation: ${outcome}`, {});
  e.mode = "test";
  e.from = body.from?.trim() || "Sandbox <sandbox@herald.test>";
  e.to = to;
  e.html = body.html && body.html !== "" ? body.html : null;
  e.text = body.text && body.text !== "" ? body.text : e.html ? null : `This is a sandbox simulation of a ${outcome} email. No message left herald.`;
  e.sent_at = null;
  e.provider = null;
  e.provider_message_id = null;
  e.recipients = to.map((address) => ({ kind: "to", address, status: recipientStatus(status) }));
  const actor = { actor_api_key_id: null, actor_api_key_name: null, actor_user_id: null, actor_user_name: null } as const;
  const ev = (type: S["Event"]["type"], detail: string, at: number): S["Event"] => ({
    id: newId("ev_"),
    type,
    subject_type: "email",
    subject_id: e.id,
    created_at: iso(at),
    detail,
    response: null,
    ...actor,
  });
  const events = [
    ev("email.test", `Sandbox simulation accepted; outcome ${outcome}; no provider was called`, now),
    ...SANDBOX_OUTCOME_EVENTS[outcome].map(([type, detail], i) => ev(type, detail, now + 100 * (i + 1))),
  ];
  store.emails.unshift(e);
  store.extraRecipients.set(e.id, { cc: [], bcc: [] });
  store.events.set(e.id, events);
  return { email: e, events };
}

// ---------- Stats ----------
const H_DELIVERED = [210, 160, 120, 90, 70, 60, 55, 50, 60, 90, 180, 320, 560, 780, 860, 900, 880, 820, 760, 690, 720, 700, 610, 340];
const H_COMPLAINED = [0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0];
const H_BOUNCED = [2, 1, 1, 1, 0, 0, 0, 0, 1, 1, 2, 3, 5, 7, 8, 7, 6, 7, 6, 22, 8, 6, 5, 3];
const H_FAILED = [1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 1, 1, 1, 0, 1, 1, 0, 2, 1, 0, 1, 0];
const H_SUPPRESSED = [0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 1, 0, 1, 1, 0, 1, 2, 0, 1, 0, 1];

/** The mailbox inside a stored From value: "Acme <billing@mail.acme.test>" -> "billing@mail.acme.test". */
const mailboxOf = (from: string): string => /<([^<>]+)>\s*$/.exec(from)?.[1]?.trim().toLowerCase() ?? from.trim().toLowerCase();

const domainOf = (from: string): string => {
  const m = mailboxOf(from);
  return m.slice(m.lastIndexOf("@") + 1);
};

const STAT_FIELDS: Partial<Record<S["EventType"], "sent" | "delivered" | "bounced" | "complained" | "failed" | "suppressed" | "opened" | "clicked">> = {
  "email.sent": "sent",
  "email.delivered": "delivered",
  "email.bounced": "bounced",
  "email.complained": "complained",
  "email.failed": "failed",
  "email.suppressed": "suppressed",
  "email.opened": "opened",
  "email.clicked": "clicked",
};

const emptyCounts = () => ({ sent: 0, delivered: 0, bounced: 0, complained: 0, failed: 0, suppressed: 0, opened: 0, clicked: 0 });

export function stats(store: ProjectStore, range: S["StatsRange"], domain?: string, tag?: string, groupBy?: "domain" | "tag" | "provider" | "template" | "topic"): S["Stats"] {
  const empty = store.emails.length === 0;
  const buckets: S["Stats"]["buckets"] = [];
  const thisHour = Math.floor(T0 / HOUR) * HOUR;
  const today = Math.floor(T0 / DAY) * DAY;
  const bucketMs = range === "24h" ? HOUR : DAY;
  const count = range === "24h" ? 24 : range === "7d" ? 7 : 30;
  const starts = Array.from({ length: count }, (_, i) => (range === "24h" ? thisHour - (23 - i) * HOUR : today - (count - 1 - i) * DAY));
  let received: number;
  const groupsByKey = new Map<string, S["StatsGroup"]>();
  const groupFor = (key: string): S["StatsGroup"] => {
    let g = groupsByKey.get(key);
    if (!g) {
      g = { key, totals: emptyCounts(), received: 0 };
      groupsByKey.set(key, g);
    }
    return g;
  };
  if (domain === undefined && tag === undefined && groupBy === undefined) {
    // Unfiltered mock volume is synthetic set dressing, as before; a domain/tag
    // filter instead aggregates the seeded emails exactly like the server.
    if (range === "24h") {
      for (const [i, start] of starts.entries()) {
        const c = empty
          ? { delivered: 0, bounced: 0, complained: 0, failed: 0, suppressed: 0 }
          : { delivered: H_DELIVERED[i] ?? 0, bounced: H_BOUNCED[i] ?? 0, complained: H_COMPLAINED[i] ?? 0, failed: H_FAILED[i] ?? 0, suppressed: H_SUPPRESSED[i] ?? 0 };
        buckets.push({ start: iso(start), sent: c.delivered + c.bounced + c.complained + c.failed + c.suppressed, opened: 0, clicked: 0, ...c });
      }
    } else {
      const r = rng(count);
      for (const start of starts) {
        const weekend = new Date(start).getUTCDay() % 6 === 0;
        const base = empty ? 0 : Math.round((weekend ? 6200 : 11800) * (0.85 + r() * 0.3));
        const bounced = empty ? 0 : Math.round(base * (0.008 + r() * 0.01));
        const complained = empty ? 0 : Math.round(base * r() * 0.0004);
        const failed = empty ? 0 : Math.round(base * 0.0012);
        const suppressed = empty ? 0 : Math.round(base * 0.0015);
        buckets.push({ start: iso(start), sent: base + bounced + complained + failed + suppressed, delivered: base, bounced, complained, failed, suppressed, opened: 0, clicked: 0 });
      }
    }
    received = empty ? 0 : range === "24h" ? 1204 : range === "7d" ? 8231 : 33870;
  } else {
    for (const start of starts) buckets.push({ start: iso(start), sent: 0, delivered: 0, bounced: 0, complained: 0, failed: 0, suppressed: 0, opened: 0, clicked: 0 });
    const windowStart = starts[0] ?? 0;
    const windowEnd = windowStart + starts.length * bucketMs;
    const sep = tag?.indexOf("=") ?? -1;
    const tagKey = sep >= 0 ? (tag ?? "").slice(0, sep) : "";
    const tagValue = sep >= 0 ? (tag ?? "").slice(sep + 1) : "";
    for (const e of store.emails) {
      if (domain !== undefined && domainOf(e.from) !== domain) continue;
      if (tag !== undefined && e.tags[tagKey] !== tagValue) continue;
      settle(store, e);
      // Group keys mirror the server: sender domain, or one group per tag
      // pair an email carries. Domain-less senders land in no domain group.
      const keys: string[] = [];
      if (groupBy === "domain" && mailboxOf(e.from).includes("@")) keys.push(domainOf(e.from));
      if (groupBy === "tag") for (const [k, v] of Object.entries(e.tags)) keys.push(`${k}=${v}`);
      if (groupBy === "provider" && e.provider) keys.push(e.provider);
      if (groupBy === "template" && e.template_id) keys.push(store.templates.find((t) => t.id === e.template_id)?.name ?? e.template_id);
      if (groupBy === "topic" && e.topic_id) keys.push(store.topics.find((t) => t.id === e.topic_id)?.name ?? e.topic_id);
      for (const ev of store.events.get(e.id) ?? []) {
        const field = STAT_FIELDS[ev.type];
        if (!field) continue;
        const idx = Math.floor((new Date(ev.created_at).getTime() - windowStart) / bucketMs);
        const bucket = buckets[idx];
        if (bucket) bucket[field] += 1;
        if (bucket) for (const key of keys) groupFor(key).totals[field] += 1;
      }
    }
    // Like the server, a tag filter zeroes received, a domain filter narrows
    // it to that sender domain, and group_by alone leaves the total in place.
    received =
      tag !== undefined
        ? 0
        : store.inbound.filter(
            (m) => (domain === undefined || domainOf(m.from) === domain) && new Date(m.received_at).getTime() >= windowStart && new Date(m.received_at).getTime() < windowEnd,
          ).length;
    // Received groups follow the envelope sender domain, like the server;
    // the mock keeps only the header From, as its domain filter already does.
    if (groupBy === "domain" && tag === undefined) {
      for (const m of store.inbound) {
        const at = new Date(m.received_at).getTime();
        if (at < windowStart || at >= windowEnd) continue;
        if (domain !== undefined && domainOf(m.from) !== domain) continue;
        if (!mailboxOf(m.from).includes("@")) continue;
        groupFor(domainOf(m.from)).received += 1;
      }
    }
  }
  const totals = { sent: 0, delivered: 0, bounced: 0, complained: 0, failed: 0, suppressed: 0, opened: 0, clicked: 0 };
  for (const b of buckets) {
    totals.sent += b.sent;
    totals.delivered += b.delivered;
    totals.bounced += b.bounced;
    totals.complained += b.complained;
    totals.failed += b.failed;
    totals.suppressed += b.suppressed;
    totals.opened += b.opened;
    totals.clicked += b.clicked;
  }
  const start = starts[0] ?? today;
  const messages = store.smsMessages.filter((m) => Date.parse(m.created_at) >= start);
  const sent = messages.filter((m) => m.sent_at);
  const calls = store.voiceCalls.filter((c) => c.mode === "live" && Date.parse(c.created_at) >= start);
  return {
    range,
    sms: {
      sent: sent.length, delivered: sent.filter((m) => m.status === "delivered").length,
      failed: messages.filter((m) => m.status === "failed").length,
      segments: sent.reduce((n, m) => n + measureSmsBody(m.body).segments, 0),
      today_sent: store.smsMessages.filter((m) => Date.parse(m.created_at) >= today).length,
      daily_cap: store.usageLimits.sms_daily_limit > 0 ? Math.min(5000, store.usageLimits.sms_daily_limit) : 5000,
    },
    voice: {
      dialed: calls.filter((c) => c.started_at).length, completed: calls.filter((c) => c.status === "completed").length,
      failed: calls.filter((c) => ["busy", "failed", "no_answer"].includes(c.status)).length,
      today_dialed: store.voiceCalls.filter((c) => c.mode === "live" && c.started_at && Date.parse(c.started_at) >= today).length,
      daily_cap: store.usageLimits.voice_daily_limit > 0 ? Math.min(500, store.usageLimits.voice_daily_limit) : 500,
    },
    limits: {
      allowed_destination_prefixes: [], org_monthly_limit: null, org_monthly_used: 0,
      project_monthly_limit: store.usageLimits.monthly_message_limit > 0 ? store.usageLimits.monthly_message_limit : null,
      project_monthly_used: store.emails.filter((e) => e.mode === "live" && Date.parse(e.created_at) >= Date.UTC(new Date().getUTCFullYear(), new Date().getUTCMonth(), 1)).length,
    },
    totals,
    received,
    thresholds: { bounce_rate: store.thresholds.bounce_rate, complaint_rate: store.thresholds.complaint_rate, min_sample_size: store.thresholds.min_sample_size ?? 50 },
    buckets,
    ...(groupBy === undefined ? {} : { groups: [...groupsByKey.values()].toSorted((a, b) => a.key.localeCompare(b.key)) }),
  };
}

// ---------- Inbound ----------
function rawMessage(m: { from: string; to: string; subject: string; date: number; id: string; broken: boolean }) {
  const lines = [
    `Return-Path: <${m.from.replace(/.*<|>.*/g, "")}>`,
    `Received: from mail.example.net (mail.example.net [192.0.2.24])`,
    `\tby inbound-smtp.eu-west-1.amazonaws.com with SMTP id ${m.id.slice(3)};`,
    `\t${new Date(m.date).toUTCString()}`,
    `Authentication-Results: amazonses.com; spf=pass smtp.mailfrom=example.net;`,
    `\tdkim=pass header.d=example.net; dmarc=pass header.from=example.net`,
    `From: ${m.from}`,
    `To: ${m.to}`,
    `Subject: ${m.subject}`,
    `Date: ${new Date(m.date).toUTCString()}`,
    `Message-ID: <${m.id.toLowerCase()}@mail.example.net>`,
    `MIME-Version: 1.0`,
    `Content-Type: multipart/mixed; boundary="b1"`,
    ``,
    `--b1`,
    `Content-Type: multipart/alternative; boundary="b2"`,
    ``,
    `--b2`,
    `Content-Type: text/plain; charset=utf-8`,
    `Content-Transfer-Encoding: 7bit`,
    ``,
    `Hi Acme team,`,
    ``,
    `I think INV-2026-0139 was charged twice. Could you check?`,
    ``,
    `Thanks,`,
    `Morgan`,
    ``,
    `--b2`,
    `Content-Type: text/html; charset=utf-8`,
    `Content-Transfer-Encoding: base64`,
    ``,
    m.broken ? `PGRpdj5IaSBBY21lIHRlYW0sPC9kaXY+PGRpdj5JIHRoaW5rIElOVi0yMDI2LTAxMzkg*%$d2Fz` : `PGRpdj5IaSBBY21lIHRlYW0sPC9kaXY+PGRpdj5JIHRoaW5rIElOVi0yMDI2LTAxMzkgd2Fz`,
    `IGNoYXJnZWQgdHdpY2UuIENvdWxkIHlvdSBjaGVjaz88L2Rpdj4=`,
    ``,
    `--b2--`,
    ``,
    `--b1`,
    `Content-Type: application/pdf; name="INV-2026-0139.pdf"`,
    `Content-Disposition: attachment; filename="INV-2026-0139.pdf"`,
    `Content-Transfer-Encoding: base64`,
    ``,
    `JVBERi0xLjcKJcOkw7zDtsOfCjIgMCBvYmoKPDwvTGVuZ3RoIDMgMCBSL0ZpbHRlci9GbGF0ZURl`,
    `Y29kZT4+CnN0cmVhbQp4nCvkMlAwUDC1NNUzMVGwMDHUszRSKErlCtfiAgBEuQXqCmVuZHN0cmVh`,
    ``,
    `--b1--`,
    ``,
  ];
  return lines.join("\r\n");
}

function inboundEvents(m: S["Inbound"]): S["Event"][] {
  const t = new Date(m.received_at).getTime();
  const ev = (type: S["EventType"], dt: number, detail: string): S["Event"] => ({
    id: newId("ev_"), type, subject_type: "inbound", subject_id: m.id, created_at: iso(t + dt), detail, response: null,
  });
  const out = [ev("inbound.stored", 0, "Raw message stored before the 202 was sent")];
  if (m.error?.code === "parse_failed") out.push(ev("inbound.failed", 120, m.error.message));
  else if (m.status !== "dropped") out.push(ev("inbound.received", 120, `Pushed to POST /v1/inbound, ${(m.size_bytes / 1024).toFixed(1)} KB`));
  if (m.status === "routed") out.push(ev("inbound.routed", 300, `Routed by ${m.route ?? "default"}`));
  if (m.error?.code === "route_failed") out.push(ev("inbound.route_failed", 10_300, m.error.message));
  return out;
}

function makeInbound(store: ProjectStore, id: string, at: number, from: string, to: string, subject: string, kind: "ok" | "broken" | "route") {
  const raw = rawMessage({ from, to, subject, date: at, id, broken: kind === "broken" });
  const parts: S["MimePart"][] = [
    { path: "", content_type: "multipart/mixed", size_bytes: raw.length, depth: 0, filename: null, charset: null, error: null },
    { path: "1", content_type: "multipart/alternative", size_bytes: 612, depth: 1, filename: null, charset: null, error: null },
    { path: "1.1", content_type: "text/plain", size_bytes: 92, depth: 2, filename: null, charset: "utf-8", error: null },
    { path: "1.2", content_type: "text/html", size_bytes: 148, depth: 2, filename: null, charset: "utf-8", error: kind === "broken" ? "Invalid base64" : null },
    { path: "2", content_type: "application/pdf", size_bytes: 148_210, depth: 1, filename: "INV-2026-0139.pdf", charset: null, error: null },
  ];
  const headers = raw.split("\r\n\r\n")[0]?.replace(/\r\n\t/g, " ").split("\r\n").map((l) => {
    const i = l.indexOf(":");
    return { name: l.slice(0, i), value: l.slice(i + 1).trim() };
  }) ?? [];
  const m: S["Inbound"] = {
    id,
    status: kind === "ok" ? "routed" : "failed",
    source: "push",
    from,
    to: [to],
    cc: [],
    recipients: [to],
    subject,
    date: iso(at),
    size_bytes: Buffer.byteLength(raw) + 148_210,
    received_at: iso(at),
    processed_at: iso(at + 1000),
    message_id: `<${id.toLowerCase()}@mail.example.net>`,
    in_reply_to: "",
    sha256: createHash("sha256").update(raw).digest("hex"),
    pusher_api_key_id: "key_7Hq2mPx4K9",
    pusher_api_key_name: "Billing app",
    pusher_ip: "192.0.2.24",
    auth: { spf: "pass", dkim: "pass", dmarc: "pass" },
    verdicts: { spam: "none", virus: "none" },
    parts,
    text: "Hi Acme team,\n\nI think INV-2026-0139 was charged twice. Could you check?\n\nThanks,\nMorgan\n",
    html: kind === "broken" ? "" : "<div>Hi Acme team,</div><div>I think INV-2026-0139 was charged twice. Could you check?</div>",
    headers,
    route: kind === "ok" ? (to.startsWith("support") ? "support-desk" : "billing-replies") : null,
    raw_retention_days: 90,
    raw_present: true,
    error:
      kind === "broken"
        ? { code: "parse_failed", message: "Part 1.2 says it is base64 but contains characters base64 does not use, starting at byte 1,184.", part: "1.2" }
        : kind === "route"
          ? { code: "route_failed", message: "The route's endpoint did not answer within 10 s.", part: null }
          : null,
  };
  store.inbound.push(m);
  store.raw.set(id, raw);
  store.events.set(id, inboundEvents(m));
}

const addresses = (v: string) => v.split(",").map((a) => a.trim()).filter(Boolean);

const routeMailbox = (from: string): string => /<([^<>]+)>\s*$/.exec(from)?.[1]?.trim().toLowerCase() ?? from.trim().toLowerCase();

/** One rule's conditions against a message's fields — the mock mirror of
 *  the server's per-rule matcher. All present conditions must hold. */
function routeConditionMatches(
  r: S["InboundRoute"],
  who: string[],
  sender: string,
  subject: string,
  headers: { name: string; value: string }[],
): boolean {
  const c = r.conditions;
  const condRecipient = c.recipient?.toLowerCase();
  if (condRecipient && !who.some((x) => x.toLowerCase() === condRecipient)) return false;
  if (c.sender && sender !== c.sender.toLowerCase()) return false;
  if (c.sender_domain && sender.slice(sender.lastIndexOf("@") + 1) !== c.sender_domain.toLowerCase()) return false;
  if (c.subject_contains && !subject.toLowerCase().includes(c.subject_contains.toLowerCase())) return false;
  if (c.header) {
    const h = headers.find((x) => x.name.toLowerCase() === c.header?.name.toLowerCase());
    if (!h) return false;
    if (c.header.value_contains && !h.value.toLowerCase().includes(c.header.value_contains.toLowerCase())) return false;
  }
  return true;
}

/** Every enabled rule's verdict against a sample message, in evaluation
 *  order (position, then created_at, then id), plus the first match —
 *  the mock mirror of POST /v1/inbound-routes/test. */
export function evaluateInboundRoutes(
  store: ProjectStore,
  sample: { recipients: string[]; to: string[]; from: string; subject: string; headers: { name: string; value: string }[] },
): S["TestInboundRouteResult"] {
  const who = [...sample.recipients, ...sample.to];
  const sender = routeMailbox(sample.from);
  const enabled = [...store.inboundRoutes]
    .filter((r) => r.enabled)
    .toSorted((a, b) => a.position - b.position || a.created_at.localeCompare(b.created_at) || a.id.localeCompare(b.id));
  const evaluated = enabled.map((r) => ({
    rule_id: r.id,
    name: r.name,
    matched: routeConditionMatches(r, who, sender, sample.subject, sample.headers),
  }));
  const winner = enabled[evaluated.findIndex((e) => e.matched)];
  return {
    matched_rule_id: winner?.id ?? null,
    action: winner?.action ?? null,
    evaluated,
  };
}

/** First enabled routing rule matching this message, in evaluation order
 *  (position, then created_at, then id) — the mock mirror of the server's
 *  first-match evaluation. Webhook enqueueing is not observable here
 *  beyond the recorded rule; drop is visible as the dropped status. */
function matchInboundRoute(store: ProjectStore, m: S["Inbound"]): S["InboundRoute"] | undefined {
  const result = evaluateInboundRoutes(store, {
    recipients: m.recipients,
    to: m.to,
    from: m.from,
    subject: m.subject,
    headers: m.headers,
  });
  return result.matched_rule_id ? store.inboundRoutes.find((r) => r.id === result.matched_rule_id) : undefined;
}

/** A pushed raw message (POST /v1/inbound): stored byte for byte, headers
 *  parsed for the list and detail views, inbound.received recorded so the
 *  SSE tail emits it like the real server. */
export function acceptInbound(store: ProjectStore, raw: string, rcptTo: string) {
  const id = newId("in_");
  const at = Date.now();
  const headers = raw.split(/\r\n\r\n|\n\n/)[0]?.replace(/\r\n[ \t]/g, " ").replace(/\n[ \t]/g, " ").split(/\r\n|\n/).flatMap((line) => {
    const i = line.indexOf(":");
    return i > 0 ? [{ name: line.slice(0, i), value: line.slice(i + 1).trim() }] : [];
  }) ?? [];
  const header = (name: string) => headers.find((h) => h.name.toLowerCase() === name)?.value ?? "";
  const m: S["Inbound"] = {
    id,
    status: "routed",
    source: "push",
    from: header("from"),
    to: addresses(header("to")).length > 0 ? addresses(header("to")) : [rcptTo],
    cc: addresses(header("cc")),
    recipients: [rcptTo],
    subject: header("subject"),
    date: iso(at),
    size_bytes: Buffer.byteLength(raw),
    received_at: iso(at),
    message_id: header("message-id") || `<${id.toLowerCase()}@mail.example.net>`,
    in_reply_to: header("in-reply-to"),
    sha256: createHash("sha256").update(raw).digest("hex"),
    auth: { spf: "pass", dkim: "pass", dmarc: "pass" },
    verdicts: { spam: "none", virus: "none" },
    parts: [{ path: "", content_type: "text/plain", size_bytes: Buffer.byteLength(raw), depth: 0, filename: null, error: null }],
    text: raw.split(/\r\n\r\n|\n\n/).slice(1).join("\n\n"),
    html: "",
    headers,
    route: null,
    route_rule_id: null,
    raw_retention_days: 90,
    raw_present: true,
    error: null,
  };
  const matched = matchInboundRoute(store, m);
  if (matched) {
    m.route_rule_id = matched.id;
    m.route = matched.id;
    if (matched.action === "drop") m.status = "dropped";
  }
  store.inbound.push(m);
  store.raw.set(id, raw);
  store.events.set(id, inboundEvents(m));
  store.inbound.sort((a, b) => b.received_at.localeCompare(a.received_at));
  return m;
}

function seedInboundAddresses(store: ProjectStore) {
  const activeExpires = iso(T0 + 45 * MIN);
  const expiredAt = iso(T0 - 20 * MIN);
  store.inboundAddresses = [
    { id: "in_a_2xK9fQ7mRw4k", address: "invoices@in.acme.test", created_at: iso(T0 - 10 * DAY), expires_at: null, expired: false },
    { id: "in_a_2xK9fQ7mRw4l", address: "agent-6f3d2a9c4b8e1f7a5c0d@in.acme.test", created_at: iso(T0 - 15 * MIN), expires_at: activeExpires, expired: false },
    { id: "in_a_2xK9fQ7mRw4m", address: "agent-9b8c7d6e5f4a3b2c1d0e@in.acme.test", created_at: iso(T0 - 80 * MIN), expires_at: expiredAt, expired: true },
  ];
}

function seedInbound(store: ProjectStore) {
  makeInbound(store, "in_5Tg8wQ2nHk3c", T0 - 47 * MIN, "Morgan Diaz <morgan.diaz@example.net>", "billing@in.acme.test", "Re: Invoice INV-2026-0139", "broken");
  // Pinned swept inbound: raw nulled by the retention sweeper after 90 days.
  makeInbound(store, "in_5Tg8wQ2nHk3d", T0 - 120 * DAY, "Morgan Diaz <morgan.diaz@example.net>", "billing@in.acme.test", "Re: Invoice INV-2026-0101", "ok");
  const sweptIn = store.inbound.find((m) => m.id === "in_5Tg8wQ2nHk3d");
  if (sweptIn) sweptIn.raw_present = false;
  // Pinned routing rules: narrow conditions no seeded or e2e message matches.
  store.inboundRoutes.push(
    {
      id: "inr_SeedRoute1A", position: 0, enabled: true, name: "Seeded store rule",
      conditions: { sender_domain: "seeded.invalid" }, action: "store", action_config: {},
      created_at: iso(T0 - 3 * DAY), updated_at: iso(T0 - 3 * DAY),
    },
    {
      id: "inr_SeedRoute2B", position: 1, enabled: false, name: "Seeded drop rule",
      conditions: { subject_contains: "seeded-route-never-matches" }, action: "drop", action_config: {},
      created_at: iso(T0 - 2 * DAY), updated_at: iso(T0 - 2 * DAY),
    },
  );
  makeInbound(store, newId("in_"), T0 - 3 * HOUR - 12 * MIN, "Riley Chen <riley.chen@example.org>", "support@in.acme.test", "Can I change my billing email?", "route");
  const subjects = ["Re: Your invoice is ready", "Question about my plan", "Re: Payment received", "Update card details", "Re: Reset your password", "VAT number on invoices"];
  for (let k = 0; k < 34; k++) {
    const who = pick(FIRST);
    const name = who.split(".").map((s) => s[0]?.toUpperCase() + s.slice(1)).join(" ");
    makeInbound(store, newId("in_"), T0 - (k + 1) * 37 * MIN - Math.floor(rand() * 20 * MIN), `${name} <${who}@${pick(HOSTS)}>`, pick(["support@in.acme.test", "billing@in.acme.test"]), pick(subjects), "ok");
  }
  store.inbound.sort((a, b) => b.received_at.localeCompare(a.received_at));
}

export function reprocess(store: ProjectStore, m: S["Inbound"]) {
  const now = Date.now();
  const ev = (type: S["EventType"], dt: number, detail: string): S["Event"] => ({
    id: newId("ev_"), type, subject_type: "inbound", subject_id: m.id, created_at: iso(now + dt), detail, response: null,
  });
  const list = store.events.get(m.id) ?? [];
  if (m.error?.code === "parse_failed") {
    // The stored bytes are still malformed: reprocessing fails the same way.
    list.push(ev("inbound.failed", 0, `Reprocessed: ${m.error.message}`));
  } else {
    m.status = "routed";
    m.route = "support-desk";
    m.error = null;
    list.push(ev("inbound.received", 0, "Reprocessed successfully"), ev("inbound.routed", 200, "Routed by support-desk"));
  }
  store.events.set(m.id, list);
  return m;
}

export function bulkReprocess(store: ProjectStore, status: S["InboundStatus"]) {
  const matching = store.inbound
    .filter((m) => m.status === status)
    .toSorted((a, b) => a.received_at.localeCompare(b.received_at));
  const results = matching.slice(0, 100).map((m) => reprocess(store, m));
  return { matched: matching.length, results };
}

// ---------- Domains ----------
function recordsFor(name: string, sending: boolean, receiving: boolean): S["DnsRecord"][] {
  if (sending) {
    return [
      { purpose: "SPF sender policy", type: "TXT", host: name, value: "v=spf1 include:amazonses.com ~all", required: true, state: "found", found: null },
      { purpose: "DMARC policy", type: "TXT", host: `_dmarc.${name}`, value: `v=DMARC1; p=quarantine; rua=mailto:postmaster@${name}`, required: false, state: "found", found: null },
    ];
  }
  if (receiving) {
    return [{ purpose: "Inbound mail", type: "MX", host: name, value: "10 inbound-smtp.eu-west-1.amazonaws.com", required: true, state: "found", found: null }];
  }
  return [];
}

/** The SES control plane owns the records herald cannot derive over SMTP. */
export function domainInstructions(d: S["Domain"]): string[] {
  if (d.provider !== "ses" || !d.sending) return [];
  const region = d.region ? ` in the ${d.region} region` : "";
  return [
    `Create or open the ${d.name} domain identity in Amazon SES${region} with Easy DKIM, then publish the three CNAME records SES shows. herald cannot know their tokens or hosted zone because it uses the SES SMTP interface and does not call the AWS control plane.`,
    "SES verifies the domain when it detects those CNAME records and signs accepted mail itself; herald does not add a DKIM signature for SES.",
  ];
}

function makeDomain(store: ProjectStore, name: string, created: number, opts: { sending?: boolean; receiving?: boolean; missing?: number[]; dmarcFound?: string; region?: string; providerId?: string; mtaStsMode?: S["Domain"]["mta_sts_mode"] }) {
  const sending = opts.sending ?? !(opts.receiving ?? false);
  const receiving = opts.receiving ?? false;
  const recs = recordsFor(name, sending, receiving);
  for (const i of opts.missing ?? []) {
    const r = recs[i];
    if (r) r.state = "missing";
  }
  const dmarc = recs.find((r) => r.purpose === "DMARC policy");
  if (dmarc && opts.dmarcFound) {
    dmarc.state = "mismatch";
    dmarc.found = opts.dmarcFound;
  }
  const d: S["Domain"] = {
    id: newId("dom_"),
    name,
    status: "verified",
    sending,
    receiving,
    provider: sending ? "ses" : null,
    provider_id: opts.providerId ?? null,
    provider_chain: [],
    region: sending ? (opts.region ?? "eu-west-1") : null,
    records_required: 0,
    records_found: 0,
    dkim_selector: null,
    dkim_public_key: null,
    checked_at: iso(T0 - 40_000),
    blocklisted: [],
    blocklist_checked_at: null,
    mta_sts_mode: opts.mtaStsMode ?? "off",
    created_at: iso(created),
  };
  store.domains.push(d);
  store.records.set(d.id, recs);
  recount(d, recs);
  const evType: S["EventType"] = d.status === "verified" ? "domain.verified" : "domain.failed";
  const evDetail = d.status === "verified" ? "The required DNS records were found" : "The required DNS records were not all found";
  store.events.set(d.id, [{ id: newId("ev_"), type: evType, subject_type: "domain", subject_id: d.id, created_at: iso(created + 60_000), detail: evDetail, response: null }]);
  return d;
}

function recount(d: S["Domain"], recs: S["DnsRecord"][]) {
  const req = recs.filter((r) => r.required);
  d.records_required = req.length;
  d.records_found = req.filter((r) => r.state === "found").length;
  d.status = d.records_found === d.records_required ? "verified" : "pending";
}

/** Domains added at runtime publish one record every few seconds, so the setup flow completes. */
export function checkDns(store: ProjectStore, d: S["Domain"]) {
  const recs = store.records.get(d.id) ?? [];
  const born = store.dnsClock.get(d.id);
  if (born !== undefined) {
    const elapsed = (Date.now() - born) / 1000;
    recs.forEach((r, i) => {
      r.state = elapsed > 6 + i * 5 ? "found" : "missing";
    });
  }
  d.checked_at = iso(Date.now());
  recount(d, recs);
  return { domain: d, records: recs, instructions: domainInstructions(d) };
}

export function addDomain(store: ProjectStore, name: string, region?: string, opts?: { sending?: boolean; receiving?: boolean }) {
  const sending = opts?.sending ?? true;
  const receiving = opts?.receiving ?? true;
  const d = makeDomain(store, name, Date.now(), { sending, receiving, missing: sending ? [0, 1] : [], region });
  if (sending) store.dnsClock.set(d.id, Date.now());
  checkDns(store, d);
  return d;
}

// ---------- Providers ----------
export const SES_PROVIDER_ID = "pv_7SesAcme01xY";
export const SMTP_PROVIDER_ID = "pv_3SmtpRelay9Qw";

function seedProviders(store: ProjectStore) {
  store.providers.push(
    {
      id: SES_PROVIDER_ID,
      name: "Amazon SES (eu-west-1)",
      type: "ses",
      region: "eu-west-1",
      host: null,
      port: null,
      security: null,
      helo: null,
      credentials_set: true,
      created_at: iso(T0 - 200 * DAY),
      updated_at: iso(T0 - 30 * DAY),
    },
    {
      id: SMTP_PROVIDER_ID,
      name: "Local relay",
      type: "smtp",
      region: null,
      host: "relay.example.net",
      port: 587,
      security: "starttls",
      helo: "mail.acme.test",
      credentials_set: true,
      created_at: iso(T0 - 60 * DAY),
      updated_at: iso(T0 - 12 * DAY),
    },
  );
  store.providerCreds.set(SES_PROVIDER_ID, { access_key_id: "AKIAEXAMPLEMOCK", secret_access_key: "mock-secret" });
  store.providerCreds.set(SMTP_PROVIDER_ID, { username: "relay-user", password: "mock-password" });
  store.warmupSchedules.push({
    id: "wus_SeedDirect01",
    scope: "domain",
    target: "example.com",
    start_date: iso(T0 - 2 * DAY).slice(0, 10),
    initial_cap: 25,
    daily_increment: 25,
    max_cap: 500,
    enabled: true,
    today_used: 12,
    today_cap: 75,
    created_at: iso(T0 - 2 * DAY),
    updated_at: iso(T0 - 2 * DAY),
  });
}

// ---------- Inbound sources ----------
export const PUSH_SOURCE_ID = "src_7PushAcme01xY";
export const IMAP_SOURCE_ID = "src_5ImapBox9Qw2";

function seedInboundSources(store: ProjectStore) {
  store.inboundSources.push(
    {
      id: PUSH_SOURCE_ID,
      name: "Cloudflare Worker push",
      type: "push",
      domain_id: null,
      enabled: true,
      host: null,
      port: null,
      username: null,
      credentials_set: false,
      token_prefix: "ins_Ab3d",
      cursor: "",
      last_used_at: iso(T0 - 2 * HOUR),
      created_at: iso(T0 - 90 * DAY),
      updated_at: iso(T0 - 2 * HOUR),
    },
    {
      id: IMAP_SOURCE_ID,
      name: "Support mailbox",
      type: "imap",
      domain_id: null,
      enabled: true,
      host: "imap.example.net",
      port: 993,
      username: "support@acme.test",
      credentials_set: true,
      token_prefix: null,
      cursor: "uid:4182",
      last_used_at: iso(T0 - DAY),
      created_at: iso(T0 - 60 * DAY),
      updated_at: iso(T0 - DAY),
    },
  );
  store.inboundSourceCreds.set(IMAP_SOURCE_ID, { password: "mock-mailbox-password" });
}

// ---------- API keys ----------
function seedApiKeys(store: ProjectStore) {
  store.apiKeys.push(
    {
      id: "key_7Qp2Lm9Xw4Ra",
      name: "Production sender",
      prefix: "hk_live_7Qm2",
      mode: "live",
      
      scopes: ["send"],
      created_at: iso(T0 - 90 * DAY),
      last_used_at: iso(T0 - 4 * MIN),
      last_mcp_at: iso(T0 - 12 * MIN),
      revoked_at: null,
    },
    {
      id: newId("key_"),
      name: "Inbound pusher",
      prefix: "hk_live_Mx41",
      mode: "live",
      
      scopes: ["inbound"],
      created_at: iso(T0 - 60 * DAY),
      last_used_at: iso(T0 - 2 * HOUR),
      last_mcp_at: iso(T0 - 3 * HOUR),
      revoked_at: null,
    },
    {
      id: newId("key_"),
      name: "Legacy export reader",
      prefix: "hk_live_Zx8q",
      mode: "live",
      
      scopes: ["read"],
      created_at: iso(T0 - 200 * DAY),
      last_used_at: iso(T0 - 96 * DAY),
      last_mcp_at: null,
      revoked_at: null,
    },
    {
      id: newId("key_"),
      name: "Old worker",
      prefix: "hk_live_Qa52",
      mode: "live",
      
      scopes: ["send", "read"],
      created_at: iso(T0 - 180 * DAY),
      last_used_at: iso(T0 - 40 * DAY),
      last_mcp_at: null,
      revoked_at: iso(T0 - 30 * DAY),
    },
  );
}

// ---------- Webhooks ----------
function seedWebhooks(store: ProjectStore) {
  const failingSince = T0 - 2 * HOUR - 14 * MIN;
  const billing: S["WebhookEndpoint"] = {
    id: "we_4kP9sLm2Qx7v",
    url: "https://billing.acme.test/hooks/herald",
    description: "Billing app",
    events: ["email.*"],
    payload_format: "herald",
    status: "failing",
    failing_since: iso(failingSince),
    disable_at: iso(failingSince + 5 * DAY),
    waiting: 37,
    created_at: iso(T0 - 90 * DAY),
  };
  const analytics: S["WebhookEndpoint"] = {
    id: newId("we_"),
    url: "https://analytics.acme.test/ingest/herald",
    description: "Analytics sink",
    events: ["email.delivered", "email.bounced", "email.complained"],
    payload_format: "herald",
    status: "enabled",
    failing_since: null,
    disable_at: null,
    waiting: 0,
    created_at: iso(T0 - 40 * DAY),
  };
  store.endpoints.push(billing, analytics);
  const types = ["email.delivered", "email.sent", "email.queued", "email.bounced"];
  for (const ep of [billing, analytics]) {
    for (let k = 0; k < 96; k++) {
      const at = T0 - k * 15 * MIN - Math.floor(rand() * 4 * MIN);
      const down = ep === billing && at > failingSince;
      const blip = !down && rand() < 0.03;
      const n = down ? Math.min(4, 1 + Math.floor((T0 - at) / (35 * MIN))) : blip ? 2 : 1;
      const attempts: S["DeliveryAttempt"][] = Array.from({ length: n }, (_, i) => {
        const last = i === n - 1;
        const ok = !down && (last || !blip);
        return {
          n: i + 1,
          at: iso(at + i * Math.min(2 ** i * 30_000, 3_600_000)),
          status_code: ok ? 200 : down ? 502 : 503,
          duration_ms: ok ? 80 + Math.floor(rand() * 180) : down ? 30_000 : 1200,
          error: ok ? null : down ? "502 Bad Gateway" : "503 Service Unavailable",
        };
      });
      const type = pick(types);
      store.deliveries.push({
        id: newId("wd_"),
        endpoint_id: ep.id,
        event_id: newId("ev_"),
        event_type: type,
        status: down ? "retrying" : "delivered",
        attempts,
        max_attempts: 8,
        next_attempt_at: down ? iso(T0 + (8 + k) * MIN) : null,
        created_at: iso(at),
        updated_at: iso(at),
        request_body: JSON.stringify({ type, created_at: iso(at), data: { email_id: "em_2xK9fQ7mRw4k", to: ["jordan.lee@example.com"], tags: { invoice: "INV-2026-0142" } } }, null, 2),
        response_body: down ? "<html><head><title>502 Bad Gateway</title></head><body><center><h1>502 Bad Gateway</h1></center></body></html>" : '{"ok":true}',
      });
    }
  }
  // One delivery tied to a real seeded event (the pinned email's bounce),
  // so the Event log inspector can link an event to its deliveries.
  const bounced = (store.events.get("em_2xK9fQ7mRw4k") ?? []).find((e) => e.type === "email.bounced");
  if (bounced) {
    store.deliveries.push({
      id: newId("wd_"),
      endpoint_id: billing.id,
      event_id: bounced.id,
      event_type: bounced.type,
      status: "delivered",
      attempts: [{ n: 1, at: iso(new Date(bounced.created_at).getTime() + 60_000), status_code: 200, duration_ms: 120, error: null }],
      max_attempts: 8,
      next_attempt_at: null,
      created_at: bounced.created_at,
      updated_at: bounced.created_at,
      request_body: JSON.stringify({ type: bounced.type, data: { event_id: bounced.id, subject_type: bounced.subject_type, subject_id: bounced.subject_id } }, null, 2),
      response_body: '{"ok":true}',
    });
  }
  store.deliveries.sort((a, b) => b.created_at.localeCompare(a.created_at));
}

/** One more attempt, now. The failing endpoint still answers 502. */
export function attempt(store: ProjectStore, d: S["WebhookDelivery"]) {
  const ep = store.endpoints.find((e) => e.id === d.endpoint_id);
  const ok = ep?.status !== "failing";
  d.attempts.push({
    n: d.attempts.length + 1,
    at: iso(Date.now()),
    status_code: ok ? 200 : 502,
    duration_ms: ok ? 120 : 30_000,
    error: ok ? null : "502 Bad Gateway",
  });
  d.status = ok ? "delivered" : d.attempts.length >= (d.max_attempts ?? 8) ? "failed" : "retrying";
  d.next_attempt_at = ok ? null : iso(Date.now() + 15 * MIN);
  d.updated_at = iso(Date.now());
  d.response_body = ok ? '{"ok":true}' : "<html><head><title>502 Bad Gateway</title></head></html>";
  return d;
}

export function testDelivery(store: ProjectStore, ep: S["WebhookEndpoint"]) {
  const now = Date.now();
  const d: S["WebhookDelivery"] = {
    id: newId("wd_"),
    endpoint_id: ep.id,
    event_id: newId("ev_"),
    event_type: "webhook.test",
    status: "pending",
    attempts: [],
    max_attempts: 8,
    next_attempt_at: null,
    created_at: iso(now),
    updated_at: iso(now),
    request_body: JSON.stringify({ type: "webhook.test", created_at: iso(now), data: {} }, null, 2),
    response_body: null,
  };
  attempt(store, d);
  store.deliveries.unshift(d);
  return d;
}

// ---------- Templates ----------
// Mirrors internal/render: {{name}} HTML-escapes in the html part and inserts
// raw in subject/text, {{{name}}} is always raw, every placeholder needs a
// value, and a stray {{ is malformed. Flat strings only.

export interface TemplateVersionRecord {
  version: number;
  subject: string;
  format: "html" | "mjml";
  html: string | null;
  text: string | null;
  blocks: S["TemplateBlock"][] | null;
  variables: string[];
  created_at: string;
}

export interface TemplateRecord {
  id: string;
  name: string;
  created_at: string;
  versions: TemplateVersionRecord[];
}

const PLACEHOLDER = /\{\{\{\s*([A-Za-z_][A-Za-z0-9_]*)\s*\}\}\}|\{\{\s*([A-Za-z_][A-Za-z0-9_]*)\s*\}\}/g;

/** Placeholder names across the parts, in first-use order, deduplicated. */
export function templateVariables(parts: readonly (string | null | undefined)[]): string[] {
  const out: string[] = [];
  for (const part of parts) {
    if (!part) continue;
    for (const m of part.matchAll(PLACEHOLDER)) {
      const name = m[1] ?? m[2] ?? "";
      if (!out.includes(name)) out.push(name);
    }
  }
  return out;
}

/** True when a part holds a {{ or {{{ that is not a complete placeholder. */
export function malformedTemplate(parts: readonly (string | null | undefined)[]): boolean {
  for (const part of parts) {
    if (!part) continue;
    const tripleStarts = new Set<number>();
    for (const m of part.matchAll(PLACEHOLDER)) {
      if (part.startsWith("{{{", m.index)) tripleStarts.add(m.index);
    }
    for (let i = 0; i + 3 <= part.length; i++) {
      if (part.startsWith("{{{", i) && !tripleStarts.has(i)) return true;
    }
    if (part.replace(PLACEHOLDER, "").includes("{{")) return true;
  }
  return false;
}

export class MissingVariables extends Error {
  readonly names: string[];
  constructor(names: string[]) {
    super(`missing values for variables: ${names.join(", ")}`);
    this.names = names;
  }
}

const escapeHtml = (s: string) =>
  s.replaceAll("&", "&amp;").replaceAll("<", "&lt;").replaceAll(">", "&gt;").replaceAll('"', "&#34;").replaceAll("'", "&#39;");

function substitute(s: string, vars: Record<string, string>, escape: boolean): string {
  return s.replace(PLACEHOLDER, (_m, raw: string | undefined, named: string | undefined) => {
    const name = raw ?? named ?? "";
    const v = vars[name] ?? "";
    return escape && raw === undefined ? escapeHtml(v) : v;
  });
}

export interface RenderedParts {
  subject: string;
  html: string | null;
  text: string | null;
  variables: string[];
}

/** Render one version's parts, or throw MissingVariables naming the gaps. */
export function renderTemplateParts(
  input: { subject: string; html: string | null; text: string | null },
  vars: Record<string, string>,
): RenderedParts {
  const used = templateVariables([input.subject, input.html, input.text]);
  const missing = used.filter((n) => !(n in vars));
  if (missing.length > 0) throw new MissingVariables(missing);
  return {
    subject: substitute(input.subject, vars, false),
    html: input.html === null ? null : substitute(input.html, vars, true),
    text: input.text === null ? null : substitute(input.text, vars, false),
    variables: used,
  };
}

export function templateSummary(t: TemplateRecord): S["TemplateSummary"] {
  const cur = t.versions[0];
  if (!cur) throw new Error(`template ${t.id} has no versions`);
  return {
    id: t.id,
    name: t.name,
    version: cur.version,
    subject: cur.subject,
    format: cur.format,
    variables: cur.variables,
    created_at: t.created_at,
    updated_at: cur.created_at,
  };
}

export function templateOut(t: TemplateRecord): S["Template"] {
  const cur = t.versions[0];
  if (!cur) throw new Error(`template ${t.id} has no versions`);
  return { ...templateSummary(t), html: cur.html, text: cur.text, blocks: cur.blocks };
}

/** The current version (version 0) or a pinned one; undefined when absent. */
export function templateVersion(t: TemplateRecord, version: number): TemplateVersionRecord | undefined {
  return version === 0 ? t.versions[0] : t.versions.find((v) => v.version === version);
}

function seedTemplates(store: ProjectStore) {
  const invoiceV1 = {
    subject: "Your invoice {{invoice}} is ready",
    html: `<!doctype html><html><body style="font-family:Inter,Arial,sans-serif;color:#111;margin:0;padding:32px"><h1 style="font-size:20px;margin:0 0 12px">Your invoice {{invoice}} is ready</h1><p style="margin:0 0 16px;color:#5c5c5c">Hi, your invoice {{invoice}} for {{{amount_due}}} is ready. It is due on {{due_date}}.</p><p style="margin:0;color:#6b6b6b;font-size:13px">Acme Billing, 1 Example Street</p></body></html>`,
    text: "Hi, your invoice {{invoice}} for {{amount_due}} is ready. It is due on {{due_date}}.\n\nAcme Billing, 1 Example Street",
  };
  const invoiceV2 = {
    ...invoiceV1,
    html: invoiceV1.html.replace(
      "<p style=\"margin:0 0 16px;color:#5c5c5c\">Hi,",
      "<p style=\"margin:0 0 16px;color:#5c5c5c\">Hello,",
    ),
    text: invoiceV1.text.replace("Hi,", "Hello,"),
  };
  const mk = (v: typeof invoiceV1, version: number, at: number): TemplateVersionRecord => ({
    version,
    subject: v.subject,
    format: "html",
    html: v.html,
    text: v.text,
    blocks: null,
    variables: templateVariables([v.subject, v.html, v.text]),
    created_at: iso(at),
  });
  store.templates.push(
    {
      id: "tp_invoiceReady1",
      name: "invoice-ready",
      created_at: iso(T0 - 60 * DAY),
      versions: [mk(invoiceV2, 2, T0 - 3 * DAY), mk(invoiceV1, 1, T0 - 60 * DAY)],
    },
    {
      id: "tp_welcomeAcme01",
      name: "welcome",
      created_at: iso(T0 - 30 * DAY),
      versions: [
        {
          version: 1,
          subject: "Welcome to Acme Billing",
          format: "html",
          html: null,
          text: "Hi {{name}},\n\nWelcome aboard. Your workspace is ready.\n\nAcme Billing",
          blocks: null,
          variables: ["name"],
          created_at: iso(T0 - 30 * DAY),
        },
      ],
    },
    {
      id: "tp_resetPass001",
      name: "password-reset",
      created_at: iso(T0 - 12 * DAY),
      versions: [
        {
          version: 1,
          subject: "Reset your password",
          format: "html",
          html: `<!doctype html><html><body style="font-family:Inter,Arial,sans-serif;color:#111;margin:0;padding:32px"><p style="margin:0 0 16px">Reset your password:</p><p style="margin:0"><a href="{{{reset_url}}}">Choose a new password</a></p></body></html>`,
          text: "Reset your password: {{reset_url}}\n\nIf you did not ask for this, ignore this email.",
          blocks: null,
          variables: ["reset_url"],
          created_at: iso(T0 - 12 * DAY),
        },
      ],
    },
  );
}

// ---------- Projects ----------
function emptyStore(project: S["Project"], createdAt: string): ProjectStore {
  return {
    project,
    created_at: createdAt,
    emails: [],
    events: new Map(),
    inbound: [],
    raw: new Map(),
    domains: [],
    records: new Map(),
    dnsClock: new Map(),
    healthChecks: new Map(),
    endpoints: [],
    deliveries: [],
    providers: [],
    warmupSchedules: [],
    smsSenders: [],
    smsMessages: [],
    smsInboundMessages: [],
    smsTemplates: [],
    smsBroadcasts: [],
    pushSubscriptions: [],
    pushMessages: [],
    pushSenders: [],
    voiceSenders: [],
    voiceCalls: [],
    voiceInbound: [],
    voiceIdempotency: new Map(),
    verifications: [],
    smsDeviceTokens: new Map(),
    providerCreds: new Map(),
    inboundSources: [],
    inboundRoutes: [],
    inboundAddresses: [],
    dmarc: [],
    tlsrpt: [],
    inboundSourceCreds: new Map(),
    templates: [],
    suppressions: [],
    contacts: [],
    apiKeys: [],
    idempotency: new Map(),
    extraRecipients: new Map(),
    outcomes: new Map(),
    thresholds: { bounce_rate: 0.02, complaint_rate: 0.001, min_sample_size: 50, alert_emails: [], alert_webhook_url: "" },
    campaign: defaultCampaignSettings(),
    usageLimits: { monthly_message_limit: 0, sms_daily_limit: 0, voice_daily_limit: 0, usage_alert_percent: 0 },
    retention: { inbound_days: 90, outbound_days: 30 },
    tracking: { tracking_enabled: false, tracking_open: false, tracking_click: false, tracking_plaintext: false, tracking_metadata: false, tracking_require_consent: false, tracking_domain: null, tracking_domain_status: "unset", tracking_domain_checked_at: null, tracking_target_host: "mail.example.com" },
    trackingLinks: [],
    deliverabilityReports: [],
    domainTracking: new Map(),
    members: [],
    invites: [],
    inviteTokens: new Map(),
    rateLimits: { slug: project.slug, key_per_minute: null, project_per_minute: null },
    auditLog: [],
    costEntries: [],
    senders: [],
    record: { id: project.id, slug: project.slug, name: project.name, default_provider_id: null, brand_color: null, brand_name: null, created_at: iso(T0 - 30 * DAY) },
    subscriptions: [],
    topics: [],
    segments: [],
    broadcasts: [],
    broadcastSends: [],
    triggers: [],
  };
}

// ---------- Suppressions ----------
function seedSuppressions(store: ProjectStore) {
  store.suppressions.push(
    {
      id: "sup_2xK9fQ7mRw4k",
      type: "bounce",
      address: "jordan.lee@example.com",
      domain: null,
      reason: "550 5.1.1: the receiving server says the mailbox does not exist",
      notes: "Created after the recipient permanently rejected invoice INV-2026-0142.",
      created_at: iso(T0 - 2 * HOUR - 5 * MIN),
    },
    {
      id: newId("sup_"),
      type: "complaint",
      address: "casey.nguyen@example.net",
      domain: null,
      reason: "The recipient marked invoice mail as spam",
      notes: null,
      created_at: iso(T0 - 6 * DAY),
    },
    {
      id: newId("sup_"),
      type: "manual",
      address: null,
      domain: "inactive.example",
      reason: "Legacy customer domain no longer receives mail",
      notes: "Imported from the old provider before cutover.",
      created_at: iso(T0 - 18 * DAY),
    },
    {
      id: newId("sup_"),
      type: "manual",
      address: "postmaster@example.com",
      domain: null,
      reason: "Role address was imported by mistake",
      notes: null,
      created_at: iso(T0 - 24 * DAY),
    },
  );
}

// ---------- Audience (v0.3) ----------

function deepEq(a: unknown, b: unknown): boolean {
  if (a === b) return true;
  if (typeof a !== "object" || typeof b !== "object" || a === null || b === null) return false;
  if (Array.isArray(a) || Array.isArray(b)) {
    return Array.isArray(a) && Array.isArray(b) && a.length === b.length && a.every((v, i) => deepEq(v, b[i]));
  }
  const ak = Object.keys(a).toSorted();
  const bk = Object.keys(b).toSorted();
  return ak.length === bk.length && ak.every((k, i) => k === bk[i] && deepEq(Reflect.get(a, k), Reflect.get(b, k)));
}

/** Segment matching, mirroring segmentWhere in internal/store/audience.go. */
export function matchesSegment(store: ProjectStore, contact: S["Contact"], def: S["SegmentDefinition"]): boolean {
  if (def.email_contains && !contact.email_address.toLowerCase().includes(def.email_contains.toLowerCase())) return false;
  for (const [key, cond] of Object.entries(def.properties ?? {})) {
    const has = key in contact.properties;
    if ("equals" in cond && cond.equals !== undefined) {
      if (!has || !deepEq(contact.properties[key], cond.equals)) return false;
    } else if (cond.exists !== undefined) {
      if (cond.exists !== has) return false;
    }
  }
  if (def.topic) {
    const sub = store.subscriptions.find((s) => s.contact_id === contact.id && s.topic_id === def.topic?.topic_id);
    if (!sub || sub.status !== def.topic.status) return false;
  }
  if (def.event) {
    // Mirrors segmentWhere's event EXISTS: directly on the contact, or on an
    // email sent to this address; bot-flagged opens/clicks never count.
    const type = def.event.type;
    const cutoff = def.event.within_days !== undefined ? Date.now() - def.event.within_days * DAY : null;
    const emailIds = store.emails.filter((e) => e.to.some((t) => t.toLowerCase() === contact.email_address.toLowerCase())).map((e) => e.id);
    const evs = [...(store.events.get(contact.id) ?? []), ...emailIds.flatMap((id) => store.events.get(id) ?? [])];
    const isEngagement = type === "email.opened" || type === "email.clicked";
    const ok = evs.some((ev) => {
      if (ev.type !== type) return false;
      if (cutoff !== null && new Date(ev.created_at).getTime() <= cutoff) return false;
      if (isEngagement) {
        // SAFETY: mock events may carry a bot flag in data, which the generated Event type does not model.
        const data = (ev as { data?: { bot?: unknown } }).data;
        if (data?.bot === true || data?.bot === "true") return false;
      }
      return true;
    });
    if (!ok) return false;
  }
  return true;
}

export function segmentMatches(store: ProjectStore, def: S["SegmentDefinition"]): S["Contact"][] {
  return store.contacts.filter((c) => matchesSegment(store, c, def)).toSorted((a, b) => b.created_at.localeCompare(a.created_at) || b.id.localeCompare(a.id));
}

export function segmentOut(store: ProjectStore, seg: S["Segment"]): S["Segment"] {
  return { ...seg, contact_count: segmentMatches(store, seg.definition).length };
}

export interface BroadcastStats {
  recipient_count: number;
  suppressed_count: number;
  failed_count: number;
  pending_count: number;
  sent_count: number;
  delivered_count: number;
  bounced_count: number;
  complained_count: number;
  unsubscribed_count: number;
  opened_count: number;
  clicked_count: number;
  unique_opened_count: number;
  unique_clicked_count: number;
}

/** Live stats derived from the broadcast's sends and their emails, as in broadcastStats. */
export function broadcastStatsOf(store: ProjectStore, broadcastId: string): BroadcastStats {
  const st: BroadcastStats = { recipient_count: 0, suppressed_count: 0, failed_count: 0, pending_count: 0, sent_count: 0, delivered_count: 0, bounced_count: 0, complained_count: 0, unsubscribed_count: 0, opened_count: 0, clicked_count: 0, unique_opened_count: 0, unique_clicked_count: 0 };
  const sends = store.broadcastSends.filter((s) => s.broadcast_id === broadcastId);
  const unsubscribedIds = new Set(
    sends.map((s) => s.contact_id).filter((cid) => store.subscriptions.some((sub) => sub.contact_id === cid && sub.status === "unsubscribed")),
  );
  st.unsubscribed_count = unsubscribedIds.size;
  for (const send of sends) {
    if (send.email_id) {
      for (const ev of store.events.get(send.email_id) ?? []) {
        const evType: string = ev.type;
        if (evType !== "email.opened" && evType !== "email.clicked") continue;
        // SAFETY: mock events may carry a bot flag in data, which the generated Event type does not model.
        const data = (ev as { data?: { bot?: unknown } }).data;
        if (data?.bot === true || data?.bot === "true") continue;
        if (evType === "email.opened") st.opened_count += 1;
        else st.clicked_count += 1;
      }
    }
  }
  for (const send of sends) {
    st.recipient_count += 1;
    if (send.status === "suppressed") st.suppressed_count += 1;
    else if (send.status === "failed") st.failed_count += 1;
    else {
      const e = send.email_id ? store.emails.find((x) => x.id === send.email_id) : undefined;
      const status = e ? settle(store, e).status : "queued";
      if (status === "sent") st.sent_count += 1;
      else if (status === "delivered") st.delivered_count += 1;
      else if (status === "bounced") st.bounced_count += 1;
      else if (status === "complained") st.complained_count += 1;
      else st.pending_count += 1;
    }
  }
  return st;
}

export function broadcastOut(store: ProjectStore, b: S["Broadcast"]): S["Broadcast"] {
  return { utm: null, throttle_per_hour: null, pause_reason: null, ...b, ...(pinnedStats(b.id) ?? broadcastStatsOf(store, b.id)) };
}

/** Segment conditions intersected with an explicit topic subscription. */
export function broadcastAudience(store: ProjectStore, segmentId: string | null | undefined, topicId: string | null | undefined): S["Contact"][] {
  const seg = segmentId ? store.segments.find((s) => s.id === segmentId) : undefined;
  return store.contacts.filter((c) => {
    if (seg && !matchesSegment(store, c, seg.definition)) return false;
    if (topicId && !store.subscriptions.some((s) => s.contact_id === c.id && s.topic_id === topicId && s.status === "subscribed")) return false;
    return true;
  });
}

export function isSuppressed(store: ProjectStore, email: string): boolean {
  const domain = email.split("@")[1] ?? "";
  return store.suppressions.some((s) => s.address === email || s.domain === domain);
}

/** Fan-out on start: suppressed and unrenderable contacts are recorded without an email; the rest get a queued send. */
export function fanOut(store: ProjectStore, b: S["Broadcast"]) {
  const tplRec = store.templates.find((t) => t.id === b.template_id);
  const tpl = tplRec ? templateSummary(tplRec) : undefined;
  for (const c of broadcastAudience(store, b.segment_id, b.topic_id)) {
    if (store.broadcastSends.some((s) => s.broadcast_id === b.id && s.contact_id === c.id)) continue;
    if (c.unsubscribed || isSuppressed(store, c.email_address)) {
      store.broadcastSends.push({ broadcast_id: b.id, contact_id: c.id, email_id: null, status: "suppressed" });
      continue;
    }
    const vars = Object.fromEntries([...Object.entries(c.properties), ["email", c.email_address] as const]);
    if (!tpl || tpl.variables.some((v) => !(v in vars))) {
      store.broadcastSends.push({ broadcast_id: b.id, contact_id: c.id, email_id: null, status: "failed" });
      continue;
    }
    const e = addEmail(store, {
      from: b.from,
      to: [c.email_address],
      subject: tpl.subject,
      text: `${tpl.subject}\n\nHello ${String(vars["first_name"] ?? "")}, one from Acme.`,
      html: `<p>${tpl.subject}</p>`,
      template_id: tpl.id,
      topic_id: b.topic_id ?? undefined,
      variables: Object.fromEntries(Object.entries(vars).map(([k, v]) => [k, typeof v === "string" ? v : JSON.stringify(v)])),
      tags: { broadcast: b.id },
    });
    store.broadcastSends.push({ broadcast_id: b.id, contact_id: c.id, email_id: e.id, status: "queued" });
  }
}

/** The audience fixtures' templates, as versioned records alongside the seeded dashboard templates. */
const makeAudienceTemplate = (id: string, name: string, version: number, subject: string, variables: string[], created: number, updated: number): TemplateRecord => ({
  id,
  name,
  created_at: iso(created),
  versions: [{ version, subject, format: "html", html: `<p>${subject}</p>`, text: subject, blocks: null, variables, created_at: iso(updated) }],
});

function seedAudienceTemplates(store: ProjectStore) {
  store.templates.push(
    makeAudienceTemplate("tp_2xK9fQ7mRw4k", "Welcome email", 2, "Welcome to Acme", ["first_name"], T0 - 200 * DAY, T0 - 30 * DAY),
    makeAudienceTemplate("tp_2xK9fQ7mRw4l", "Invoice reminder", 1, "Your invoice is overdue", ["first_name", "invoice"], T0 - 90 * DAY, T0 - 90 * DAY),
    makeAudienceTemplate("tp_2xK9fQ7mRw4m", "Product news", 3, "What is new this month", ["first_name"], T0 - 60 * DAY, T0 - 6 * DAY),
  );
}

function seedAudience(store: ProjectStore) {
  seedAudienceTemplates(store);
  const productNews: S["Topic"] = { id: "top_2xK9fQ7mRw4k", name: "Product news", created_at: iso(T0 - 200 * DAY) };
  const billingUpdates: S["Topic"] = { id: "top_2xK9fQ7mRw4l", name: "Billing updates", created_at: iso(T0 - 150 * DAY) };
  store.topics.push(productNews, billingUpdates);

  // [email, properties, days ago, {topic suffix: status}] — rowan.price has no first_name, so renders for the welcome/product templates fail for him.
  const rows: [string, Record<string, string>, number, Record<string, S["SubscriptionStatus"]>][] = [
    ["jordan.lee@example.com", { first_name: "Jordan", plan: "pro", region: "eu" }, 120, { k: "subscribed", l: "subscribed" }],
    ["morgan.diaz@example.net", { first_name: "Morgan", plan: "free", region: "us" }, 110, { k: "subscribed" }],
    ["alex.kim@example.org", { first_name: "Alex", plan: "pro", region: "us" }, 100, { k: "unsubscribed" }],
    ["riley.chen@example.com", { first_name: "Riley", plan: "team", region: "eu" }, 95, { l: "subscribed" }],
    ["casey.nguyen@example.net", { first_name: "Casey", plan: "free", region: "us" }, 90, { k: "subscribed" }],
    ["jamie.patel@example.com", { first_name: "Jamie", plan: "pro", region: "eu" }, 80, { k: "subscribed" }],
    ["taylor.brooks@example.org", { first_name: "Taylor", plan: "free", region: "eu" }, 70, {}],
    ["drew.santos@example.com", { first_name: "Drew", plan: "team", region: "us" }, 60, { l: "unsubscribed" }],
    ["quinn.harper@example.net", { first_name: "Quinn", plan: "pro", region: "apac" }, 50, { k: "subscribed" }],
    ["avery.cole@example.com", { first_name: "Avery", plan: "free", region: "eu" }, 40, { k: "unsubscribed" }],
    ["rowan.price@example.org", { plan: "free", company: "Example Ltd" }, 30, { k: "subscribed" }],
    ["sky.martin@example.com", { first_name: "Sky", plan: "pro", region: "us" }, 20, { k: "subscribed", l: "subscribed" }],
  ];
  for (const [email, properties, days, subs] of rows) {
    // seedContacts (contacts screen) already seeded some of these addresses:
    // merge onto that contact instead of duplicating the email, keeping its
    // id, timestamps and properties where both sides carry a value.
    const existing = store.contacts.find((x) => x.email_address === email);
    // SAFETY: the generated Contact.properties type is Record<string, never> for a free-form object; the seed values are scalars.
    const merged = { ...properties, ...(existing ? (existing.properties as Record<string, string>) : {}) };
    // SAFETY: the generated Contact.properties type is Record<string, never> for a free-form object; the seed values are scalars.
    const c: S["Contact"] = existing ?? { id: newId("con_"), email_address: email, properties: merged as S["Contact"]["properties"], created_at: iso(T0 - days * DAY), updated_at: iso(T0 - days * DAY) };
    if (existing) {
      // SAFETY: same generated free-form properties type as above; merged holds the scalar seed values.
      existing.properties = merged as S["Contact"]["properties"];
    } else store.contacts.push(c);
    for (const [suffix, status] of Object.entries(subs)) {
      store.subscriptions.push({ contact_id: c.id, topic_id: suffix === "k" ? productNews.id : billingUpdates.id, status, updated_at: c.created_at });
    }
  }
  store.contacts.sort((a, b) => b.created_at.localeCompare(a.created_at));

  const seg = (name: string, definition: S["SegmentDefinition"], days: number): S["Segment"] => ({
    id: newId("sg_"),
    name,
    definition,
    contact_count: 0,
    created_at: iso(T0 - days * DAY),
    updated_at: iso(T0 - days * DAY),
  });
  store.segments.push(
    seg("Everyone", {}, 100),
    seg("Pro plan", { properties: { plan: { equals: "pro" } } }, 80),
    seg("example.com addresses", { email_contains: "example.com" }, 60),
    seg("Product news subscribers", { topic: { topic_id: productNews.id, status: "subscribed" } }, 40),
  );
  store.segments.sort((a, b) => b.created_at.localeCompare(a.created_at));

  // SAFETY: the generated Trigger.filter type is Record<string, never> for a free-form object; the seed filter is a plain object.
  const welcome: S["Trigger"] = {
    id: "trg_2xK9fQ7mRw4k",
    name: "Welcome new signups",
    event_name: "user.signed_up",
    filter: {} as S["Trigger"]["filter"],
    template_id: "tp_2xK9fQ7mRw4k",
    from: "billing@mail.acme.test",
    topic_id: null,
    delay_seconds: 0,
    enabled: true,
    created_at: iso(T0 - 45 * DAY),
    updated_at: iso(T0 - 45 * DAY),
  };
  // SAFETY: same generated free-form filter type as above.
  const overdue: S["Trigger"] = {
    id: newId("trg_"),
    name: "Overdue invoice reminder",
    event_name: "invoice.overdue",
    filter: Object.fromEntries([["plan", "pro"]]) as S["Trigger"]["filter"],
    template_id: "tp_2xK9fQ7mRw4l",
    from: "billing@mail.acme.test",
    topic_id: billingUpdates.id,
    delay_seconds: 86_400,
    enabled: false,
    created_at: iso(T0 - 20 * DAY),
    updated_at: iso(T0 - 20 * DAY),
  };
  store.triggers.push(welcome, overdue);

  // Firings of the welcome trigger: real emails carrying the trigger tag.
  const fired = (contactEmail: string, status: S["EmailStatus"], daysAgo: number, subject: string) => {
    const at = T0 - daysAgo * DAY;
    const e = makeEmail(newId("em_"), status, at, contactEmail, subject, { trigger: welcome.id });
    e.from = welcome.from;
    e.template_id = welcome.template_id;
    e.template_version = 2;
    e.variables = { first_name: contactEmail.split("@")[0] ?? "" };
    e.html = `<p>${subject}</p>`;
    e.text = subject;
    store.outcomes.delete(e.id);
    store.emails.push(e);
    store.events.set(e.id, emailEvents(e, at));
    e.last_event_at = store.events.get(e.id)?.at(-1)?.created_at ?? null;
  };
  fired("sky.martin@example.com", "delivered", 2, "Welcome to Acme");
  fired("rowan.price@example.org", "delivered", 9, "Welcome to Acme");
  fired("avery.cole@example.com", "sent", 16, "Welcome to Acme");
  store.emails.sort((a, b) => b.created_at.localeCompare(a.created_at));

  // A completed broadcast with a spread of outcomes, and a draft waiting on its segment.
  const done: S["Broadcast"] = {
    id: "bc_2xK9fQ7mRw4k",
    name: "December product news",
    template_id: "tp_2xK9fQ7mRw4m",
    from: "billing@mail.acme.test",
    segment_id: null,
    topic_id: productNews.id,
    status: "completed",
    warning: null,
    scheduled_at: null,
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
    created_at: iso(T0 - 3 * DAY),
    updated_at: iso(T0 - 3 * DAY),
  };
  store.broadcasts.push(done);
  fanOut(store, done);
  // Give the completed send a realistic outcome spread instead of all-delivered.
  const sent = store.broadcastSends.filter((s) => s.broadcast_id === done.id && s.email_id);
  const flip = (send: { email_id: string | null }, status: S["EmailStatus"]) => {
    const e = store.emails.find((x) => x.id === send.email_id);
    if (!e) return;
    e.status = status;
    store.outcomes.delete(e.id);
    store.events.set(e.id, emailEvents(e, new Date(e.created_at).getTime()));
    e.last_event_at = store.events.get(e.id)?.at(-1)?.created_at ?? null;
    for (const r of e.recipients ?? []) r.status = recipientStatus(status);
  };
  if (sent[0]) flip(sent[0], "bounced");
  if (sent[1]) flip(sent[1], "complained");
  if (sent[2]) flip(sent[2], "sent");

  store.broadcasts.push({ ...done, id: PINNED_ID, name: "Autumn pricing update", utm: { source: "herald", medium: "email", campaign: "autumn-pricing" }, throttle_per_hour: 9000, created_at: iso(T0 - 9 * DAY), updated_at: iso(T0 - 8 * DAY) });
  store.broadcasts.push({
    id: newId("bc_"),
    name: "January billing update",
    template_id: "tp_2xK9fQ7mRw4l",
    from: "billing@mail.acme.test",
    segment_id: store.segments.find((s) => s.name === "Pro plan")?.id ?? null,
    topic_id: null,
    status: "draft",
    warning: null,
    scheduled_at: null,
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
    created_at: iso(T0 - 1 * DAY),
    updated_at: iso(T0 - 1 * DAY),
  });
}

// ---------- Projects ----------
// ---------- Contacts ----------
// SAFETY: the generated schema types free-form properties as Record<string, never>; at runtime p is that JSON object.
const contactProps = (p: ContactProperties): S["Contact"]["properties"] => p as S["Contact"]["properties"];

function contactCreatedEvent(c: S["Contact"]): S["Event"] {
  return {
    id: newId("ev_"),
    // SAFETY: contact.* events exist in the API but are not in the generated EventType enum yet.
    type: "contact.created" as S["Event"]["type"],
    subject_type: "contact",
    subject_id: c.id,
    created_at: c.created_at,
    detail: "Contact created",
    response: null,
    actor_api_key_id: null,
    actor_api_key_name: null,
    actor_user_id: null,
    actor_user_name: null,
  };
}

function seedContacts(store: ProjectStore) {
  const seeded: [string, ContactProperties, number][] = [
    ["jordan.lee@example.com", { name: "Jordan Lee", plan: "pro", company: "Example Co", customer: "cus_8812" }, 20 * DAY],
    ["morgan.diaz@example.net", { name: "Morgan Diaz", plan: "free", company: "Diaz Studio" }, 9 * DAY],
    ["alex.kim@example.org", { name: "Alex Kim", plan: "pro", locale: "en" }, 4 * DAY],
    ["riley.chen@example.org", { name: "Riley Chen", company: "Chen Labs" }, 26 * HOUR],
    ["casey.nguyen@example.net", { name: "Casey Nguyen", plan: "trial", locale: "vi" }, 3 * HOUR],
    ["jamie.patel@example.com", {}, 40 * MIN],
  ];
  for (const [email, properties, ago] of seeded) {
    const at = T0 - ago;
    const c: S["Contact"] = {
      id: newId("ct_"),
      email_address: email,
      properties: contactProps(properties),
      created_at: iso(at),
      updated_at: iso(at),
    };
    store.contacts.push(c);
    store.events.set(c.id, [contactCreatedEvent(c)]);
  }
  store.contacts.sort((a, b) => b.created_at.localeCompare(a.created_at));
}

export const SMS_TWILIO_ID = "smss_7TwilioAcme1";
export const SMS_ANDROID_ID = "smss_7AndroidPh1";
export const SMS_VONAGE_ID = "smss_7VonageAcme1";
export const SMS_TELNYX_ID = "smss_7TelnyxAcme1";
export const SMS_SNS_ID = "smss_7SnsInvico1";

/** SMS fixtures mirroring the fixed gateway contract: provider senders, one online device, mixed-status and two-way messages. */
function seedSms(store: ProjectStore) {
  store.smsSenders.push(
    {
      id: SMS_TWILIO_ID, kind: "twilio", name: "Twilio (US)", enabled: true,
      from_number: "+15551234567", credentials_set: true, config: {},
      last_seen_at: null, created_at: iso(T0 - 9 * DAY), updated_at: iso(T0 - 9 * DAY),
    },
    {
      id: SMS_VONAGE_ID, kind: "vonage", name: "Vonage (ACME)", enabled: true,
      from_number: "ACME", credentials_set: true, config: {},
      last_seen_at: null, created_at: iso(T0 - 9 * DAY), updated_at: iso(T0 - 9 * DAY),
    },
    {
      id: SMS_TELNYX_ID, kind: "telnyx", name: "Telnyx (EU)", enabled: true,
      from_number: "+420777555019", credentials_set: true, config: {},
      last_seen_at: null, created_at: iso(T0 - 6 * DAY), updated_at: iso(T0 - 6 * DAY),
    },
    {
      id: SMS_SNS_ID, kind: "sns", name: "Amazon SNS (INVICO)", enabled: true,
      from_number: "INVICO", credentials_set: true,
      config: { region: "eu-north-1", sms_type: "transactional" },
      last_seen_at: null, created_at: iso(T0 - 8 * DAY), updated_at: iso(T0 - 8 * DAY),
    },
    {
      id: SMS_ANDROID_ID, kind: "android", name: "Pixel 8 (office)", enabled: true,
      from_number: null, credentials_set: true, config: {},
      last_seen_at: iso(T0 - 40_000), battery_percent: 72, signal_dbm: -83, app_version: "1.6.0",
      created_at: iso(T0 - 3 * DAY), updated_at: iso(T0 - 40_000),
    },
  );
  store.smsDeviceTokens.set(SMS_ANDROID_ID, "smst_mock_device_token_7AndroidPh1");
  const msg = (over: Partial<SmsMessage>): SmsMessage => ({
    id: newId("sms_"), sender_id: SMS_TWILIO_ID, to: "+420 777 000 111", body: "Your invoice is ready",
    status: "sent", attempts: 1, provider_message_id: "SM_mock_001", last_error: null,
    created_at: iso(T0 - 2 * HOUR), updated_at: iso(T0 - 2 * HOUR), sent_at: iso(T0 - 2 * HOUR + 8_000),
    delivered_at: null,
    ...over,
  });
  store.smsMessages.push(
    msg({ id: "sms_2xK9fQ7mRw4k", body: "Your invoice INV-2026-0142 is ready", status: "sent", provider_message_id: "SM8f2xK9mock", created_at: iso(T0 - 3 * HOUR), updated_at: iso(T0 - 3 * HOUR), sent_at: iso(T0 - 3 * HOUR + 5_000) }),
    msg({ id: "sms_7DeliveredM1", body: "Your invoice INV-2026-0142 is ready", status: "delivered", provider_message_id: "SM7DeliveredMock", created_at: iso(T0 - 4 * HOUR), updated_at: iso(T0 - 4 * HOUR + 125_000), sent_at: iso(T0 - 4 * HOUR + 5_000), delivered_at: iso(T0 - 4 * HOUR + 125_000) }),
    msg({ id: "sms_3QueuedMock1", sender_id: SMS_ANDROID_ID, body: "Delivery code 482 913", status: "queued", attempts: 0, provider_message_id: null, sent_at: null, created_at: iso(T0 - 6 * MIN), updated_at: iso(T0 - 6 * MIN) }),
    msg({ id: "sms_4FailedMock1", body: "Your appointment is tomorrow at 9:00", status: "failed", attempts: 3, provider_message_id: null, last_error: "Twilio 21211: the destination number is invalid", sent_at: null, created_at: iso(T0 - 26 * HOUR), updated_at: iso(T0 - 25 * HOUR) }),
    msg({ id: "sms_5SendingMock1", sender_id: SMS_ANDROID_ID, body: "Gate code changed to 5519", status: "sending", attempts: 1, provider_message_id: null, sent_at: null, created_at: iso(T0 - 90_000), updated_at: iso(T0 - 60_000) }),
    msg({ id: "sms_6CancelMock1", body: "This one was cancelled before sending", status: "canceled", attempts: 0, provider_message_id: null, sent_at: null, created_at: iso(T0 - DAY), updated_at: iso(T0 - DAY + 120_000) }),
    msg({ id: "sms_7VonageSent1", sender_id: SMS_VONAGE_ID, body: "Your invoice INV-2026-0142 is ready", status: "sent", provider_message_id: "0B00000127FDBC63", created_at: iso(T0 - 30 * MIN), updated_at: iso(T0 - 30 * MIN), sent_at: iso(T0 - 30 * MIN + 4_000) }),
    msg({ id: "sms_8ConvOutMock1", sender_id: SMS_ANDROID_ID, to: "+420 602 111 222", body: "Hi Jana, your order #4821 left our warehouse.", status: "delivered", provider_message_id: "SM8Conv1", created_at: iso(T0 - 58 * MIN), updated_at: iso(T0 - 57 * MIN), sent_at: iso(T0 - 58 * MIN + 3_000), delivered_at: iso(T0 - 57 * MIN) }),
    msg({ id: "sms_9ConvOutMock2", sender_id: SMS_TELNYX_ID, to: "+420 602 111 222", body: "Updated ETA is 14:20 today. Reply here if you need to reschedule.", status: "delivered", provider_message_id: "TLX9Conv2", created_at: iso(T0 - 15 * MIN), updated_at: iso(T0 - 14 * MIN), sent_at: iso(T0 - 15 * MIN + 2_000), delivered_at: iso(T0 - 14 * MIN) }),
  );
  const inbound = (over: Partial<SmsInboundMessage>): SmsInboundMessage => ({
    id: newId("smsin_"), sender_id: SMS_TWILIO_ID, from_number: "+420 777 000 222", to_number: "+15551234567",
    body: "Hello", keyword: null, action: "ignored", suppression_id: null,
    provider_message_id: "SM_mock_in_001", received_at: iso(T0 - HOUR), created_at: iso(T0 - HOUR),
    ...over,
  });
  store.smsInboundMessages.push(
    inbound({ id: "smsin_2StopMock1234", body: "STOP", keyword: "STOP", action: "opt_out", suppression_id: "sup_2StopMock12345", received_at: iso(T0 - 2 * HOUR), created_at: iso(T0 - 2 * HOUR) }),
    inbound({ id: "smsin_3ReplyMock1234", sender_id: SMS_ANDROID_ID, from_number: "+420 602 111 222", to_number: "+420 777 555 010", body: "Thanks, got it", provider_message_id: null, received_at: iso(T0 - 50 * MIN), created_at: iso(T0 - 50 * MIN) }),
    inbound({ id: "smsin_4StartMock123", from_number: "+420 731 900 100", body: "START", keyword: "START", action: "opt_in", received_at: iso(T0 - DAY), created_at: iso(T0 - DAY) }),
    inbound({ id: "smsin_5MmsMock12345", from_number: "+420 777 000 333", body: "Photo of the damaged gate", media_urls: ["https://example.com/gate-damage.jpg"], provider_message_id: "MMmock12345", received_at: iso(T0 - 20 * MIN), created_at: iso(T0 - 20 * MIN) }),
  );
  store.suppressions.unshift({
    id: "sup_2StopMock12345", type: "sms", address: "+420 777 000 222", domain: null,
    reason: "sms opt-out keyword STOP", notes: `keyword STOP, sender ${SMS_TWILIO_ID}`, created_at: iso(T0 - 2 * HOUR),
  });
}


export const PUSH_SUB_ID = "pushsub_7MockBrowser1";
export const PUSH_FCM_SENDER_ID = "pushsnd_7MockFcm12345";
export const PUSH_VAPID_PUBLIC_KEY = "BMockVapidPublicKeyForPushFixturesOnly00000000000000000";

/** Push fixtures: one active browser subscription and one gone, mixed-status messages. */
function seedPush(store: ProjectStore) {
  store.pushSenders.push(
    {
      id: PUSH_FCM_SENDER_ID, kind: "fcm", name: "Acme mobile app (FCM)", enabled: true,
      config: { project_id: "acme-mobile-mock" }, credentials_set: true,
      created_at: iso(T0 - 9 * DAY), updated_at: iso(T0 - 9 * DAY),
    },
    {
      id: "pushsnd_8MockApns1234", kind: "apns", name: "Acme iOS app (APNs)", enabled: true,
      config: { team_id: "MOCKTEAM01", key_id: "MOCKKEY0001", bundle_id: "com.example.acme", production: false },
      credentials_set: true,
      created_at: iso(T0 - 8 * DAY), updated_at: iso(T0 - 8 * DAY),
    },
  );
  store.pushSubscriptions.push(
    {
      id: "pushsub_9MockFcm12345", endpoint: "fcm-mock-registration-token-1",
      sender_id: PUSH_FCM_SENDER_ID,
      user_agent: "Acme Android app 3.2 (FCM fixture)", status: "active",
      last_used_at: iso(T0 - 30 * MIN), expires_at: null,
      created_at: iso(T0 - 6 * DAY), updated_at: iso(T0 - 30 * MIN),
    },
  );
  store.pushSubscriptions.push(
    {
      id: PUSH_SUB_ID, endpoint: "https://fcm.googleapis.com/fcm/send/mock-endpoint-1",
      user_agent: "Mock Browser 126 (Push fixture)", status: "active",
      last_used_at: iso(T0 - HOUR), expires_at: null,
      created_at: iso(T0 - 7 * DAY), updated_at: iso(T0 - HOUR),
    },
    {
      id: "pushsub_8GoneMock12345", endpoint: "https://updates.push.services.mozilla.com/wpush/v2/mock-gone",
      user_agent: "Mock Browser 125 (gone fixture)", status: "gone",
      last_used_at: null, expires_at: iso(T0 - DAY),
      created_at: iso(T0 - 30 * DAY), updated_at: iso(T0 - DAY),
    },
  );
  const msg = (over: Partial<PushMessage>): PushMessage => ({
    id: newId("push_"), subscription_id: PUSH_SUB_ID, title: "Your invoice is ready", body: "INV-2026-0142 is available",
    url: null, status: "sent", attempts: 1, provider_message_id: "mock-location-1", last_error: null,
    sent_at: iso(T0 - HOUR), created_at: iso(T0 - HOUR), updated_at: iso(T0 - HOUR),
    ...over,
  });
  store.pushMessages.push(
    msg({ id: "push_2SentMock12345", title: "Invoice ready", body: "Your invoice INV-2026-0142 is ready", status: "sent" }),
    msg({ id: "push_3QueuedMock12", title: "Delivery code", body: "Your delivery code is 482 913", status: "queued", attempts: 0, provider_message_id: null, sent_at: null, created_at: iso(T0 - 5 * MIN), updated_at: iso(T0 - 5 * MIN) }),
    msg({ id: "push_4FailedMock1", title: "Appointment tomorrow", body: "Your appointment is tomorrow at 9:00", status: "failed", attempts: 3, provider_message_id: null, last_error: "push service HTTP 400", sent_at: null, created_at: iso(T0 - 26 * HOUR), updated_at: iso(T0 - 25 * HOUR) }),
    msg({ id: "push_5FcmMock1234", subscription_id: "pushsub_9MockFcm12345", sender_id: PUSH_FCM_SENDER_ID, title: "Order shipped", body: "Your Acme order is on its way", status: "sent", provider_message_id: "projects/acme-mobile-mock/messages/mock-fcm-1" }),
  );
}

export const VOICE_TWILIO_ID = "vcs_7TwilioVoice1";
export const VOICE_HTTP_ID = "vcs_9HttpBridge1";

/** Voice fixtures: programmable voice senders, mixed-status calls, and inbound calls. */
function seedVoice(store: ProjectStore) {
  store.voiceSenders.push(
    {
      id: VOICE_TWILIO_ID, kind: "twilio", name: "Twilio Voice (US)", enabled: true,
      from_number: "+14155550100", credentials_set: true, config: {},
      created_at: iso(T0 - 9 * DAY), updated_at: iso(T0 - 9 * DAY),
    },
    {
      id: "vcs_8TelnyxVoice1", kind: "telnyx", name: "Telnyx SIP (EU)", enabled: true,
      from_number: "+420777555010", credentials_set: true, config: {},
      created_at: iso(T0 - 6 * DAY), updated_at: iso(T0 - 6 * DAY),
    },
    {
      id: VOICE_HTTP_ID, kind: "http", name: "Office SIP bridge", enabled: true,
      from_number: "+14155550101", credentials_set: true,
      config: { endpoint: "https://bridge.acme.test/dial", auth_style: "bearer" },
      created_at: iso(T0 - 3 * DAY), updated_at: iso(T0 - 3 * DAY),
    },
  );
  const base = (over: Partial<MockVoiceCall>): MockVoiceCall => ({
    id: newId("vc_"), mode: "live", sender_id: VOICE_TWILIO_ID, to: "+14155550122",
    from: "+14155550100", tts_text: "Your invoice INV-2026-0142 is ready.", tts_voice: null,
    tts_language: "en-US", audio_url: null, record: false, status: "queued", attempts: 0,
    scheduled_at: null, provider_call_id: null, duration_seconds: null, recording_url: null,
    last_error: null, started_at: null, answered_at: null, ended_at: null,
    metadata: {}, created_at: iso(T0 - 2 * HOUR), updated_at: iso(T0 - 2 * HOUR),
    ...over,
  });
  store.voiceCalls.push(
    base({
      id: "vc_2DoneMock1234", to: "+14155550122", record: true, status: "completed", attempts: 1,
      provider_call_id: "CA_mock_done_1", duration_seconds: 42,
      recording_url: "https://recordings.acme.test/vc_2DoneMock1234.mp3",
      started_at: iso(T0 - 2 * HOUR + 2_000), answered_at: iso(T0 - 2 * HOUR + 8_000), ended_at: iso(T0 - 2 * HOUR + 50_000),
      created_at: iso(T0 - 2 * HOUR), updated_at: iso(T0 - 2 * HOUR + 50_000),
      metadata: { kind: "invoice", invoice_id: "INV-2026-0142" },
    }),
    base({
      id: "vc_3QueuedMock12", to: "+14155550133", tts_text: "Your verification code is 482 913. Repeated: 482 913.",
      created_at: iso(T0 - 4 * MIN), updated_at: iso(T0 - 4 * MIN),
    }),
    base({
      id: "vc_4SchedMock123", to: "+14155550144", tts_text: "Reminder: your appointment is tomorrow at 9:00.",
      status: "scheduled", scheduled_at: iso(T0 + HOUR), created_at: iso(T0 - 30 * MIN), updated_at: iso(T0 - 30 * MIN),
    }),
    base({
      id: "vc_5FailedMock1", to: "+14155550155", tts_text: "Your order has shipped.", status: "failed", attempts: 3,
      sender_id: VOICE_HTTP_ID, from: "+14155550101", last_error: "Twilio 13224: the destination number is invalid",
      started_at: iso(T0 - 5 * HOUR + 2_000), ended_at: iso(T0 - 5 * HOUR + 4_000),
      created_at: iso(T0 - 5 * HOUR), updated_at: iso(T0 - 5 * HOUR + 4_000),
    }),
    base({
      id: "vc_6BusyMock1234", to: "+14155550166", tts_text: "Your delivery is at the front desk.", status: "busy",
      attempts: 1, sender_id: VOICE_HTTP_ID, from: "+14155550101", provider_call_id: "sip-busy-1",
      started_at: iso(T0 - HOUR + 2_000), ended_at: iso(T0 - HOUR + 5_000),
      created_at: iso(T0 - HOUR), updated_at: iso(T0 - HOUR + 5_000),
    }),
    base({
      id: "vc_7TtsAudio1", to: "+14155550177", tts_text: null,
      audio_url: "https://static.acme.test/audio/notice.mp3", record: true,
      status: "completed", attempts: 1, sender_id: "vcs_8TelnyxVoice1", from: "+420777555010",
      provider_call_id: "v3:mock-audio-1", duration_seconds: 18,
      started_at: iso(T0 - 3 * HOUR + 2_000), answered_at: iso(T0 - 3 * HOUR + 7_000), ended_at: iso(T0 - 3 * HOUR + 25_000),
      created_at: iso(T0 - 3 * HOUR), updated_at: iso(T0 - 3 * HOUR + 25_000),
    }),
  );
  store.voiceInbound.push(
    {
      id: "vcin_2DoneMock1234", sender_id: VOICE_TWILIO_ID, from_number: "+14155550177", to_number: "+14155550100",
      provider_call_id: "CA_inbound_1", status: "completed", duration_seconds: 65,
      recording_url: null, digits: "123", raw_payload: { Direction: "inbound", CallStatus: "completed", Digits: "123" },
      created_at: iso(T0 - 45 * MIN),
    },
    {
      id: "vcin_3MissedMock1", sender_id: VOICE_HTTP_ID, from_number: "+14155550188", to_number: "+14155550101",
      provider_call_id: "sip-in-missed-1", status: "no_answer", duration_seconds: 0,
      recording_url: null, digits: null, raw_payload: { direction: "inbound", status: "no-answer" },
      created_at: iso(T0 - 4 * HOUR),
    },
  );
}

function seedVerifications(store: ProjectStore) {
  const base = {
    mode: "live" as const, attempts: 0, max_attempts: 5, message_id: null,
    metadata: {}, expires_at: iso(T0 + 10 * MIN), verified_at: null,
  };
  store.verifications.push(
    {
      ...base, id: "ver_2VerifiedMail1", channel: "email", to: "morgan.diaz@example.net",
      status: "verified", attempts: 1, verified_at: iso(T0 - 18 * MIN), created_at: iso(T0 - 22 * MIN),
      message_id: "em_2xK9fQ7mRw4k", secretCode: "482913",
    },
    {
      ...base, id: "ver_3PendingSms12", channel: "sms", to: "+14155550132",
      status: "pending", created_at: iso(T0 - 2 * MIN), expires_at: iso(T0 + 8 * MIN), secretCode: "771204",
    },
    {
      ...base, id: "ver_4VoiceDone123", channel: "voice", to: "+14155550144",
      status: "verified", attempts: 1, verified_at: iso(T0 - 40 * MIN), created_at: iso(T0 - 44 * MIN), secretCode: "559310",
    },
    {
      ...base, id: "ver_5FailedMail12", channel: "email", to: "jordan.lee@example.com",
      status: "failed", attempts: 5, created_at: iso(T0 - 2 * HOUR), expires_at: iso(T0 - HOUR), secretCode: "118273",
    },
  );
}

function seedAcme(): ProjectStore {
  const s = emptyStore({ id: "prj_1", slug: "acme-billing", name: "Acme Billing", role: "owner", domains: 4, created_at: iso(T0 - 200 * DAY), joined_at: iso(T0 - 200 * DAY) }, iso(T0 - 200 * DAY));
  s.costEntries.push(
    { id: "cst_appServer01", label: "App server", category: "hosting", amount_usd: 12, created_at: iso(T0 - 40 * DAY), updated_at: iso(T0 - 40 * DAY) },
    { id: "cst_objectStor1", label: "Object storage", category: "hosting", amount_usd: 3.5, created_at: iso(T0 - 30 * DAY), updated_at: iso(T0 - 30 * DAY) },
  );
  seedEmails(s);
  seedInbound(s);
  seedInboundAddresses(s);
  seedDmarc(s);
  seedTlsrpt(s);
  seedProviders(s);
  seedSms(s);
  seedPush(s);
  seedVoice(s);
  seedVerifications(s);
  seedInboundSources(s);
  s.members = [
    { ...member("Sam Ortiz", "sam.ortiz@example.com", "owner", 200), id: me.user.id },
    member("Priya Nair", "priya.nair@example.com", "admin", 180),
    member("Tom Becker", "tom.becker@example.net", "developer", 90),
    member("Ana Ruiz", "ana.ruiz@example.org", "viewer", 12),
  ];
  const seededInvite: S["Invite"] = { id: newId("inv_"), email: "jordan.lee@example.com", role: "developer", expires_at: iso(T0 + 5 * DAY), created_at: iso(T0 - 2 * DAY) };
  s.invites = [seededInvite];
  s.inviteTokens.set("mock-invite-token-acme-developer", seededInvite.id);
  const mailDomain = makeDomain(s, "mail.acme.test", T0 - 120 * DAY, { providerId: SES_PROVIDER_ID });
  // Daily health history, newest first: listed, then drifted for two days,
  // then recovered. The oldest row's DNS lookup failed (records_found null)
  // while the blocklist pass succeeded.
  const dhc = (daysAgo: number, dns_drift: boolean, records_found: number | null, blocklisted: string[]): S["DomainHealthCheck"] => ({
    id: newId("dhc_"), domain_id: mailDomain.id, checked_at: iso(T0 - daysAgo * DAY),
    dns_drift, records_found, records_required: 1, blocklisted,
  });
  s.healthChecks.set(mailDomain.id, [
    dhc(1, false, 1, []),
    dhc(2, true, 0, []),
    dhc(3, true, 0, []),
    dhc(4, false, 1, []),
    dhc(5, false, null, ["zen.spamhaus.org"]),
  ]);
  makeDomain(s, "news.acme.test", T0 - 2 * DAY, { missing: [0], dmarcFound: "v=DMARC1; p=none" });
  makeDomain(s, "acme.test", T0 - 200 * DAY, {});
  makeDomain(s, "in.acme.test", T0 - 120 * DAY, { receiving: true });
  seedSuppressions(s);
  seedContacts(s);
  seedWebhooks(s);
  s.rateLimits = { slug: s.project.slug, key_per_minute: 120, project_per_minute: null };
  s.apiKeys.push(
    { id: "key_7Hq2mPx4K9", name: "Billing app", prefix: "hk_live_9f2c1a", mode: "live", scopes: ["send", "read", "inbound"], created_at: iso(T0 - 120 * DAY), last_used_at: iso(T0 - 5 * MIN) },
    { id: "key_3Bc8wQl6N1", name: "Old CI key", prefix: "hk_live_44be9d", mode: "live", scopes: ["send"], created_at: iso(T0 - 200 * DAY), last_used_at: iso(T0 - 60 * DAY), revoked_at: iso(T0 - 60 * DAY) },
  );
  seedTemplates(s);
  seedApiKeys(s);
  seedAudience(s);
  s.record.default_provider_id = SES_PROVIDER_ID;
  seedAuditLog(s, mailDomain.id, seededInvite.id);
  return s;
}

/** Representative admin actions for GET /v1/audit-log: a key created by a
 * user session, a key revoked by another API key, a member invite, a
 * domain provider change, settings changes, and older rows. */
function seedAuditLog(s: ProjectStore, domainId: string, inviteId: string) {
  const sam = me.user;
  const priya = s.members[1] ?? sam;
  const source = s.inboundSources[0];
  const row = (e: S["AuditLogEntry"]) => s.auditLog.push({ data: {}, ...e });
  row({
    id: newId("ev_"), type: "apikey.created", subject_type: "api_key", subject_id: "key_7Hq2mPx4K9",
    created_at: iso(T0 - HOUR), detail: null,
    actor_api_key_id: null, actor_api_key_name: null, actor_user_id: sam.id, actor_user_name: sam.name,
    actor_ip: "198.51.100.23", data: { name: "Billing app", mode: "live", scopes: ["send", "read", "inbound"] },
  });
  row({
    id: newId("ev_"), type: "settings.retention_changed", subject_type: "project", subject_id: s.project.id,
    created_at: iso(T0 - 3 * HOUR), detail: null,
    actor_api_key_id: null, actor_api_key_name: null, actor_user_id: sam.id, actor_user_name: sam.name,
    actor_ip: "198.51.100.23", data: { inbound_days: 60, outbound_days: 30 },
  });
  row({
    id: newId("ev_"), type: "apikey.revoked", subject_type: "api_key", subject_id: "key_3Bc8wQl6N1",
    created_at: iso(T0 - 2 * DAY), detail: null,
    actor_api_key_id: "key_7Hq2mPx4K9", actor_api_key_name: "Billing app", actor_user_id: null, actor_user_name: null,
    actor_ip: "198.51.100.44", data: { name: "Old CI key" },
  });
  row({
    id: newId("ev_"), type: "member.invited", subject_type: "project_invite", subject_id: inviteId,
    created_at: iso(T0 - 2 * DAY - HOUR), detail: null,
    actor_api_key_id: null, actor_api_key_name: null, actor_user_id: sam.id, actor_user_name: sam.name,
    actor_ip: "198.51.100.23", data: { email: "jordan.lee@example.com", role: "developer" },
  });
  row({
    id: newId("ev_"), type: "domain.provider_changed", subject_type: "domain", subject_id: domainId,
    created_at: iso(T0 - 5 * DAY), detail: null,
    actor_api_key_id: null, actor_api_key_name: null, actor_user_id: priya.id, actor_user_name: priya.name,
    actor_ip: "203.0.113.18", data: { name: "mail.acme.test", provider: "ses" },
  });
  if (source) {
    row({
      id: newId("ev_"), type: "inbound_source.token_rotated", subject_type: "inbound_source", subject_id: source.id,
      created_at: iso(T0 - 9 * DAY), detail: null,
      actor_api_key_id: null, actor_api_key_name: null, actor_user_id: sam.id, actor_user_name: sam.name,
      actor_ip: "198.51.100.23", data: { name: source.name, type: source.type },
    });
  }
  row({
    id: newId("ev_"), type: "webhook_endpoint.created", subject_type: "webhook_endpoint", subject_id: "we_4kP9sLm2Qx7v",
    created_at: iso(T0 - 90 * DAY), detail: null,
    actor_api_key_id: "key_7Hq2mPx4K9", actor_api_key_name: "Billing app", actor_user_id: null, actor_user_name: null,
    actor_ip: "198.51.100.44", data: { url: "https://billing.acme.test/hooks/herald", events: ["email.*"] },
  });
  row({
    id: newId("ev_"), type: "project.created", subject_type: "project", subject_id: s.project.id,
    created_at: iso(T0 - 200 * DAY), detail: null,
    actor_api_key_id: null, actor_api_key_name: null, actor_user_id: null, actor_user_name: null,
    actor_ip: null, data: { slug: "acme-billing", name: "Acme Billing" },
  });
}

const member = (name: string, email: string, role: S["Member"]["role"], joinedDaysAgo: number): S["Member"] => ({
  id: newId("usr_"),
  name,
  email,
  role,
  created_at: iso(T0 - joinedDaysAgo * DAY),
});


// Northwind stays otherwise empty (setup checklist 0 of 4): one pending
// sending domain and one verified receiving-only domain, so the sidebar
// domains counter is exactly 1 on a fixture no other test mutates.
// DMARC aggregate reports (mirrors internal/api/dmarc.go + store totals):
// a record aligns when its SPF or DKIM result is pass, weighted by count.
function dmarcTotalsOf(records: S["DmarcRecord"][]) {
  const t = { messages: 0, spf_pass: 0, dkim_pass: 0, aligned: 0, disposition_none: 0, disposition_quarantine: 0, disposition_reject: 0 };
  for (const r of records) {
    t.messages += r.count;
    const spf = r.spf === "pass";
    const dkim = r.dkim === "pass";
    if (spf) t.spf_pass += r.count;
    if (dkim) t.dkim_pass += r.count;
    if (spf || dkim) t.aligned += r.count;
    if (r.disposition === "none") t.disposition_none += r.count;
    else if (r.disposition === "quarantine") t.disposition_quarantine += r.count;
    else if (r.disposition === "reject") t.disposition_reject += r.count;
  }
  return t;
}

function makeDmarcReport(domain: string, orgName: string, reportId: string, startMs: number, endMs: number, records: S["DmarcRecord"][]): S["DmarcReport"] {
  return {
    id: newId("dmr_"),
    domain,
    org_name: orgName,
    report_id: reportId,
    period_start: iso(startMs),
    period_end: iso(endMs),
    inbound_id: null,
    policy: { domain, adkim: "r", aspf: "r", p: "quarantine", sp: "quarantine", pct: "100" },
    ...dmarcTotalsOf(records),
    records,
    created_at: iso(endMs),
  };
}

function dmarcWindow(range: S["StatsRange"] | undefined, fromMs?: number, toMs?: number) {
  const now = Date.now();
  if (fromMs !== undefined || toMs !== undefined) {
    return { from: fromMs ?? 0, to: toMs ?? now, range: null };
  }
  const name = range ?? "30d";
  const ms = name === "24h" ? 24 * HOUR : name === "7d" ? 7 * DAY : 30 * DAY;
  return { from: now - ms, to: now, range: name };
}

const dmarcOverlaps = (r: S["DmarcReport"], fromMs: number, toMs: number) =>
  new Date(r.period_end).getTime() > fromMs && new Date(r.period_start).getTime() < toMs;

export function dmarcReports(store: ProjectStore, domain?: string, fromMs?: number, toMs?: number): S["DmarcReport"][] {
  const w = dmarcWindow(undefined, fromMs, toMs);
  return store.dmarc
    .filter((r) => (domain === undefined || r.domain === domain) && dmarcOverlaps(r, w.from, w.to))
    .toSorted((a, b) => b.created_at.localeCompare(a.created_at) || b.id.localeCompare(a.id));
}

export function dmarcSummary(store: ProjectStore, range?: S["StatsRange"], domain?: string, fromMs?: number, toMs?: number): S["DmarcSummary"] {
  const w = dmarcWindow(range, fromMs, toMs);
  const byDomain = new Map<string, { domain: string; reports: number; failing: Map<string, S["DmarcFailingSource"]> } & ReturnType<typeof dmarcTotalsOf>>();
  for (const r of store.dmarc) {
    if (domain !== undefined && r.domain !== domain) continue;
    if (!dmarcOverlaps(r, w.from, w.to)) continue;
    let row = byDomain.get(r.domain);
    if (!row) {
      row = { domain: r.domain, reports: 0, ...dmarcTotalsOf([]), failing: new Map() };
      byDomain.set(r.domain, row);
    }
    row.reports += 1;
    const t = dmarcTotalsOf(r.records);
    row.messages += t.messages;
    row.spf_pass += t.spf_pass;
    row.dkim_pass += t.dkim_pass;
    row.aligned += t.aligned;
    row.disposition_none += t.disposition_none;
    row.disposition_quarantine += t.disposition_quarantine;
    row.disposition_reject += t.disposition_reject;
    for (const rec of r.records) {
      if (rec.spf === "pass" || rec.dkim === "pass") continue;
      const key = `${rec.source_ip}\0${rec.header_from}`;
      const src = row.failing.get(key) ?? { source_ip: rec.source_ip, header_from: rec.header_from, messages: 0 };
      src.messages += rec.count;
      row.failing.set(key, src);
    }
  }
  return {
    range: w.range === "90d" ? "30d" : w.range,
    from: iso(w.from),
    to: iso(w.to),
    domains: [...byDomain.values()]
      .toSorted((a, b) => a.domain.localeCompare(b.domain))
      .map(({ failing, ...row }) => ({
        ...row,
        top_failing_sources: [...failing.values()].toSorted((a, b) => b.messages - a.messages || a.source_ip.localeCompare(b.source_ip)).slice(0, 3),
      })),
  };
}

function seedDmarc(s: ProjectStore) {
  s.dmarc.push(
    makeDmarcReport("acme.test", "Google LLC", "mock-google-1", T0 - 2 * DAY, T0 - DAY, [
      { count: 1234, source_ip: "203.0.113.10", envelope_from: "acme.test", header_from: "acme.test", spf: "pass", dkim: "pass", disposition: "none", policy: "quarantine" },
      { count: 12, source_ip: "192.0.2.7", envelope_from: "acme.test", header_from: "acme.test", spf: "pass", dkim: "fail", disposition: "none", policy: "quarantine" },
      { count: 7, source_ip: "198.51.100.99", envelope_from: "", header_from: "acme.test", spf: "fail", dkim: "fail", disposition: "quarantine", policy: "quarantine" },
    ]),
    makeDmarcReport("acme.test", "Yahoo Inc.", "mock-yahoo-1", T0 - DAY, T0, [
      { count: 860, source_ip: "203.0.113.55", envelope_from: "acme.test", header_from: "acme.test", spf: "fail", dkim: "pass", disposition: "none", policy: "quarantine" },
      { count: 3, source_ip: "198.51.100.4", envelope_from: "", header_from: "acme.test", spf: "fail", dkim: "fail", disposition: "reject", policy: "quarantine" },
    ]),
    makeDmarcReport("mail.acme.test", "Google LLC", "mock-google-2", T0 - 20 * DAY, T0 - 19 * DAY, [
      { count: 500, source_ip: "203.0.113.10", envelope_from: "mail.acme.test", header_from: "mail.acme.test", spf: "pass", dkim: "pass", disposition: "none", policy: "quarantine" },
    ]),
  );
}

// TLS-RPT reports (mirrors internal/api/tlsrpt.go): failure counts by
// result type are tallied from the stored failure rows.
function tlsrptCountsOf(failures: S["TlsrptFailure"][]) {
  const byType: Record<string, number> = {};
  for (const f of failures) byType[f.result_type] = (byType[f.result_type] ?? 0) + 1;
  return { failure_count: failures.length, failures_by_result_type: byType };
}

function makeTlsrptReport(domain: string, orgName: string, reportId: string, startMs: number, endMs: number, failures: S["TlsrptFailure"][]): S["TlsrptReport"] {
  return {
    id: newId("tlr_"),
    policy_domain: domain,
    org_name: orgName,
    report_id: reportId,
    period_start: iso(startMs),
    period_end: iso(endMs),
    inbound_id: null,
    policy_string: [`v=TLSRPTv1; rua=mailto:tlsrpt@${domain}`],
    ...tlsrptCountsOf(failures),
    failures,
    created_at: iso(endMs),
  };
}

const tlsrptOverlaps = (r: S["TlsrptReport"], fromMs: number, toMs: number) =>
  new Date(r.period_end).getTime() > fromMs && new Date(r.period_start).getTime() < toMs;

export function tlsrptReports(store: ProjectStore, domain?: string, fromMs?: number, toMs?: number): S["TlsrptReport"][] {
  const w = dmarcWindow(undefined, fromMs, toMs);
  return store.tlsrpt
    .filter((r) => (domain === undefined || r.policy_domain === domain) && tlsrptOverlaps(r, w.from, w.to))
    .toSorted((a, b) => b.created_at.localeCompare(a.created_at) || b.id.localeCompare(a.id));
}

function seedTlsrpt(s: ProjectStore) {
  s.tlsrpt.push(
    makeTlsrptReport("acme.test", "Google LLC", "mock-google-tls-1", T0 - 2 * DAY, T0 - DAY, [
      { sending_mta_ip: "203.0.113.10", receiving_mta_ip: "198.51.100.20", mx_host: "mx1.acme.test", receiving_mx_port: 25, result_type: "starttls-received" },
      { sending_mta_ip: "203.0.113.10", receiving_mta_ip: "198.51.100.20", mx_host: "mx1.acme.test", receiving_mx_port: null, result_type: "starttls-received" },
      { sending_mta_ip: "192.0.2.7", receiving_mta_ip: "198.51.100.20", mx_host: "mx2.acme.test", receiving_mx_port: 465, result_type: "cert-expired", additional_info_uri: "https://example.com/cert" },
    ]),
    makeTlsrptReport("acme.test", "Microsoft Corporation", "mock-microsoft-tls-1", T0 - DAY, T0, [
      { sending_mta_ip: "203.0.113.55", receiving_mta_ip: "198.51.100.20", mx_host: "mx1.acme.test", receiving_mx_port: 25, result_type: "tlsa-invalid" },
    ]),
    makeTlsrptReport("mail.acme.test", "Google LLC", "mock-google-tls-old", T0 - 20 * DAY, T0 - 19 * DAY, [
      { sending_mta_ip: "203.0.113.10", receiving_mta_ip: "198.51.100.20", mx_host: "mx.mail.acme.test", receiving_mx_port: 25, result_type: "starttls-received" },
    ]),
  );
}

function seedNorthwind(): ProjectStore {
  const s = emptyStore({ id: "prj_2", slug: "northwind", name: "Northwind", role: "developer", domains: 2, created_at: iso(T0 - 30 * DAY), joined_at: iso(T0 - 30 * DAY) }, iso(T0 - 30 * DAY));
  s.members = [
    member("Marta Kowal", "marta.kowal@example.com", "owner", 150),
    { ...member("Sam Ortiz", "sam.ortiz@example.com", "developer", 140), id: me.user.id },
  ];
  makeDomain(s, "mail.northwind.test", T0 - DAY, { missing: [0] });
  makeDomain(s, "in.northwind.test", T0 - DAY, { receiving: true });
  return s;
}


export const stores = new Map<string, ProjectStore>();
for (const s of [seedAcme(), seedNorthwind()]) {
  stores.set(s.project.slug, s);
  me.projects.push(s.project);
}

// ---------- Project management (mirrors internal/api/projects.go) ----------
export const projectRecord = (s: ProjectStore): S["ProjectRecord"] => ({
  id: s.project.id,
  slug: s.project.slug,
  name: s.project.name,
  default_provider_id: s.record.default_provider_id ?? null,
  brand_color: s.record.brand_color ?? null,
  brand_name: s.record.brand_name ?? null,
  created_at: s.created_at,
});

/** Creates the store and registers the project like POST /v1/projects. */
export function addProject(slug: string, name: string, options: { member?: boolean; role?: S["Project"]["role"] } = {}): ProjectStore {
  const created = iso(Date.now());
  const role = options.role ?? "owner";
  const s = emptyStore({ id: newId("prj_"), slug, name, role, domains: 0, created_at: created, joined_at: created }, created);
  s.members = [{ id: me.user.id, name: me.user.name, email: me.user.email, role, created_at: created }];
  stores.set(slug, s);
  if (options.member ?? true) me.projects.push(s.project);
  return s;
}

export function removeProject(slug: string) {
  stores.delete(slug);
  const i = me.projects.findIndex((p) => p.slug === slug);
  if (i >= 0) me.projects.splice(i, 1);
}
