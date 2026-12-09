// Everything the landing page says that is data rather than layout.

export const REPO = "https://github.com/Dvorinka/herald";
export const doc = (p: string) => `${REPO}/blob/main/${p}`;

export const NAV = [
  { id: "how", label: "How it works" },
  { id: "dashboard", label: "Dashboard" },
  { id: "run", label: "Run it" },
] as const;

/** Example events for the hero ledger. Fictional addresses only. */
export interface HeardEvent {
  type: string;
  status: string;
  subject: string;
  detail: string;
}

export const HEARD: HeardEvent[] = [
  { type: "email.queued", status: "queued", subject: "ana@example.com", detail: "202 Accepted" },
  { type: "email.sent", status: "sent", subject: "ana@example.com", detail: "via SES" },
  { type: "inbound.received", status: "routed", subject: "invoices@in.acme.test", detail: "stored first" },
  { type: "email.delivered", status: "delivered", subject: "ana@example.com", detail: "250 2.0.0 OK" },
  { type: "email.delayed", status: "delayed", subject: "ops@example.org", detail: "451 try later" },
  { type: "domain.verified", status: "verified", subject: "mail.acme.test", detail: "SPF, DKIM, DMARC" },
  { type: "email.bounced", status: "bounced", subject: "old@example.net", detail: "550 5.1.1" },
  { type: "email.suppressed", status: "suppressed", subject: "old@example.net", detail: "skipped" },
  { type: "email.complained", status: "complained", subject: "sam@example.com", detail: "marked as spam" },
  { type: "email.delivered", status: "delivered", subject: "ops@example.org", detail: "250 2.0.0 OK" },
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
  "git clone https://github.com/Dvorinka/herald.git",
  "cd herald && cp .env.example .env",
  "docker compose up -d --build --wait",
  "curl localhost:8080/readyz",
];

export const SCREENS = [
  { id: "overview", label: "Overview", caption: "Volume, delivery rates and what needs attention, with the call coming out of the mark." },
  { id: "email", label: "Email", caption: "One message as a journey, with the provider's answer in plain words above the raw response." },
  { id: "inbound-raw", label: "Inbound", caption: "The raw message, byte for byte, checked against the SHA-256 herald stored when it arrived." },
  { id: "domains", label: "Domains", caption: "The DNS records to publish, checked live until every one is found." },
  { id: "webhooks", label: "Webhooks", caption: "A failing endpoint gets a countdown. herald keeps retrying and drops nothing meanwhile." },
  { id: "palette", label: "Command palette", caption: "Every screen and action from the keyboard, each one named after the API call it makes." },
] as const;

export type ScreenId = (typeof SCREENS)[number]["id"];

export const NOT = [
  { what: "Lose a message", why: "Inbound is stored before it is acknowledged, outbound before it is attempted. A crash means a delay, never a gap." },
  { what: "Phone home", why: "No telemetry. Nothing about your mail or how you use herald leaves your server." },
  { what: "Tie you to one provider", why: "SES, any SMTP relay, or your own port 25. Change the route per domain and your app never notices." },
  { what: "Meter your mail", why: "No plans, no quotas, no daily cap. If a provider carries your mail, theirs is the only bill." },
];
