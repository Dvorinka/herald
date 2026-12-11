// Dev-only fixtures for the mock API (web/mock/plugin.ts). Fictional data only:
// example.com / example.net / example.org recipients, acme.test domains.
// Never imported by src/, never shipped.
import { createHash } from "node:crypto";

import type { components } from "../src/api/schema";

type S = components["schemas"];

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
  emails: S["Email"][];
  events: Map<string, S["Event"][]>;
  inbound: S["Inbound"][];
  raw: Map<string, string>;
  domains: S["Domain"][];
  records: Map<string, S["DnsRecord"][]>;
  /** For domains added at runtime: when their records "appear" in DNS. */
  dnsClock: Map<string, number>;
  endpoints: S["WebhookEndpoint"][];
  deliveries: S["WebhookDelivery"][];
  apiKeys: S["ApiKey"][];
  suppressions: S["Suppression"][];
  idempotency: Map<string, { body: string; response: S["SendEmailResponse"]; expiresAt: number }>;
  extraRecipients: Map<string, { cc: string[]; bcc: string[] }>;
  /** For emails sent at runtime: the status they settle on, and when. */
  outcomes: Map<string, { at: number }>;
  templates: S["TemplateSummary"][];
  contacts: S["Contact"][];
  subscriptions: S["Subscription"][];
  topics: S["Topic"][];
  segments: S["Segment"][];
  broadcasts: S["Broadcast"][];
  /** One row per contact a broadcast has reached; email_id is null for suppressed/failed sends. */
  broadcastSends: { broadcast_id: string; contact_id: string; email_id: string | null; status: "suppressed" | "failed" | "queued" }[];
  triggers: S["Trigger"][];
}

export const me: S["Me"] = {
  user: { id: "usr_7Hq2", name: "Sam Ortiz", email: "sam.ortiz@example.com" },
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
    subject_id: e.id,
    created_at: iso(created + dt),
    detail,
    response,
    ...(withActor ? actor : { actor_api_key_id: null, actor_api_key_name: null, actor_user_id: null, actor_user_name: null }),
  });
  const to = e.to[0] ?? "";
  const host = to.split("@")[1] ?? "example.com";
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
  store.emails.sort((a, b) => b.created_at.localeCompare(a.created_at));
  for (const e of store.emails) {
    const evs = emailEvents(e, new Date(e.created_at).getTime());
    if (e.id === pinned.id) {
      // A delivery confirmation that lands after the bounce: recorded on
      // the timeline as late audit data, the status stays bounced.
      evs.push({
        id: newId("ev_"),
        type: "email.delivered",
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

export function addEmail(store: ProjectStore, body: S["SendEmailRequest"]): S["Email"] {
  const now = Date.now();
  // subject is optional when template_id provides it; the mock does not
  // render templates, so a template send shows an empty subject in dev.
  const e = makeEmail(newId("em_"), "queued", now, body.to[0] ?? "", body.subject ?? "", body.tags ?? {});
  e.from = body.from;
  e.to = body.to;
  e.html = body.html ?? null;
  e.text = body.text ?? null;
  e.template_id = body.template_id ?? null;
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
  store.outcomes.set(e.id, { at: now });
  store.events.set(e.id, emailEvents(e, now).slice(0, 1));
  return e;
}

// ---------- Stats ----------
const H_DELIVERED = [210, 160, 120, 90, 70, 60, 55, 50, 60, 90, 180, 320, 560, 780, 860, 900, 880, 820, 760, 690, 720, 700, 610, 340];
const H_COMPLAINED = [0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0];
const H_BOUNCED = [2, 1, 1, 1, 0, 0, 0, 0, 1, 1, 2, 3, 5, 7, 8, 7, 6, 7, 6, 22, 8, 6, 5, 3];
const H_FAILED = [1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 1, 1, 1, 0, 1, 1, 0, 2, 1, 0, 1, 0];
const H_SUPPRESSED = [0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 1, 0, 1, 1, 0, 1, 2, 0, 1, 0, 1];

export function stats(store: ProjectStore, range: S["StatsRange"]): S["Stats"] {
  const empty = store.emails.length === 0;
  const buckets: S["Stats"]["buckets"] = [];
  const thisHour = Math.floor(T0 / HOUR) * HOUR;
  if (range === "24h") {
    for (let i = 0; i < 24; i++) {
      const c = empty
        ? { delivered: 0, bounced: 0, complained: 0, failed: 0, suppressed: 0 }
        : { delivered: H_DELIVERED[i] ?? 0, bounced: H_BOUNCED[i] ?? 0, complained: H_COMPLAINED[i] ?? 0, failed: H_FAILED[i] ?? 0, suppressed: H_SUPPRESSED[i] ?? 0 };
      buckets.push({ start: iso(thisHour - (23 - i) * HOUR), sent: c.delivered + c.bounced + c.complained + c.failed + c.suppressed, ...c });
    }
  } else {
    const days = range === "7d" ? 7 : 30;
    const r = rng(days);
    const today = Math.floor(T0 / DAY) * DAY;
    for (let i = 0; i < days; i++) {
      const weekend = new Date(today - (days - 1 - i) * DAY).getUTCDay() % 6 === 0;
      const base = empty ? 0 : Math.round((weekend ? 6200 : 11800) * (0.85 + r() * 0.3));
      const bounced = empty ? 0 : Math.round(base * (0.008 + r() * 0.01));
      const complained = empty ? 0 : Math.round(base * r() * 0.0004);
      const failed = empty ? 0 : Math.round(base * 0.0012);
      const suppressed = empty ? 0 : Math.round(base * 0.0015);
      buckets.push({ start: iso(today - (days - 1 - i) * DAY), sent: base + bounced + complained + failed + suppressed, delivered: base, bounced, complained, failed, suppressed });
    }
  }
  const totals = { sent: 0, delivered: 0, bounced: 0, complained: 0, failed: 0, suppressed: 0 };
  for (const b of buckets) {
    totals.sent += b.sent;
    totals.delivered += b.delivered;
    totals.bounced += b.bounced;
    totals.complained += b.complained;
    totals.failed += b.failed;
    totals.suppressed += b.suppressed;
  }
  return {
    range,
    totals,
    received: empty ? 0 : range === "24h" ? 1204 : range === "7d" ? 8231 : 33870,
    thresholds: { bounce_rate: 0.02, complaint_rate: 0.001 },
    buckets,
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
    id: newId("ev_"), type, subject_id: m.id, created_at: iso(t + dt), detail, response: null,
  });
  const out = [ev("inbound.stored", 0, "Raw message stored before the 202 was sent")];
  if (m.error?.code === "parse_failed") out.push(ev("inbound.failed", 120, m.error.message));
  else out.push(ev("inbound.received", 120, `Pushed to POST /v1/inbound, ${(m.size_bytes / 1024).toFixed(1)} KB`));
  if (m.status === "routed") out.push(ev("inbound.routed", 300, `Routed by ${m.route ?? "default"}`));
  if (m.error?.code === "route_failed") out.push(ev("inbound.route_failed", 10_300, m.error.message));
  return out;
}

function makeInbound(store: ProjectStore, id: string, at: number, from: string, to: string, subject: string, kind: "ok" | "broken" | "route") {
  const raw = rawMessage({ from, to, subject, date: at, id, broken: kind === "broken" });
  const parts: S["MimePart"][] = [
    { path: "", content_type: "multipart/mixed", size_bytes: raw.length, depth: 0, filename: null, error: null },
    { path: "1", content_type: "multipart/alternative", size_bytes: 612, depth: 1, filename: null, error: null },
    { path: "1.1", content_type: "text/plain", size_bytes: 92, depth: 2, filename: null, error: null },
    { path: "1.2", content_type: "text/html", size_bytes: 148, depth: 2, filename: null, error: kind === "broken" ? "Invalid base64 at byte 1,184" : null },
    { path: "2", content_type: "application/pdf", size_bytes: 148_210, depth: 1, filename: "INV-2026-0139.pdf", error: null },
  ];
  const headers = raw.split("\r\n\r\n")[0]?.replace(/\r\n\t/g, " ").split("\r\n").map((l) => {
    const i = l.indexOf(":");
    return { name: l.slice(0, i), value: l.slice(i + 1).trim() };
  }) ?? [];
  const m: S["Inbound"] = {
    id,
    status: kind === "ok" ? "routed" : "failed",
    from,
    to: [to],
    cc: [],
    recipients: [to],
    subject,
    date: iso(at),
    size_bytes: Buffer.byteLength(raw) + 148_210,
    received_at: iso(at),
    message_id: `<${id.toLowerCase()}@mail.example.net>`,
    in_reply_to: "",
    sha256: createHash("sha256").update(raw).digest("hex"),
    auth: { spf: "pass", dkim: "pass", dmarc: "pass" },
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

function seedInbound(store: ProjectStore) {
  makeInbound(store, "in_5Tg8wQ2nHk3c", T0 - 47 * MIN, "Morgan Diaz <morgan.diaz@example.net>", "billing@in.acme.test", "Re: Invoice INV-2026-0139", "broken");
  // Pinned swept inbound: raw nulled by the retention sweeper after 90 days.
  makeInbound(store, "in_5Tg8wQ2nHk3d", T0 - 120 * DAY, "Morgan Diaz <morgan.diaz@example.net>", "billing@in.acme.test", "Re: Invoice INV-2026-0101", "ok");
  const sweptIn = store.inbound.find((m) => m.id === "in_5Tg8wQ2nHk3d");
  if (sweptIn) sweptIn.raw_present = false;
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
    id: newId("ev_"), type, subject_id: m.id, created_at: iso(now + dt), detail, response: null,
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

// ---------- Domains ----------
function recordsFor(name: string, receiving: boolean): S["DnsRecord"][] {
  if (receiving) {
    return [{ purpose: "Inbound mail", type: "MX", host: name, value: "10 inbound-smtp.eu-west-1.amazonaws.com", required: true, state: "found", found: null }];
  }
  return [
    { purpose: "SPF sender policy", type: "TXT", host: name, value: "v=spf1 include:amazonses.com ~all", required: true, state: "found", found: null },
    { purpose: "DMARC policy", type: "TXT", host: `_dmarc.${name}`, value: `v=DMARC1; p=quarantine; rua=mailto:postmaster@${name}`, required: false, state: "found", found: null },
  ];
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

function makeDomain(store: ProjectStore, name: string, created: number, opts: { receiving?: boolean; missing?: number[]; dmarcFound?: string; region?: string }) {
  const recs = recordsFor(name, opts.receiving ?? false);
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
    sending: !opts.receiving,
    receiving: opts.receiving ?? false,
    provider: "ses",
    region: opts.region ?? "eu-west-1",
    records_required: 0,
    records_found: 0,
    checked_at: iso(T0 - 40_000),
    created_at: iso(created),
  };
  store.domains.push(d);
  store.records.set(d.id, recs);
  recount(d, recs);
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

export function addDomain(store: ProjectStore, name: string, region?: string) {
  const d = makeDomain(store, name, Date.now(), { missing: [0, 1], region });
  store.dnsClock.set(d.id, Date.now());
  checkDns(store, d);
  return d;
}

// ---------- Webhooks ----------
function seedWebhooks(store: ProjectStore) {
  const failingSince = T0 - 2 * HOUR - 14 * MIN;
  const billing: S["WebhookEndpoint"] = {
    id: "we_4kP9sLm2Qx7v",
    url: "https://billing.acme.test/hooks/herald",
    description: "Billing app",
    events: ["email.*"],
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
        request_body: JSON.stringify({ type, created_at: iso(at), data: { email_id: "em_2xK9fQ7mRw4k", to: ["jordan.lee@example.com"], tags: { invoice: "INV-2026-0142" } } }, null, 2),
        response_body: down ? "<html><head><title>502 Bad Gateway</title></head><body><center><h1>502 Bad Gateway</h1></center></body></html>" : '{"ok":true}',
      });
    }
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
    request_body: JSON.stringify({ type: "webhook.test", created_at: iso(now), data: {} }, null, 2),
    response_body: null,
  };
  attempt(store, d);
  store.deliveries.unshift(d);
  return d;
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
  const ak = Object.keys(a).sort();
  const bk = Object.keys(b).sort();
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
  return true;
}

export function segmentMatches(store: ProjectStore, def: S["SegmentDefinition"]): S["Contact"][] {
  return store.contacts.filter((c) => matchesSegment(store, c, def)).sort((a, b) => b.created_at.localeCompare(a.created_at) || b.id.localeCompare(a.id));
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
}

/** Live stats derived from the broadcast's sends and their emails, as in broadcastStats. */
export function broadcastStatsOf(store: ProjectStore, broadcastId: string): BroadcastStats {
  const st: BroadcastStats = { recipient_count: 0, suppressed_count: 0, failed_count: 0, pending_count: 0, sent_count: 0, delivered_count: 0, bounced_count: 0, complained_count: 0 };
  for (const send of store.broadcastSends.filter((s) => s.broadcast_id === broadcastId)) {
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
  return { ...b, ...broadcastStatsOf(store, b.id) };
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

function isSuppressed(store: ProjectStore, email: string): boolean {
  const domain = email.split("@")[1] ?? "";
  return store.suppressions.some((s) => s.address === email || s.domain === domain);
}

/** Fan-out on start: suppressed and unrenderable contacts are recorded without an email; the rest get a queued send. */
export function fanOut(store: ProjectStore, b: S["Broadcast"]) {
  const tpl = store.templates.find((t) => t.id === b.template_id);
  for (const c of broadcastAudience(store, b.segment_id, b.topic_id)) {
    if (store.broadcastSends.some((s) => s.broadcast_id === b.id && s.contact_id === c.id)) continue;
    if (isSuppressed(store, c.email_address)) {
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
      variables: Object.fromEntries(Object.entries(vars).map(([k, v]) => [k, typeof v === "string" ? v : JSON.stringify(v)])),
      tags: { broadcast: b.id },
    });
    store.broadcastSends.push({ broadcast_id: b.id, contact_id: c.id, email_id: e.id, status: "queued" });
  }
}

function seedTemplates(store: ProjectStore) {
  store.templates.push(
    { id: "tp_2xK9fQ7mRw4k", name: "Welcome email", version: 2, subject: "Welcome to Acme", variables: ["first_name"], created_at: iso(T0 - 200 * DAY), updated_at: iso(T0 - 30 * DAY) },
    { id: "tp_2xK9fQ7mRw4l", name: "Invoice reminder", version: 1, subject: "Your invoice is overdue", variables: ["first_name", "invoice"], created_at: iso(T0 - 90 * DAY), updated_at: iso(T0 - 90 * DAY) },
    { id: "tp_2xK9fQ7mRw4m", name: "Product news", version: 3, subject: "What is new this month", variables: ["first_name"], created_at: iso(T0 - 60 * DAY), updated_at: iso(T0 - 6 * DAY) },
  );
}

function seedAudience(store: ProjectStore) {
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
    // SAFETY: the generated Contact.properties type is Record<string, never> for a free-form object; the seed values are scalars.
    const c: S["Contact"] = { id: newId("con_"), email_address: email, properties: properties as S["Contact"]["properties"], created_at: iso(T0 - days * DAY), updated_at: iso(T0 - days * DAY) };
    store.contacts.push(c);
    for (const [suffix, status] of Object.entries(subs)) {
      store.subscriptions.push({ contact_id: c.id, topic_id: suffix === "k" ? productNews.id : billingUpdates.id, status, updated_at: c.created_at });
    }
  }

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
    scheduled_at: null,
    recipient_count: 0,
    suppressed_count: 0,
    failed_count: 0,
    pending_count: 0,
    sent_count: 0,
    delivered_count: 0,
    bounced_count: 0,
    complained_count: 0,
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

  store.broadcasts.push({
    id: newId("bc_"),
    name: "January billing update",
    template_id: "tp_2xK9fQ7mRw4l",
    from: "billing@mail.acme.test",
    segment_id: store.segments.find((s) => s.name === "Pro plan")?.id ?? null,
    topic_id: null,
    status: "draft",
    scheduled_at: null,
    recipient_count: 0,
    suppressed_count: 0,
    failed_count: 0,
    pending_count: 0,
    sent_count: 0,
    delivered_count: 0,
    bounced_count: 0,
    complained_count: 0,
    created_at: iso(T0 - 1 * DAY),
    updated_at: iso(T0 - 1 * DAY),
  });
}

// ---------- Projects ----------
function emptyStore(project: S["Project"]): ProjectStore {
  return {
    project,
    emails: [],
    events: new Map(),
    inbound: [],
    raw: new Map(),
    domains: [],
    records: new Map(),
    dnsClock: new Map(),
    endpoints: [],
    deliveries: [],
    apiKeys: [],
    suppressions: [],
    idempotency: new Map(),
    extraRecipients: new Map(),
    outcomes: new Map(),
    templates: [],
    contacts: [],
    subscriptions: [],
    topics: [],
    segments: [],
    broadcasts: [],
    broadcastSends: [],
    triggers: [],
  };
}

function seedAcme(): ProjectStore {
  const s = emptyStore({ id: "prj_1", slug: "acme-billing", name: "Acme Billing", role: "owner", domains: 4 });
  seedEmails(s);
  seedInbound(s);
  makeDomain(s, "mail.acme.test", T0 - 120 * DAY, {});
  makeDomain(s, "news.acme.test", T0 - 2 * DAY, { missing: [0], dmarcFound: "v=DMARC1; p=none" });
  makeDomain(s, "acme.test", T0 - 200 * DAY, {});
  makeDomain(s, "in.acme.test", T0 - 120 * DAY, { receiving: true });
  seedWebhooks(s);
  s.apiKeys.push(
    { id: "key_7Hq2mPx4K9", name: "Billing app", prefix: "hk_live_9f2c1a", scopes: ["send", "read", "inbound"], created_at: iso(T0 - 120 * DAY), last_used_at: iso(T0 - 5 * MIN) },
    { id: "key_3Bc8wQl6N1", name: "Old CI key", prefix: "hk_live_44be9d", scopes: ["send"], created_at: iso(T0 - 200 * DAY), last_used_at: iso(T0 - 60 * DAY), revoked_at: iso(T0 - 60 * DAY) },
  );
  seedSuppressions(s);
  seedTemplates(s);
  seedAudience(s);
  return s;
}

export const stores = new Map<string, ProjectStore>();
for (const s of [seedAcme(), emptyStore({ id: "prj_2", slug: "northwind", name: "Northwind", role: "developer", domains: 0 })]) {
  stores.set(s.project.slug, s);
  me.projects.push(s.project);
}
