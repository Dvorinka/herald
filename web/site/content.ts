// Everything the landing page says that is data rather than layout.

export const REPO = "https://github.com/Dvorinka/herald";
export const doc = (p: string) => `${REPO}/blob/main/${p}`;

export const NAV = [
  { id: "routes", label: "Routes" },
  { id: "how", label: "How it works" },
  { id: "dashboard", label: "Dashboard" },
  { id: "cost", label: "Cost" },
  { id: "run", label: "Run it" },
] as const;

/** One event the app hears. `at` is a label for the example run, not a measurement. */
export interface Step {
  type: string;
  status: string;
  detail: string;
  at: string;
}

/** An outcome the visitor can try in the hero. Every run is an illustration; nothing is sent. */
export interface Scenario {
  id: string;
  label: string;
  status: string;
  to: string;
  /** What this outcome is, in a sentence, before it is sent. */
  blurb: string;
  steps: Step[];
  /** Hard bounces and complaints suppress the address (ROADMAP 4.7). The next send is skipped. */
  again?: { blurb: string; steps: Step[] };
}

const queued: Step = { type: "email.queued", status: "queued", detail: "202 Accepted", at: "+0 ms" };
const sent: Step = { type: "email.sent", status: "sent", detail: "via SES", at: "+38 ms" };
const delivered: Step = { type: "email.delivered", status: "delivered", detail: "250 2.0.0 OK", at: "+412 ms" };

/** The run the hero plays by itself, and what the console shows before anyone presses Send. */
export const FIRST: Scenario = {
  id: "delivered",
  label: "Delivered",
  status: "delivered",
  to: "ana@example.com",
  blurb: "The usual day: accepted, handed to SES, confirmed by the recipient's server.",
  steps: [queued, sent, delivered],
};

export const SCENARIOS: Scenario[] = [
  FIRST,
  {
    id: "delayed",
    label: "Delayed",
    status: "delayed",
    to: "ops@example.org",
    blurb: "The recipient's server says try later. The mail is not lost, and your app is told it is waiting.",
    steps: [queued, sent, { type: "email.delayed", status: "delayed", detail: "451 try later", at: "+1.1 s" }, { ...delivered, at: "+2 m" }],
  },
  {
    id: "bounced",
    label: "Bounced",
    status: "bounced",
    to: "old@example.net",
    blurb: "The mailbox does not exist. herald suppresses the address. Send it again and watch what changes.",
    steps: [queued, sent, { type: "email.bounced", status: "bounced", detail: "550 5.1.1 no such user", at: "+640 ms" }],
    again: {
      blurb: "old@example.net is suppressed. The check runs before the provider, so nothing leaves and your bounce rate stays clean.",
      steps: [queued, { type: "email.suppressed", status: "suppressed", detail: "skipped, never sent", at: "+3 ms" }],
    },
  },
  {
    id: "complained",
    label: "Complaint",
    status: "complained",
    to: "sam@example.com",
    blurb: "The reader marks it as spam. herald records the complaint and suppresses the address.",
    steps: [queued, sent, delivered, { type: "email.complained", status: "complained", detail: "marked as spam", at: "+3 h" }],
    again: {
      blurb: "sam@example.com is suppressed. The next send is skipped before it reaches the provider.",
      steps: [queued, { type: "email.suppressed", status: "suppressed", detail: "skipped, never sent", at: "+3 ms" }],
    },
  },
];

const smsQueued: Step = { type: "sms.queued", status: "queued", detail: "202 Accepted", at: "+0 ms" };
const smsSent: Step = { type: "sms.sent", status: "sent", detail: "via Twilio", at: "+64 ms" };

/** SMS outcomes in the console: the same accept, suppression and receipt rules as email. */
export const SMS_SCENARIOS: Scenario[] = [
  {
    id: "delivered",
    label: "Delivered",
    status: "delivered",
    to: "+15551234567",
    blurb: "Accepted, handed to the SMS sender and confirmed by the carrier receipt.",
    steps: [smsQueued, smsSent, { type: "sms.delivered", status: "delivered", detail: "carrier receipt", at: "+1.4 s" }],
  },
  {
    id: "failed",
    label: "Failed",
    status: "failed",
    to: "+15557654321",
    blurb: "The carrier refuses the message; the failure is recorded and your app hears sms.failed.",
    steps: [smsQueued, smsSent, { type: "sms.failed", status: "failed", detail: "carrier rejected", at: "+2.1 s" }],
  },
  {
    id: "suppressed",
    label: "Opted out",
    status: "suppressed",
    to: "+15550001111",
    blurb: "STOP was received for this number. The suppression check runs before the SMS sender, so nothing leaves.",
    steps: [smsQueued, { type: "sms.suppressed", status: "suppressed", detail: "STOP on record", at: "+2 ms" }],
  },
];

const pushQueued: Step = { type: "push.queued", status: "queued", detail: "202 Accepted", at: "+0 ms" };

/** Push outcomes: one subscription, a queued notification and the sender's answer. */
export const PUSH_SCENARIOS: Scenario[] = [
  {
    id: "sent",
    label: "Sent",
    status: "sent",
    to: "psub_01J9Z3K7",
    blurb: "Queued for one subscription and accepted by WebPush, FCM or APNs on its bound sender.",
    steps: [pushQueued, { type: "push.sent", status: "sent", detail: "WebPush accepted", at: "+120 ms" }],
  },
  {
    id: "gone",
    label: "Gone",
    status: "failed",
    to: "psub_01J9Z3K8",
    blurb: "The browser or device dropped its subscription. herald marks it gone and tells your app to stop sending to it.",
    steps: [pushQueued, { type: "push.subscription_gone", status: "failed", detail: "endpoint expired", at: "+240 ms" }],
  },
];

export type ChannelId = "email" | "sms" | "push";

export interface Channel {
  id: ChannelId;
  label: string;
  endpoint: string;
  targetLabel: string;
  cta: string;
  busy: string;
  scenarios: readonly Scenario[];
}

/** One console, three channels: the message moves through the same outbox and event log. */
const EMAIL_CHANNEL: Channel = {
  id: "email",
  label: "Email",
  endpoint: "POST /v1/emails",
  targetLabel: "to",
  cta: "Send this email",
  busy: "Announcing",
  scenarios: [FIRST, ...SCENARIOS.slice(1)],
};
const SMS_CHANNEL: Channel = {
  id: "sms",
  label: "SMS",
  endpoint: "POST /v1/sms/messages",
  targetLabel: "number",
  cta: "Send this SMS",
  busy: "Sending",
  scenarios: SMS_SCENARIOS,
};
const PUSH_CHANNEL: Channel = {
  id: "push",
  label: "Push",
  endpoint: "POST /v1/push/messages",
  targetLabel: "sub",
  cta: "Send this push",
  busy: "Sending",
  scenarios: PUSH_SCENARIOS,
};

export const CHANNELS: readonly Channel[] = [EMAIL_CHANNEL, SMS_CHANNEL, PUSH_CHANNEL];
export const DEFAULT_CHANNEL: Channel = EMAIL_CHANNEL;

/** Plain facts under the hero. */
export const FACTS = [
  "Email, SMS and push in one core",
  "One Go binary and PostgreSQL",
  "FSL-1.1-ALv2, written clean-room",
  "OpenAPI first; MCP + Go, TS and Python SDKs",
  "English + Czech, WCAG 2.2 AA",
  "Resend-compatible /resend/*",
];

export const SEND_CURL = `curl https://herald.example.com/v1/emails \\
  -H "Authorization: Bearer hk_live_..." \\
  -H "Idempotency-Key: inv-2026-014" \\
  -d '{"from": "Billing <billing@acme.test>",
       "to": ["ana@example.com"],
       "subject": "Invoice INV-2026-014",
       "html": "<p>Thanks, Ana.</p>"}'`;

export const RECEIVE_CURL = `curl https://herald.example.com/v1/inbound \\
  -H "Authorization: Bearer <ingest token>" \\
  -H "Content-Type: message/rfc822" \\
  -H "X-Herald-Rcpt-To: invoices@in.acme.test" \\
  --data-binary @message.eml`;

export const WEBHOOK_REQUEST = `POST /hooks/herald HTTP/1.1
webhook-id: msg_01M9CQ20JKRFE2ZTPD8GBYFG67
webhook-timestamp: 1765262400
webhook-signature: v1,<HMAC-SHA256 of id.timestamp.body>

{"type": "email.delivered",
 "data": {"id": "em_01M9CQ1M59S2F7WAPXWZGSYK0Z", "status": "delivered"}}`;

/** The walkthrough: one chapter per thing herald does with a message. */
export const CHAPTERS = [
  {
    id: "send",
    n: "01",
    label: "Send",
    line: "One request in. Checked, queued, handed on.",
    body: "herald checks the suppression list before anything leaves, keeps the message in a Postgres outbox and hands it to your provider. An Idempotency-Key means a retried request never sends twice.",
    code: SEND_CURL,
    codeLabel: "Send an email",
    deviceHead: "One email, start to finish",
  },
  {
    id: "receive",
    n: "02",
    label: "Receive",
    line: "Stored before it is acknowledged.",
    body: "Push the raw message over HTTPS, or point your MX at herald. Either way it is written to Postgres before anyone hears 202, and you can fetch it back byte for byte.",
    code: RECEIVE_CURL,
    codeLabel: "Push an inbound message",
    deviceHead: "What happens when a message arrives",
  },
  {
    id: "notify",
    n: "03",
    label: "Notify",
    line: "Your app hears every step.",
    body: "Every transition is a webhook signed with the Standard Webhooks scheme. If your endpoint is down, herald keeps trying on a schedule, and after five days of failure it switches the endpoint off and says so.",
    code: WEBHOOK_REQUEST,
    codeLabel: "A signed webhook",
    deviceHead: "Retries after a failed delivery",
  },
] as const;

export type ChapterId = (typeof CHAPTERS)[number]["id"];

/** Retry schedule after a failed webhook delivery (ROADMAP.md 4.6). */
export const RETRIES: { label: string; after: number }[] = [
  { label: "now", after: 0 },
  { label: "5 s", after: 5 },
  { label: "5 m", after: 300 },
  { label: "30 m", after: 1800 },
  { label: "2 h", after: 7200 },
  { label: "5 h", after: 18000 },
  { label: "10 h", after: 36000 },
  { label: "10 h", after: 36000 },
];

export const RUN = [
  "curl -fsSL https://raw.githubusercontent.com/Dvorinka/herald/main/scripts/install.sh | sh",
  "git clone https://github.com/Dvorinka/herald.git",
  "cd herald && cp .env.example .env",
  "docker compose up -d --build --wait",
  "curl localhost:8080/readyz",
];

export const RUN_FACTS = [
  { k: "One Go binary and PostgreSQL", v: "No queue, no cache, no second service. A Postgres outbox does the work, so a second replica is safe." },
  { k: "Your mail stays in your database", v: "Raw inbound messages, events and suppressions live in your Postgres. Nothing reports back anywhere." },
  { k: "The contract comes first", v: "The OpenAPI spec is written before the code; the dashboard client, Go, TypeScript and Python SDKs, CLI and MCP tools all follow it." },
  { k: "FSL-1.1-ALv2, written clean-room", v: "No code taken from the projects it learned from. Dependencies stay MIT, Apache or BSD; the Terraform provider and n8n node live in their own modules." },
];

/** The dashboard's screens. `file` is the screenshot's name in docs/web/screens; each has a light and a dark one. */
export const SCREENS = [
  { id: "overview", file: "overview", label: "Overview", desc: "Volume, delivery rates and what needs attention, with the call coming out of the mark." },
  { id: "email", file: "email", label: "One email", desc: "A message as a journey, with the provider's answer in plain words above the raw response." },
  { id: "inbound", file: "inbound-raw", label: "Inbound", desc: "The raw message, byte for byte, checked against the SHA-256 herald stored when it arrived." },
  { id: "analytics", file: "analytics", label: "Analytics", desc: "Delivery, opens, clicks and bounce or complaint trends, broken down by provider, template, topic or domain." },
  { id: "domains", file: "domains", label: "Domains", desc: "The DNS records to publish, checked live until every one is found." },
  { id: "webhooks", file: "webhooks", label: "Webhooks", desc: "A failing endpoint gets a countdown. herald keeps retrying and drops nothing meanwhile." },
  { id: "palette", file: "palette", label: "Command palette", desc: "Every screen and action from the keyboard, each one named after the API call it makes." },
  { id: "sms", file: "sms-conversations", label: "SMS", desc: "Two-way SMS threads grouped by number, with suppression guard, GSM-7/UCS-2 segment counter and inline reply." },
  { id: "sms-senders", file: "sms-senders", label: "SMS senders", desc: "Seven sender kinds from one window: Twilio, Telnyx, Plivo, Vonage, SNS, HTTP or an Android device." },
  { id: "sms-lookup", file: "sms-lookup", label: "Number lookup", desc: "Offline E.164 validation with a live format check, or carrier and line type through a Twilio or Telnyx sender." },
  { id: "costs", file: "costs", label: "Costs", desc: "Automatic email and SMS volume, editable rates, manual monthly costs, a cost-over-time chart and Invico reference prices." },
  { id: "setup", file: "setup", label: "Setup", desc: "A guided path from the first domain to a delivered test message, with every DNS record explained." },
  { id: "phone", file: "phones", label: "On a phone", desc: "Composed for a 390 px screen, not squeezed onto one." },
] as const;

export type ScreenId = (typeof SCREENS)[number]["id"];

export const NOT = [
  { what: "Lose a message", why: "Inbound is stored before it is acknowledged, outbound before it is attempted. A crash means a delay, never a gap." },
  { what: "Phone home", why: "No telemetry. Nothing about your mail or how you use herald leaves your server." },
  { what: "Tie you to one provider", why: "SES, any SMTP relay, or your own port 25. Change the route per domain and your app never notices." },
  { what: "Meter your mail", why: "No plans, no quotas, no daily cap. If a provider carries your mail, theirs is the only bill." },
];

/**
 * The switchboard: ways in and ways out, each with the milestone it ships in
 * (README "Your route, your choice", docs/transports.md). Whatever the pair,
 * the core and the events are the same; only data.source and data.provider
 * change.
 */
export interface Route {
  id: string;
  label: string;
  note: string;
  /** The value herald puts on the event: data.source or data.provider. */
  value: string;
  /** Half a sentence for the summary line. */
  says: string;
  since: "v0.1" | "v0.2" | "v0.4" | "v0.5";
}

export const WAYS_IN: Route[] = [
  { id: "push", label: "HTTPS push", note: "Cloudflare Worker, SES, curl", value: "push", says: "A Cloudflare Email Worker pushes the raw message over HTTPS and gets its 202 once it is stored", since: "v0.1" },
  { id: "mx", label: "Port 25", note: "herald is your MX", value: "smtp", says: "The sender's server hands the message to herald on port 25 and gets its 250 once it is stored", since: "v0.2" },
  { id: "provider", label: "Provider webhook", note: "SES, Mailgun, Postmark, SendGrid", value: "provider", says: "Mailgun forwards what it receives to herald and gets its 2xx once it is stored", since: "v0.4" },
  { id: "imap", label: "IMAP mailbox", note: "a mailbox you can't move", value: "imap", says: "herald pulls new mail from an existing mailbox and flags it only once it is stored", since: "v0.4" },
];

export const WAYS_OUT: Route[] = [
  { id: "ses", label: "Amazon SES", note: "through the SES API", value: "ses", says: "Amazon SES carries your app's reply out", since: "v0.1" },
  { id: "smtp", label: "SMTP relay", note: "any relay, or your Postfix", value: "smtp", says: "any SMTP relay carries your app's reply out", since: "v0.1" },
  { id: "api", label: "Provider API", note: "Postmark, Mailgun, Brevo and more", value: "http:postmark", says: "Postmark's API carries your app's reply out", since: "v0.5" },
  { id: "direct", label: "Direct", note: "to the recipient's own server", value: "direct", says: "herald delivers your app's reply straight to the recipient's server", since: "v0.5" },
];

/**
 * The cost estimator. Every number on the page is an illustration computed
 * from assumptions the visitor can edit, never a quote. The hosted rates are
 * example published prices collected from public pricing pages on 2026-12-09;
 * prices change, so the section says to check them.
 */

/** Volume presets, and the bounds the slider and the number input share. */
export const COST_PRESETS = [10_000, 50_000, 100_000, 500_000, 1_000_000] as const;
export const COST_VOLUME_MIN = 0;
export const COST_VOLUME_MAX = 2_000_000;
export const COST_VOLUME_STEP = 1_000;
export const COST_DEFAULT_VOLUME = 50_000;

/** The self-hosted assumption: herald is free to self-host; the provider bills per 1,000. */
export const COST_DEFAULT_RATE = 0.1;
export const COST_RATE_NOTE = "Amazon SES is about $0.10 per 1,000 (public pricing, checked 2026-12-09). Edit it to match your provider.";

/** A hosted API example, as published. `rate` is USD per 1,000 messages, derived from the note. */
export interface HostedRate {
  id: string;
  name: string;
  rate: number;
  /** The published price the rate is derived from, shown next to the name. */
  note: string;
}

export const HOSTED_RATES: HostedRate[] = [
  { id: "resend", name: "Resend", rate: 0.4, note: "$20 for 50,000 a month" },
  { id: "usesend", name: "useSend cloud", rate: 0.4, note: "$10 a month for 25,000" },
  { id: "nightmail", name: "Nightmail", rate: 0.2, note: "$0.20 per 1,000, prepaid" },
  { id: "reloop", name: "Reloop", rate: 0.2, note: "$10 for 50,000" },
  { id: "cloudflare", name: "Cloudflare", rate: 0.35, note: "$0.35 per 1,000, on Workers Paid" },
];

export const COST_SOURCE_NOTE =
  "Example rates from public pricing pages, collected 2026-12-09. They change; check them before quoting. Plunk lists EUR 1 per 1,000 and is left out rather than converted. Nothing on this page is a quote.";

export const COST_DIRECT_NOTE =
  "Direct delivery or your own SMTP relay adds no per-message fee. The server and the time to run it are still real costs; this counts only the per-message bill.";

/** Invico's own production provider list prices (SES email, SNS SMS Czechia), checked 2026-12-29. */
export const INVICO_EMAIL_RATE_PER_THOUSAND = 0.10;
export const INVICO_SMS_RATE_PER_MESSAGE = 0.06609;
export const INVICO_MAIL_VOLUMES = [10_000, 100_000, 1_000_000] as const;
export const INVICO_SMS_VOLUMES = [100, 1_000, 5_000] as const;
