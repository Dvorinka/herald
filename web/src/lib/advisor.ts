/**
 * Self-hosting migration advisor. Each entry is a list of English catalogue
 * keys rendered through tText() in the Posture panel plus an optional copyable
 * environment hint. Keys live in messages-cs.ts for Czech parity.
 */
export interface SelfHostingAdvice {
  steps: readonly string[];
  env?: string;
}

const ADVICE = {
  database: {
    steps: [
      "Keep PostgreSQL on your own host or private network; herald needs no Redis or message broker.",
      "Point HERALD_DATABASE_URL at it and size HERALD_DB_MAX_CONNS / HERALD_DB_MIN_CONNS for the host.",
    ],
    env: "HERALD_DATABASE_URL=postgres://herald:***@db.internal:5432/herald?sslmode=require",
  },
  storage: {
    steps: [
      "Switch HERALD_STORAGE=postgres to keep raw MIME and attachments inside PostgreSQL bytea.",
      "Or point HERALD_S3_ENDPOINT at your own MinIO server and keep the access keys local.",
    ],
    env: "HERALD_STORAGE=postgres",
  },
  auth: {
    steps: [
      "Unset HERALD_OIDC_ISSUER to return to local Argon2id passwords, Postgres sessions and TOTP 2FA.",
      "Or run a self-hosted OIDC provider such as Keycloak or Authentik on your own network and update the issuer.",
    ],
    env: "HERALD_OIDC_ISSUER=",
  },
  outbound_mail: {
    steps: [
      "Add a direct or local smtp provider row and make it the domain or project default under Providers.",
      "For fully sovereign delivery set HERALD_OUTBOUND_PROVIDER=direct or a local Postfix/Stalwart relay and verify with herald doctor direct.",
    ],
    env: "HERALD_OUTBOUND_PROVIDER=direct",
  },
  inbound_mail: {
    steps: [
      "Enable the built-in SMTP MX listener with HERALD_SMTP_MX_ADDR=:25 and your own TLS certificates.",
      "Or run a local relay forwarding raw mail to POST /v1/inbound, then remove external inbound sources you do not need.",
    ],
    env: "HERALD_SMTP_MX_ADDR=:25",
  },
  sms: {
    steps: [
      "Run android/sms-agent on a phone with your own SIM and enroll it as an SMS sender.",
      "Or deploy a local HTTP SMS gateway pointing at your own modem or SMPP bridge.",
    ],
    env: "# SMS -> Senders: add an Android sender or local HTTP endpoint",
  },
  push: {
    steps: [
      "Switch to a self-hosted ntfy server or Gotify instance on your own infrastructure.",
      "Set the push sender's server_url to that private host and allowlist it when it stays on a LAN.",
    ],
    env: "# Push -> Senders: self-hosted ntfy server_url=https://ntfy.internal",
  },
  voice: {
    steps: [
      "Deploy deploy/voice-bridge/ next to Asterisk or FreeSWITCH and add it as an http voice sender.",
      "Allowlist the bridge address with HERALD_WEBHOOK_PRIVATE_ALLOWLIST and configure its callback secret.",
    ],
    env: "HERALD_WEBHOOK_PRIVATE_ALLOWLIST=10.0.0.10/32",
  },
  observability: {
    steps: [
      "Unset HERALD_OTLP_ENDPOINT (and OTEL_EXPORTER_OTLP_*) to keep logs and Prometheus metrics local.",
      "Or point the endpoint at a self-hosted OpenTelemetry Collector on your own network.",
    ],
    env: "HERALD_OTLP_ENDPOINT=",
  },
  network_helpers: {
    steps: [
      "Set HERALD_DNSBL_DOMAIN_ZONES=none and HERALD_DNSBL_IP_ZONES=none to skip external blocklist DNS queries.",
      "Or set HERALD_AIRGAP=true to disable optional external helpers and skip public-IP discovery in doctor direct.",
    ],
    env: "HERALD_AIRGAP=true",
  },
} satisfies Record<string, SelfHostingAdvice>;

export function selfHostingAdvice(id: string): SelfHostingAdvice {
  for (const [key, value] of Object.entries(ADVICE)) {
    if (key === id) return value;
  }
  return { steps: ["Review this subsystem's manual settings and point it at a service you operate."] };
}

export const ADVISOR_IDS: readonly string[] = Object.keys(ADVICE);
