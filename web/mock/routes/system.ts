import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";

import type { Route, S } from "../shared.ts";
import { dmarcReports, dmarcSummary, stats, tlsrptReports } from "../data.ts";
import { HttpError, dmarcBound, domainFilter, find, page, postureStateOf, storeFor } from "../shared.ts";

const RELEASES_URL = "https://github.com/Dvorinka/herald/releases";
const CHANGELOG_PATH = resolve(dirname(fileURLToPath(import.meta.url)), "../../../CHANGELOG.md");

function parseChangelog(markdown: string): S["ChangelogRelease"][] {
  const releases: S["ChangelogRelease"][] = [];
  let cur: S["ChangelogRelease"] | null = null;
  let curSec: S["ChangelogSection"] | null = null;
  let inItem = false;
  const flushSec = () => {
    if (cur && curSec && curSec.items.length > 0) cur.sections.push(curSec);
    curSec = null;
    inItem = false;
  };
  const flushRel = () => {
    flushSec();
    if (!cur) return;
    if (!cur.unreleased || cur.sections.length > 0) releases.push(cur);
    cur = null;
  };
  for (const raw of markdown.split("\n")) {
    const line = raw.replace(/\r$/, "");
    const trimmed = line.trim();
    const header = /^## \[([^\]]+)\](?:\s*-\s*(\S+))?\s*$/.exec(line);
    if (header) {
      flushRel();
      const version = (header[1] ?? "").trim();
      const date = (header[2] ?? "").trim();
      cur = { version, ...(date ? { date } : {}), unreleased: version.toLowerCase() === "unreleased", sections: [] };
      continue;
    }
    if (!cur) continue;
    if (line.startsWith("### ")) {
      flushSec();
      curSec = { heading: line.slice(4).trim(), items: [] };
      continue;
    }
    if (!curSec) continue;
    if (trimmed.startsWith("- ")) {
      curSec.items.push(trimmed.slice(2).trim());
      inItem = true;
      continue;
    }
    if (trimmed === "") {
      inItem = false;
      continue;
    }
    if (inItem && curSec.items.length > 0 && (line.startsWith("  ") || line.startsWith("\t"))) {
      curSec.items[curSec.items.length - 1] += ` ${trimmed}`;
    }
  }
  flushRel();
  return releases;
}

function mockChangelog(): S["ChangelogRelease"][] {
  try {
    return parseChangelog(readFileSync(CHANGELOG_PATH, "utf8"));
  } catch {
    return [];
  }
}

function day(v: string | null) {
  if (v === null) return null;
  if (!/^\d{4}-\d{2}-\d{2}$/.test(v) || Number.isNaN(Date.parse(v))) throw new HttpError(400, "invalid_filter", "dates must be YYYY-MM-DD.");
  return v;
}

export const routes: Route[] = [
  ["GET", /^\/v1\/instance\/health$/, () => [200, { status: "healthy", version: "1.12.0", workers: { running: 4, total: 4 }, queue_depth: 12, oldest_job_seconds: 3 } satisfies S["InstanceHealth"]]],
  ["GET", /^\/v1\/instance\/changelog$/, () => [200, { current_version: "1.12.0", releases_url: RELEASES_URL, releases: mockChangelog() } satisfies S["InstanceChangelog"]]],
  ["GET", /^\/v1\/instance\/posture$/, (_m, req) => {
    const s = storeFor(req);
    const outTypes = [...new Set(s.providers.map((p) => p.type))];
    const hasOutSelf = outTypes.some((kind) => kind === "direct" || kind === "smtp");
    const hasOutExt = outTypes.some((kind) => kind !== "direct" && kind !== "smtp");
    const outExt = outTypes.filter((kind) => kind !== "direct" && kind !== "smtp");
    const inTypes = [...new Set(s.inboundSources.filter((src) => src.enabled).map((src) => src.type))];
    const hasInSelf = inTypes.some((kind) => kind === "push" || kind === "smtp" || kind === "webhook");
    const hasInExt = inTypes.some((kind) => kind !== "push" && kind !== "smtp" && kind !== "webhook");
    const smsKinds = [...new Set(s.smsSenders.filter((x) => x.enabled).map((x) => x.kind))];
    const hasSmsSelf = smsKinds.includes("android");
    const hasSmsExt = smsKinds.some((k) => k !== "android");
    const pushKinds = [...new Set(s.pushSenders.filter((x) => x.enabled).map((x) => x.kind))];
    const hasPushSelf = pushKinds.some((k) => k === "gotify");
    const hasPushExt = pushKinds.some((k) => k !== "gotify");
    const voiceKinds = [...new Set(s.voiceSenders.filter((x) => x.enabled).map((x) => x.kind))];
    const voiceExtLabels: string[] = [];
    let hasVoiceSelf = false;
    for (const kind of voiceKinds) {
      if (kind === "twilio") voiceExtLabels.push("api.twilio.com");
      else if (kind === "telnyx") voiceExtLabels.push("api.telnyx.com");
      else if (kind === "plivo") voiceExtLabels.push("api.plivo.com");
      else if (kind === "http") {
        const sender = s.voiceSenders.find((x) => x.kind === "http" && x.enabled);
        const endpoint = sender?.config?.endpoint;
        let host = "";
        try {
          host = endpoint ? new URL(endpoint).hostname : "";
        } catch {
          host = "";
        }
        if (host && !/^(localhost|127\.|10\.|192\.168\.|172\.(1[6-9]|2\d|3[01])\.)/.test(host)) voiceExtLabels.push(host);
        else hasVoiceSelf = true;
      }
    }
    const hasVoiceExt = voiceExtLabels.length > 0;
    const stateOf = postureStateOf;
    const subsystems: S["PostureSubsystem"][] = [
      { id: "database", name: "Database & job queue", status: "self_hosted", active: ["postgres"], external_services: [], self_hosted_option: "PostgreSQL handles storage, outbox queues, rate limits, sessions, and event streams with zero external brokers.", manage_path: "settings" },
      { id: "storage", name: "MIME & attachment storage", status: "self_hosted", active: ["postgres"], external_services: [], self_hosted_option: "Store raw MIME and attachments inside PostgreSQL bytea or a self-hosted MinIO S3 endpoint.", manage_path: "settings?tab=retention" },
      { id: "auth", name: "Dashboard authentication", status: "self_hosted", active: ["sessions", "totp"], external_services: [], self_hosted_option: "Local Argon2id passwords, Postgres-backed sessions, and TOTP 2FA require no external identity provider.", manage_path: "settings?tab=members" },
      { id: "outbound_mail", name: "Outbound email", status: stateOf(hasOutSelf, hasOutExt), active: outTypes, external_services: outExt, self_hosted_option: "Built-in direct MX delivery (port 25) or a local SMTP relay (Postfix/Stalwart).", manage_path: "providers" },
      { id: "inbound_mail", name: "Inbound email", status: stateOf(hasInSelf, hasInExt), active: inTypes, external_services: inTypes.filter((k) => k !== "push" && k !== "smtp" && k !== "webhook"), self_hosted_option: "Built-in SMTP MX listener (HERALD_SMTP_MX_ADDR) with self-provided TLS certs, or HTTPS push from your own relay.", manage_path: "providers?tab=inbound" },
      { id: "sms", name: "SMS & MMS", status: stateOf(hasSmsSelf, hasSmsExt), active: smsKinds, external_services: smsKinds.filter((k) => k !== "android"), self_hosted_option: "Built-in Android SMS gateway agent (android/sms-agent) using your own SIM hardware.", manage_path: "sms/senders" },
      { id: "push", name: "Push notifications", status: stateOf(hasPushSelf, hasPushExt), active: pushKinds, external_services: pushKinds.filter((k) => k !== "gotify"), self_hosted_option: "Self-hosted Gotify or ntfy server on your own infrastructure.", manage_path: "push/senders" },
      { id: "voice", name: "Voice calls", status: stateOf(hasVoiceSelf, hasVoiceExt), active: voiceKinds, external_services: voiceExtLabels, self_hosted_option: "Generic HTTP voice gateway pointing to a self-hosted SIP/Asterisk/FreeSWITCH bridge.", manage_path: "voice/senders" },
      { id: "observability", name: "Observability & metrics", status: "self_hosted", active: ["slog", "prometheus"], external_services: [], self_hosted_option: "Structured JSON logs and /metrics Prometheus scraping stay local; point OTLP at a self-hosted collector.", manage_path: "events" },
      { id: "network_helpers", name: "DNSBL & preflight helpers", status: "external", active: ["dnsbl"], external_services: ["dbl.spamhaus.org", "zen.spamhaus.org"], self_hosted_option: "Set HERALD_DNSBL_DOMAIN_ZONES=none and HERALD_DNSBL_IP_ZONES=none (and --ip for doctor direct) to run fully offline.", manage_path: "domains" },
    ];
    const selfHosted = subsystems.filter((x) => x.status === "self_hosted").length;
    const external = subsystems.filter((x) => x.status === "external").length;
    const hybrid = subsystems.filter((x) => x.status === "hybrid").length;
    const disabled = subsystems.filter((x) => x.status === "disabled").length;
    const totalActive = selfHosted + external + hybrid;
    const sovereigntyPct = totalActive > 0 ? Math.floor((selfHosted * 100 + hybrid * 50) / totalActive) : 100;
    return [200, { summary: { self_hosted: selfHosted, external, hybrid, disabled, total_active: totalActive, sovereignty_pct: sovereigntyPct }, subsystems, airgap: false, observed_external_hosts: [], mx: { enabled: false, domain: "", tls_mode: "none", verify_auth: false, rspamd_enabled: false }, security_warnings: [], security_controls: { strict_callback_auth: false, secure_cookies: false, trusted_proxies_configured: false, rate_limits_enabled: true, callback_rate_limit_enabled: true, oidc_enabled: false, key_rotation_configured: false, operator_audit_token_configured: false } } satisfies S["InstancePosture"]];
  }],
  ["GET", /^\/v1\/stats$/, (_m, req, url) => {
    const r = url.searchParams.get("range");
    const range = r === "7d" || r === "30d" || r === "90d" ? r : "24h";
    const mode = url.searchParams.get("mode") === "test" ? "test" : "live";
    let domain: string | undefined;
    const rawDomain = url.searchParams.get("domain");
    if (rawDomain !== null) {
      const d = rawDomain.trim().toLowerCase().replace(/\.$/, "");
      if (d === "" || d.length > 253 || /[\s@/\\<>]/.test(d)) throw new HttpError(400, "invalid_filter", "domain must be a plain domain name like mail.example.com.");
      domain = d;
    }
    const rawTag = url.searchParams.get("tag");
    const sep = rawTag?.indexOf("=") ?? -1;
    if (rawTag !== null && (sep <= 0 || sep === rawTag.length - 1)) throw new HttpError(400, "invalid_filter", "tag must be an exact key=value pair.");
    const rawGroupBy = url.searchParams.get("group_by");
    if (rawGroupBy !== null && rawGroupBy !== "domain" && rawGroupBy !== "tag" && rawGroupBy !== "provider" && rawGroupBy !== "template" && rawGroupBy !== "topic") throw new HttpError(400, "invalid_filter", "group_by must be domain, tag, provider, template or topic.");
    const base = stats(storeFor(req), range === "90d" ? "30d" : range, domain, rawTag ?? undefined, rawGroupBy ?? undefined);
    return [200, {
      ...base,
      range,
      ...(mode === "test" ? { received: 0 } : {}),
      latency: { p50_ms: 42, p95_ms: 118, p99_ms: 215, sample_size: Math.max(1, base.totals.sent) },
      mailbox_providers: [
        { provider: "gmail", sent: Math.round(base.totals.sent * 0.45), delivered: Math.round(base.totals.delivered * 0.45), bounced: 0, failed: 0 },
        { provider: "microsoft", sent: Math.round(base.totals.sent * 0.25), delivered: Math.round(base.totals.delivered * 0.25), bounced: 0, failed: 0 },
        { provider: "other", sent: Math.max(0, base.totals.sent - Math.round(base.totals.sent * 0.7)), delivered: Math.max(0, base.totals.delivered - Math.round(base.totals.delivered * 0.7)), bounced: base.totals.bounced, failed: base.totals.failed },
      ],
    }];
  }],
  ["GET", /^\/v1\/stats\/export$/, (_m, req, url) => {
    const r = url.searchParams.get("range");
    const range = r === "7d" || r === "30d" || r === "90d" ? r : "30d";
    const format = url.searchParams.get("format") === "json" ? "json" : "csv";
    const base = stats(storeFor(req), range === "90d" ? "30d" : range);
    if (format === "json") return [200, { ...base, range }];
    const rows = ["bucket_start,sent,delivered,bounced,complained,failed,suppressed,opened,clicked"];
    for (const b of base.buckets) {
      rows.push(`${b.start},${b.sent},${b.delivered},${b.bounced},${b.complained},${b.failed},${b.suppressed},${b.opened},${b.clicked}`);
    }
    return [200, rows.join("\n") + "\n", "text/csv; charset=utf-8"];
  }],
  ["GET", /^\/v1\/dashboard\/bootstrap$/, (_m, req, url) => {
    const s = storeFor(req);
    const mode = url.searchParams.get("mode") === "test" ? "test" : "live";
    const emails24h = s.emails.filter((e) => (e.mode ?? "live") === mode).length;
    const failed24h = s.emails.filter((e) => (e.mode ?? "live") === mode && (e.status === "failed" || e.status === "bounced")).length;
    const domainsVerified = s.domains.filter((d) => d.status === "verified").length;
    return [200, {
      mode,
      counts: {
        emails_24h: emails24h,
        emails_failed_24h: failed24h,
        inbound_24h: mode === "live" ? s.inbound.length : 0,
        domains_total: s.domains.length,
        domains_verified: domainsVerified,
        providers_total: s.providers.length,
        webhooks_total: s.endpoints.length,
        contacts_total: s.contacts.length,
        sms_senders_total: s.smsSenders.length,
        sms_unread: s.smsInboundMessages.length,
        suppressions_total: s.suppressions.length,
        api_keys_total: s.apiKeys.filter((k) => !k.revoked_at).length,
      },
      worker_health: { workers_running: 14, workers_total: 14, queue_depth: 0, oldest_queued_seconds: 0 },
      setup: {
        has_domain: s.domains.length > 0,
        has_verified_domain: domainsVerified > 0,
        has_provider: s.providers.length > 0,
        has_api_key: s.apiKeys.some((k) => !k.revoked_at),
        has_webhook: s.endpoints.length > 0,
        has_sent_email: emails24h > 0,
      },
      latency_24h: { p50_ms: 42, p95_ms: 118, p99_ms: 215, sample_size: emails24h },
    } satisfies S["DashboardBootstrap"]];
  }],
  ["GET", /^\/v1\/stats\/rollups$/, (_m, _req, url) => {
    const today = new Date(); today.setUTCHours(0, 0, 0, 0);
    const fromDate = day(url.searchParams.get("from")) ?? new Date(today.getTime() - 29 * 864e5).toISOString().slice(0, 10);
    const toDate = day(url.searchParams.get("to")) ?? today.toISOString().slice(0, 10);
    if (toDate < fromDate || (Date.parse(toDate) - Date.parse(fromDate)) / 864e5 > 366) throw new HttpError(400, "invalid_filter", "to must be on or after from, at most 366 days later.");
    const buckets = stats(storeFor(_req), "30d").buckets;
    const days = buckets.filter((b) => { const d = b.start.slice(0, 10); return d >= fromDate && d <= toDate; }).map((b) => ({ day: b.start.slice(0, 10), sent: b.sent, delivered: b.delivered, bounced: b.bounced, complained: b.complained, failed: b.failed, suppressed: b.suppressed, received: 0 }));
    return [200, { from: fromDate, to: toDate, days }];
  }],
  ["GET", /^\/v1\/dmarc\/reports$/, (_m, req, url) => {
    const from = dmarcBound(url, "from");
    const to = dmarcBound(url, "to");
    if (from !== null && to !== null && from > to) throw new HttpError(400, "invalid_filter", "from must not be after to.");
    const domain = domainFilter(url) ?? undefined;
    return [200, page(dmarcReports(storeFor(req), domain, from ?? undefined, to ?? undefined), url)];
  }],
  ["GET", /^\/v1\/dmarc\/summary$/, (_m, req, url) => {
    const rawRange = url.searchParams.get("range");
    if (rawRange !== null && rawRange !== "24h" && rawRange !== "7d" && rawRange !== "30d") throw new HttpError(400, "invalid_filter", "range must be 24h, 7d or 30d.");
    const from = dmarcBound(url, "from");
    const to = dmarcBound(url, "to");
    if (from !== null && to !== null && from > to) throw new HttpError(400, "invalid_filter", "from must not be after to.");
    const domain = domainFilter(url) ?? undefined;
    const range = rawRange === "7d" || rawRange === "30d" || rawRange === "24h" ? rawRange : undefined;
    return [200, dmarcSummary(storeFor(req), range, domain, from ?? undefined, to ?? undefined)];
  }],
  ["GET", /^\/v1\/tlsrpt\/reports$/, (_m, req, url) => {
    const from = dmarcBound(url, "from");
    const to = dmarcBound(url, "to");
    if (from !== null && to !== null && from > to) throw new HttpError(400, "invalid_filter", "from must not be after to.");
    const domain = domainFilter(url) ?? undefined;
    return [200, page(tlsrptReports(storeFor(req), domain, from ?? undefined, to ?? undefined), url)];
  }],
  ["GET", /^\/v1\/domains\/([\w-]+)\/mta-sts\.txt$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const d = find(s.domains, id, "domain");
    if (!d.receiving) throw new HttpError(409, "domain_not_receiving", "MTA-STS policies are only published for receiving domains; turn receiving on for this domain first.");
    const mode = d.mta_sts_mode ?? "off";
    if (mode === "off") throw new HttpError(404, "not_found", "MTA-STS is not enabled for this domain; set mta_sts_mode to testing or enforce first.");
    return [200, `v=STSv1\nmode: ${mode}\nmx: *.${d.name}\nmax_age: 604800\n`, "text/plain; charset=utf-8"];
  }],
];
