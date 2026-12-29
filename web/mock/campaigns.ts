import type { components } from "../src/api/schema";
import { broadcastAudience, iso, isSuppressed, type ProjectStore } from "./data.ts";

type S = components["schemas"];

export const defaultCampaignSettings = (): S["CampaignSettings"] => ({
  legal_name: "Acme Billing s.r.o.", postal_address: "Example Street 1, 110 00 Prague", privacy_url: "https://acme.test/privacy",
  locale: "en", frequency_cap: 4, frequency_days: 7, auto_footer: true, reputation_guard: true, require_checks: false,
});

const HOUR = 3_600_000;

/** A finished campaign at a realistic size; the live fixtures only have a dozen contacts. */
export const PINNED_ID = "bc_7hT3wZ5pLx2n";
const PINNED = {
  recipient_count: 18_420, suppressed_count: 214, failed_count: 0, pending_count: 0, sent_count: 96, delivered_count: 17_902, bounced_count: 191,
  complained_count: 17, unsubscribed_count: 63, opened_count: 11_240, clicked_count: 2_310, unique_opened_count: 7_948, unique_clicked_count: 1_702,
};
export const pinnedStats = (id: string) => (id === PINNED_ID ? PINNED : undefined);

export function insights(s: ProjectStore, b: S["Broadcast"]): S["BroadcastInsights"] {
  const start = Math.floor(Date.parse(b.created_at) / HOUR) * HOUR;
  if (b.id === PINNED_ID) {
    const wave = [0.52, 0.3, 0.12, 0.04, 0.02];
    return {
      bucket: "hour",
      timeline: Array.from({ length: 24 }, (_, i) => {
        const day = 0.35 + 0.65 * Math.max(0, Math.sin(((i + 3) / 24) * Math.PI * 1.6));
        return { start: iso(start + i * HOUR), delivered: Math.round(17_902 * (wave[i] ?? 0)), opened: Math.round(1_350 * Math.exp(-i / 7) * day + 30), clicked: Math.round(300 * Math.exp(-i / 8) * day + 6) };
      }),
      links: [
        { url: "https://acme.test/pricing", clicks: 1_204, unique_clicks: 941 },
        { url: "https://acme.test/changelog/autumn", clicks: 698, unique_clicks: 522 },
        { url: "https://acme.test/docs/invoices", clicks: 311, unique_clicks: 268 },
        { url: "https://acme.test/webinar", clicks: 97, unique_clicks: 81 },
      ],
      domains: [
        { domain: "gmail.com", sent: 9_120, delivered: 9_061, bounced: 41, complained: 9, opened: 4_377 },
        { domain: "outlook.com", sent: 4_010, delivered: 3_902, bounced: 74, complained: 6, opened: 1_502 },
        { domain: "seznam.cz", sent: 2_744, delivered: 2_729, bounced: 12, complained: 1, opened: 1_318 },
        { domain: "yahoo.com", sent: 1_210, delivered: 1_143, bounced: 58, complained: 1, opened: 402 },
        { domain: "icloud.com", sent: 1_122, delivered: 1_067, bounced: 6, complained: 0, opened: 349 },
      ],
      skipped: [{ reason: "unsubscribed", count: 128 }, { reason: "suppressed", count: 54 }, { reason: "frequency_cap", count: 32 }],
      bot_events: 1_874,
      tracking_enabled: true,
    };
  }
  const domains = new Map<string, S["BroadcastInsights"]["domains"][number]>();
  for (const send of s.broadcastSends) {
    if (send.broadcast_id !== b.id || !send.email_id) continue;
    const e = s.emails.find((x) => x.id === send.email_id);
    const domain = e?.to[0]?.split("@")[1];
    if (!e || !domain) continue;
    const d = domains.get(domain) ?? { domain, sent: 0, delivered: 0, bounced: 0, complained: 0, opened: 0 };
    d.sent += 1;
    if (e.status === "delivered" || e.status === "bounced" || e.status === "complained") d[e.status] += 1;
    domains.set(domain, d);
  }
  const mine = s.broadcastSends.filter((x) => x.broadcast_id === b.id);
  const skipped = ([["suppressed", "suppressed"], ["failed", "render_failed"]] as const)
    .map(([status, reason]) => ({ reason, count: mine.filter((x) => x.status === status).length }))
    .filter((x) => x.count > 0);
  return {
    bucket: "hour",
    timeline: [{ start: iso(start), delivered: [...domains.values()].reduce((n, d) => n + d.delivered, 0), opened: 0, clicked: 0 }],
    links: [], domains: [...domains.values()], skipped, bot_events: 0, tracking_enabled: s.tracking.tracking_enabled,
  };
}

export function preflight(s: ProjectStore, b: S["Broadcast"]): S["BroadcastPreflight"] {
  const set = s.campaign;
  const all = broadcastAudience(s, b.segment_id, b.topic_id);
  const unsubscribed = all.filter((c) => c.unsubscribed).length;
  const suppressed = all.filter((c) => !c.unsubscribed && isSuppressed(s, c.email_address)).length;
  const deliverable = all.length - unsubscribed - suppressed;
  const tpl = s.templates.find((x) => x.id === b.template_id);
  const v = tpl?.versions[0];
  const footer = set.auto_footer
    ? `<hr style="border:0;border-top:1px solid #ddd;margin:32px 0 16px"><p style="font:12px/18px sans-serif;color:#666">${set.legal_name}, ${set.postal_address}<br><a href="#">Unsubscribe</a> - <a href="#">Email preferences</a>${set.privacy_url ? ' - <a href="#">Privacy</a>' : ""}</p>`
    : "";
  const check = (id: string, group: S["CampaignCheck"]["group"], level: S["CampaignCheck"]["level"], message: string) => ({ id, group, level, message });
  const checks = [
    set.auto_footer ? check("unsubscribe", "legal", "pass", "Every message carries an unsubscribe link and one-click headers.") : check("unsubscribe", "legal", "fail", "The message has no unsubscribe link. Add one or turn on the automatic footer."),
    set.legal_name && set.postal_address ? check("sender_identity", "legal", "pass", "The sender name and postal address are set.") : check("sender_identity", "legal", "warn", "Set the legal name and postal address in campaign settings."),
    b.topic_id ? check("consent", "legal", "pass", "Recipients subscribed to this topic.") : check("consent", "legal", "warn", "No topic is set, so herald cannot show that recipients agreed to this kind of mail."),
    set.privacy_url ? check("privacy", "legal", "pass", "A privacy notice is linked.") : check("privacy", "legal", "warn", "No privacy notice is linked."),
    check("domain", "sender", "pass", "The sending domain is verified."),
    check("reputation", "sender", "pass", "Bounce and complaint rates are under the alert levels."),
    v ? check("subject", "content", "pass", "The subject line is a good length.") : check("template", "content", "fail", "The template no longer exists."),
    v?.text ? check("plain_text", "content", "pass", "A plain text version is included.") : check("plain_text", "content", "warn", "There is no plain text version."),
    check("links", "content", "pass", "Links use https and match their text."),
    deliverable > 0 ? check("audience", "audience", "pass", "There are contacts to send to.") : check("audience", "audience", "fail", "Nobody would receive this broadcast."),
  ];
  return {
    ready: !checks.some((c) => c.level === "fail"),
    audience: { matched: all.length, deliverable, suppressed, unsubscribed, frequency_capped: 0, role_addresses: 0 },
    checks,
    sample: v ? { subject: v.subject, html: `<div style="font:15px/24px sans-serif;max-width:560px;margin:24px auto;padding:0 20px;color:#111"><h1 style="font-size:24px;line-height:30px">${v.subject}</h1><p>Hello Jamie,</p>${v.html ?? ""}<p>Here is a short look at what changed and what it means for your account.</p>${footer}</div>`, text: v.text } : null,
  };
}
