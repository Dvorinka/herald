import type { Schemas } from "@/api/client";
import { Mark } from "@/components/brand/marks";
import { formatTime } from "@/lib/format";

type Ev = Schemas["Event"];

// One line in plain words per event type, and the mark it wears on the rail.
const SUMMARY: Record<Ev["type"], [summary: string, status: string]> = {
  "email.scheduled": ["Scheduled", "scheduled"],
  "email.queued": ["Accepted from the API", "queued"],
  "email.attempted": ["Provider handoff attempt", "sending"],
  "email.suppression_checked": ["Suppression check passed", "ok"],
  "email.sent": ["Handed to the provider", "sent"],
  "email.delayed": ["Delivery delayed", "delayed"],
  "email.delivered": ["Delivered", "delivered"],
  "email.bounced": ["Bounced", "bounced"],
  "email.complained": ["Marked as spam", "complained"],
  "email.failed": ["Failed", "failed"],
  "email.suppressed": ["Not sent: the address is suppressed", "suppressed"],
  "email.canceled": ["Canceled before send", "canceled"],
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
};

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

export function Timeline({ events }: { events: Ev[] }) {
  return (
    <ol className="timeline" data-testid="timeline">
      {events.map((ev, i) => {
        const [summary, status] = SUMMARY[ev.type];
        const prev = events[i - 1];
        return (
          <li key={ev.id} className={`ev ${QUIET.has(ev.type) ? "quiet" : ""}`}>
            <div className="rail"><Mark status={status} /></div>
            <div className="min-w-0">
              <div className="head">
                <span className="summary">{summary}</span>
                <span className="type">{ev.type}</span>
              </div>
              {ev.detail && <div className="detail">{ev.detail}</div>}
              {ev.response && <div className="resp">{ev.response}</div>}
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
