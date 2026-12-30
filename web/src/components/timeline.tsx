import type { Schemas } from "@/api/client";
import { Mark } from "@/components/brand/marks";
import { formatTime } from "@/lib/format";
import { t, tText, useLocale } from "@/lib/i18n";
import { statusOf } from "@/lib/status";

type Ev = Schemas["Event"];

// One line in plain words per event type, and the mark it wears on the rail.
const SUMMARY: Record<Ev["type"] | "voice.test", [summary: string, status: string]> = {
  "email.scheduled": ["Scheduled", "scheduled"],
  "email.queued": ["Accepted from the API", "queued"],
  "email.attempted": ["Provider handoff attempt", "sending"],
  "email.suppression_checked": ["Suppression check passed", "ok"],
  "email.sent": ["Handed to the provider", "sent"],
  "email.delayed": ["Delivery delayed", "delayed"],
  "email.delivered": ["Delivered", "delivered"],
  "email.opened": ["Opened", "ok"],
  "email.clicked": ["Clicked", "ok"],
  "email.bounced": ["Bounced", "bounced"],
  "email.complained": ["Marked as spam", "complained"],
  "email.failed": ["Failed", "failed"],
  "email.suppressed": ["Not sent: the address is suppressed", "suppressed"],
  "email.test": ["Accepted in test mode, never delivered", "test"],
  "email.canceled": ["Canceled before send", "canceled"],
  "email.replied": ["Reply received", "received"],
  "inbound.received": ["Received", "received"],
  "inbound.stored": ["Stored, 202 returned", "ok"],
  "inbound.duplicate": ["Duplicate copy stored", "duplicate"],
  "inbound.failed": ["Processing failed", "failed"],
  "inbound.routed": ["Routed", "routed"],
  "inbound.route_failed": ["Route failed", "failed"],
  "domain.verified": ["Domain verified", "verified"],
  "domain.failed": ["Domain verification failed", "failed"],
  "domain.degraded": ["Domain DNS is degraded", "delayed"],
  "webhook.test": ["Test event", "neutral"],
  "webhook.endpoint_disabled": ["Endpoint switched off after continuous failure", "disabled"],
  "sms.queued": ["SMS accepted from the API", "queued"],
  "sms.scheduled": ["SMS scheduled for later", "scheduled"],
  "sms.sent": ["SMS handed off / sent by device", "sent"],
  "sms.delivered": ["SMS delivered by the carrier", "delivered"],
  "sms.read": ["SMS read by the recipient (RCS/WhatsApp)", "ok"],
  "sms.failed": ["SMS send failed", "failed"],
  "sms.suppressed": ["SMS not sent: the number is suppressed", "suppressed"],
  "sms.canceled": ["SMS canceled before send", "canceled"],
  "sms.clicked": ["SMS clicked a tracked link", "ok"],
  "sms.delivery_unknown": ["SMS delivery could not be confirmed", "delayed"],
  "sms.opted_out": ["SMS opted out by keyword reply", "suppressed"],
  "sms.opted_in": ["SMS opted back in by keyword reply", "ok"],
  "sms.received": ["Inbound SMS received", "received"],
  "sms_sender.created": ["SMS sender created", "neutral"],
  "sms_sender.updated": ["SMS sender updated", "neutral"],
  "sms_sender.deleted": ["SMS sender deleted", "neutral"],
  "sms_sender.token_rotated": ["SMS device token rotated", "neutral"],
  "push.queued": ["Push accepted from the API", "queued"],
  "push.sent": ["Push handed to the push service", "sent"],
  "push.clicked": ["Push notification clicked", "ok"],
  "push.failed": ["Push send failed", "failed"],
  "push.canceled": ["Push canceled before send", "canceled"],
  "push.subscription_gone": ["Push subscription gone", "failed"],
  "push_subscription.created": ["Push subscription created", "neutral"],
  "push_subscription.updated": ["Push subscription refreshed", "neutral"],
  "push_subscription.deleted": ["Push subscription deleted", "neutral"],
  "push_sender.created": ["Push sender created", "neutral"],
  "push_sender.updated": ["Push sender updated", "neutral"],
  "push_sender.deleted": ["Push sender deleted", "neutral"],
  "voice.queued": ["Voice call accepted from the API", "queued"],
  "voice.scheduled": ["Voice call scheduled", "scheduled"],
  "voice.dialing": ["Dialing the destination", "sending"],
  "voice.ringing": ["Ringing", "sending"],
  "voice.in_progress": ["Call answered", "sent"],
  "voice.completed": ["Voice call completed", "delivered"],
  "voice.busy": ["Line busy", "delayed"],
  "voice.no_answer": ["No answer", "delayed"],
  "voice.failed": ["Voice call failed", "failed"],
  "voice.suppressed": ["Not dialed: the number is on the voice DNC list", "suppressed"],
  "voice.canceled": ["Voice call canceled before dial", "canceled"],
  "voice.test": ["Accepted in test mode, never dialed", "test"],
  "voice.inbound": ["Inbound voice call received", "received"],
  "voice_sender.created": ["Voice sender created", "neutral"],
  "voice_sender.updated": ["Voice sender updated", "neutral"],
  "voice_sender.deleted": ["Voice sender deleted", "neutral"],
  "verification.created": ["Verification code created", "pending"],
  "verification.verified": ["Verification code matched", "verified"],
  "verification.failed": ["Verification code rejected", "failed"],
  "verification.expired": ["Verification code expired", "expired"],
  "verification.canceled": ["Verification canceled", "canceled"],
  "agent.write": ["Agent API write", "neutral"],
};

const WORDS = new Map<string, [summary: string, status: string]>([
  ...Object.entries(SUMMARY),
  ["apikey.created", ["API key created", "neutral"]],
  ["apikey.revoked", ["API key revoked", "disabled"]],
  ["domain.provider_changed", ["Domain provider changed", "neutral"]],
  ["inbound_source.created", ["Inbound source created", "neutral"]],
  ["inbound_source.updated", ["Inbound source updated", "neutral"]],
  ["inbound_source.deleted", ["Inbound source deleted", "neutral"]],
  ["inbound_source.token_rotated", ["Inbound token rotated", "neutral"]],
  ["member.invited", ["Member invited", "pending"]],
  ["member.invite_revoked", ["Invite revoked", "disabled"]],
  ["member.joined", ["Member joined", "ok"]],
  ["member.removed", ["Member removed", "disabled"]],
  ["member.role_changed", ["Member role changed", "neutral"]],
  ["project.created", ["Project created", "neutral"]],
  ["project.updated", ["Project updated", "neutral"]],
  ["provider.created", ["Provider created", "neutral"]],
  ["provider.updated", ["Provider updated", "neutral"]],
  ["provider.deleted", ["Provider deleted", "neutral"]],
  ["settings.alert_thresholds_changed", ["Alert thresholds updated", "neutral"]],
  ["settings.campaigns_changed", ["Campaign settings updated", "neutral"]],
  ["settings.usage_limits_changed", ["Usage limits updated", "neutral"]],
  ["settings.rate_limits_changed", ["Rate limits updated", "neutral"]],
  ["settings.retention_changed", ["Retention settings updated", "neutral"]],
  ["settings.tracking_changed", ["Tracking settings updated", "neutral"]],
  ["webhook_endpoint.created", ["Webhook endpoint created", "neutral"]],
  ["webhook_endpoint.updated", ["Webhook endpoint updated", "neutral"]],
  ["webhook_endpoint.deleted", ["Webhook endpoint deleted", "neutral"]],
  ["webhook_endpoint.secret_rotated", ["Webhook secret rotated", "neutral"]],
]);

export interface EventWords {
  summary: string;
  status: string;
}

/** One line in plain words for an event, and the status it stands for. A type this build does not know yet speaks for itself. */
export function eventWords(type: string): EventWords {
  const [summary, status] = WORDS.get(type) ?? [null, "neutral"];
  return { summary: summary === null ? type : tText(summary), status };
}

// Routine bookkeeping reads quieter than the steps that matter.
const QUIET = new Set<Ev["type"]>(["email.attempted", "email.suppression_checked", "inbound.received"]);

/** Gap since the previous event, as the timeline shows it ("+2 m 0 s"). */
export function formatDelta(ms: number): string {
  const s = Math.max(0, Math.round(ms / 1000));
  if (s < 60) return `+${s} s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `+${m} m ${s % 60} s`;
  return `+${Math.floor(m / 60)} h ${m % 60} m`;
}

// The status each email event moves the message to. Events not listed
// (suppression check, inbound, domain and webhook bookkeeping) never move it.
const STATUS_OF_EVENT: Partial<Record<Ev["type"], string>> = {
  "email.queued": "queued",
  "email.scheduled": "scheduled",
  "email.attempted": "sending",
  "email.sent": "sent",
  "email.delivered": "delivered",
  "email.delayed": "delayed",
  "email.bounced": "bounced",
  "email.complained": "complained",
  "email.failed": "failed",
  "email.suppressed": "suppressed",
  "email.canceled": "canceled",
};

const TERMINAL = new Set(["bounced", "complained", "failed", "suppressed", "canceled"]);

// Whether target may follow current without regressing the status. Mirrors
// the store's delivery edges: delivered may still go bounced or complained,
// the terminal states never move again (ROADMAP section 4.2).
function forward(current: string, target: string): boolean {
  if (TERMINAL.has(current)) return false;
  switch (target) {
    case "delivered":
      return current === "sent" || current === "delayed" || current === "delivered";
    case "delayed":
      return current === "sent" || current === "delayed";
    case "bounced":
    case "complained":
      return current === "sent" || current === "delayed" || current === "delivered";
    case "sent":
      return current === "queued" || current === "sending";
    case "sending":
      return current === "queued" || current === "scheduled" || current === "sending" || current === "delayed";
    case "failed":
    case "suppressed":
      return current === "queued" || current === "sending";
    case "canceled":
      return current === "scheduled" || current === "queued";
    case "queued":
      return current === "scheduled" || current === "queued";
    default:
      return false;
  }
}

/**
 * Late notes per event id: an event that arrives when the email already
 * reached a status it cannot move forward to is recorded audit data, and
 * the timeline says the status stayed put (ui.md section 3.3). Tracked per
 * subject, so a mixed event log never reads one email's events as another's.
 */
export function lateNotes(events: Ev[]): Map<string, string> {
  const notes = new Map<string, string>();
  const current = new Map<string, string>();
  for (const ev of events) {
    const target = STATUS_OF_EVENT[ev.type];
    if (!target) continue;
    const cur = current.get(ev.subject_id);
    if (cur && !forward(cur, target)) {
      notes.set(ev.id, t("Arrived after a final status. Recorded; status stays {status}.", { status: statusOf(cur).label }));
      continue;
    }
    current.set(ev.subject_id, target);
  }
  return notes;
}

/** Who performed the action, snapshotted on the event at insert time. Accepts any row carrying the actor fields (events and audit-log entries alike). */
export function actorLabel(ev: Pick<Ev, "actor_api_key_id" | "actor_api_key_name" | "actor_user_id" | "actor_user_name">): string | null {
  if (ev.actor_api_key_id || ev.actor_api_key_name) return t("by API key {name}", { name: ev.actor_api_key_name ?? ev.actor_api_key_id ?? "" });
  if (ev.actor_user_id || ev.actor_user_name) return t("by {name}", { name: ev.actor_user_name ?? ev.actor_user_id ?? "" });
  return null;
}

export function Timeline({ events }: { events: Ev[] }) {
  useLocale();
  const late = lateNotes(events);
  return (
    <ol className="timeline" data-testid="timeline">
      {events.map((ev, i) => {
        const [summary, status] = SUMMARY[ev.type];
        const prev = events[i - 1];
        const note = late.get(ev.id);
        return (
          <li key={ev.id} className={`ev ${QUIET.has(ev.type) ? "quiet" : ""}${note ? " late" : ""}`}>
            <div className="rail"><Mark status={status} /></div>
            <div className="min-w-0">
              <div className="head">
                <span className="summary">{tText(summary)}</span>
                <span className="type">{ev.type}</span>
              </div>
              {ev.detail && <div className="detail">{ev.detail}</div>}
              {actorLabel(ev) && <div className="actor">{actorLabel(ev)}</div>}
              {ev.response && <div className="resp">{ev.response}</div>}
              {note && <span className="note">{note}</span>}
            </div>
            <div className="when" title={ev.created_at}>
              {formatTime(ev.created_at)}
              {prev && <span className="delta tabular">{formatDelta(new Date(ev.created_at).getTime() - new Date(prev.created_at).getTime())}</span>}
            </div>
          </li>
        );
      })}
    </ol>
  );
}
