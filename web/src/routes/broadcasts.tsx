import { Plus, Search } from "lucide-react";
import { useMemo, useRef, useState, type FormEvent } from "react";
import { useNavigate } from "react-router";

import type { Schemas } from "@/api/client";
import { useBroadcasts, useSegments, useTemplates, useTopics } from "@/api/queries";
import { Meter, Swatch, type MeterPart } from "@/components/brand/devices";
import { Status } from "@/components/brand/marks";
import { CurlButton, Empty, ErrorState, Loading, PageHead, useListKeys } from "@/components/common";
import { templateName, topicName } from "@/components/pickers";
import { Button } from "@/components/ui/button";
import { formatNumber, formatRelative } from "@/lib/format";
import { useProject } from "@/lib/project";
import type { Tincture } from "@/lib/status";

type Broadcast = Schemas["Broadcast"];

/** Parts of a broadcast's audience by outcome, in the fixed stack order (system.md section 3.4). */
export function broadcastMeterParts(b: Broadcast): MeterPart[] {
  const parts: { key: string; label: string; value: number; tincture: Tincture }[] = [
    { key: "delivered", label: "Delivered", value: b.delivered_count, tincture: "argent" },
    { key: "sent", label: "Sent", value: b.sent_count, tincture: "azure" },
    { key: "pending", label: "Pending", value: b.pending_count, tincture: "or" },
    { key: "bounced", label: "Bounced", value: b.bounced_count, tincture: "gules" },
    { key: "complained", label: "Complained", value: b.complained_count, tincture: "purpure" },
    { key: "suppressed", label: "Suppressed", value: b.suppressed_count, tincture: "sable" },
    { key: "failed", label: "Failed", value: b.failed_count, tincture: "sable" },
  ];
  return parts;
}

export function BroadcastStats({ broadcast, testId }: { broadcast: Broadcast; testId?: string }) {
  const parts = broadcastMeterParts(broadcast);
  const reached = broadcast.recipient_count;
  const label = `${broadcast.name}: ${reached} reached, ${broadcast.delivered_count} delivered, ${broadcast.sent_count} sent, ${broadcast.pending_count} pending, ${broadcast.bounced_count} bounced, ${broadcast.complained_count} complained, ${broadcast.suppressed_count} suppressed, ${broadcast.failed_count} failed`;
  return (
    <div data-testid={testId}>
      {reached > 0 ? (
        <>
          <Meter parts={parts} label={label} />
          <div className="legend mt-2">
            {parts.map((p) => (
              <span key={p.key}>
                <Swatch tincture={p.tincture} />
                {p.label} <b>{formatNumber(p.value)}</b>
              </span>
            ))}
          </div>
          <p className="mt-2 text-sm text-fg-muted" data-testid="broadcast-engagement">
            Opened <b>{formatNumber(broadcast.opened_count)}</b> · Clicked <b>{formatNumber(broadcast.clicked_count)}</b> · Unsubscribed <b>{formatNumber(broadcast.unsubscribed_count)}</b>
          </p>
        </>
      ) : (
        <p className="text-sm text-fg-muted" data-testid="broadcast-no-recipients">No fan-out yet; nobody has been reached.</p>
      )}
    </div>
  );
}

export function broadcastAudienceLine(
  b: Broadcast,
  templates: Schemas["TemplateSummary"][],
  segments: Schemas["Segment"][],
  topics: Schemas["Topic"][],
): string {
  const bits: string[] = [templateName(templates, b.template_id)];
  if (b.segment_id) bits.push(segments.find((s) => s.id === b.segment_id)?.name ?? b.segment_id);
  if (b.topic_id) bits.push(topicName(topics, b.topic_id));
  return bits.join(" · ");
}

export default function Broadcasts() {
  const project = useProject();
  const navigate = useNavigate();
  const broadcastsQ = useBroadcasts();
  const templatesQ = useTemplates();
  const segmentsQ = useSegments();
  const topicsQ = useTopics();
  const [draft, setDraft] = useState("");
  const search = useRef<HTMLInputElement>(null);

  const rows = useMemo(() => broadcastsQ.data?.data ?? [], [broadcastsQ.data]);
  const shown = rows.filter((b) => draft === "" || b.name.toLowerCase().includes(draft.toLowerCase()));
  const [sel, setSel] = useListKeys(shown.length, (i) => {
    const b = shown[i];
    if (b) void navigate(`/p/${project}/broadcasts/${b.id}`);
  }, search);

  if (broadcastsQ.isError) return <ErrorState error={broadcastsQ.error} retry={() => void broadcastsQ.refetch()} />;
  if (!broadcastsQ.data) return <Loading rows={4} />;

  const templates = templatesQ.data?.data ?? [];
  const segments = segmentsQ.data?.data ?? [];
  const topics = topicsQ.data?.data ?? [];

  return (
    <>
      <PageHead
        title="Broadcasts"
        sub="One template to a segment and topic, fanned out in the background. Stats update as sends land."
        actions={
          <>
            <CurlButton path="/v1/broadcasts" />
            <Button onClick={() => void navigate(`/p/${project}/broadcasts/new`)} data-testid="open-create-broadcast">
              <Plus />New broadcast
            </Button>
          </>
        }
      />
      <div className="filterbar">
        <form className="input search" role="search" onSubmit={(e: FormEvent) => e.preventDefault()}>
          <Search size={18} className="text-fg-subtle" />
          <input
            ref={search}
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            placeholder="Filter broadcasts by name"
            aria-label="Filter broadcasts"
            className="h-full min-w-0 flex-1 bg-transparent outline-none placeholder:text-fg-subtle"
            data-testid="broadcast-search"
          />
        </form>
      </div>
      {shown.length === 0 ? (
        <Empty title={rows.length === 0 ? "No broadcasts yet" : "No broadcasts match"} action={rows.length === 0 ? <Button onClick={() => void navigate(`/p/${project}/broadcasts/new`)}><Plus />New broadcast</Button> : undefined}>
          {rows.length === 0
            ? "Pick a template, a segment and a topic, and herald sends to everyone who matches and consented to that topic."
            : `Nothing matches "${draft}".`}
        </Empty>
      ) : (
        <section className="section" aria-labelledby="broadcasts-heading">
          <div className="section-head">
            <h2 id="broadcasts-heading">Broadcasts</h2>
            <span className="meta">{shown.length} shown</span>
          </div>
          <table className="table table-stack" aria-label="Broadcasts" data-testid="broadcasts-table">
            <colgroup>
              <col style={{ width: 130 }} />
              <col />
              <col style={{ width: "30%" }} className="hide-sm" />
              <col style={{ width: 110 }} />
            </colgroup>
            <thead>
              <tr>
                <th scope="col">Status</th>
                <th scope="col">Broadcast</th>
                <th scope="col" data-sm="hide">Outcomes so far</th>
                <th scope="col" className="num">Created</th>
              </tr>
            </thead>
            <tbody>
              {shown.map((b, i) => (
                <tr key={b.id} aria-selected={i === sel} onClick={() => void navigate(`/p/${project}/broadcasts/${b.id}`)} onMouseEnter={() => setSel(i)} data-testid="broadcast-row">
                  <td>
                    <Status status={b.status} />
                  </td>
                  <td>
                    <div className="two">
                      <span>{b.name}</span>
                      <span className="s">{broadcastAudienceLine(b, templates, segments, topics)}</span>
                    </div>
                  </td>
                  <td data-sm="hide">
                    <span className="text-sm tabular-nums" data-testid="broadcast-row-stats">
                      {b.recipient_count} reached · {b.delivered_count} delivered · {b.bounced_count} bounced · {b.complained_count} complained
                    </span>
                  </td>
                  <td className="num subtle" data-sm="end" title={b.created_at}>{formatRelative(b.created_at)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </section>
      )}
    </>
  );
}
