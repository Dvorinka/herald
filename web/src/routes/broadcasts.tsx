import { Plus, Search } from "lucide-react";
import { useMemo, useRef, useState, type FormEvent } from "react";
import { useNavigate } from "react-router";

import type { Schemas } from "@/api/client";
import { useBroadcasts, useSegments, useTopics } from "@/api/queries/audience";
import { useTemplates } from "@/api/queries/templates";
import { Meter, Swatch, type MeterPart } from "@/components/brand/devices";
import { Status } from "@/components/brand/marks";
import { CurlButton, Empty, ErrorState, Loading, PageHead, useListKeys } from "@/components/common";
import { templateName, topicName } from "@/components/pickers";
import { Button } from "@/components/ui/button";
import { formatNumber, formatPercent, formatRelative } from "@/lib/format";
import { t, tn, tText, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";
import type { Tincture } from "@/lib/status";

type Broadcast = Schemas["Broadcast"];

/** Parts of a broadcast's audience by outcome, in the fixed stack order (system.md section 3.4). */
export function broadcastMeterParts(b: Broadcast): MeterPart[] {
  const parts: { key: string; label: string; value: number; tincture: Tincture }[] = [
    { key: "delivered", label: "Delivered", value: b.delivered_count, tincture: "vert" },
    { key: "sent", label: "Sent", value: b.sent_count, tincture: "azure" },
    { key: "pending", label: "Pending", value: b.pending_count, tincture: "or" },
    { key: "bounced", label: "Bounced", value: b.bounced_count, tincture: "gules" },
    { key: "complained", label: "Complained", value: b.complained_count, tincture: "purpure" },
    { key: "suppressed", label: "Suppressed", value: b.suppressed_count, tincture: "argent" },
    { key: "failed", label: "Failed", value: b.failed_count, tincture: "sable" },
  ];
  return parts;
}

/** Emails that left for a mailbox provider: the base for every rate. */
export function handedOver(b: Broadcast): number {
  return b.sent_count + b.delivered_count + b.bounced_count + b.complained_count;
}

export function share(b: Broadcast, value: number): number {
  const over = handedOver(b);
  return over > 0 ? value / over : 0;
}

export function BroadcastStats({ broadcast, testId }: { broadcast: Broadcast; testId?: string }) {
  useLocale();
  const parts = broadcastMeterParts(broadcast);
  const reached = broadcast.recipient_count;
  const label = t("{name}: {reached} reached, {delivered} delivered, {sent} sent, {pending} pending, {bounced} bounced, {complained} complained, {suppressed} suppressed, {failed} failed", { name: broadcast.name, reached: formatNumber(reached), delivered: formatNumber(broadcast.delivered_count), sent: formatNumber(broadcast.sent_count), pending: formatNumber(broadcast.pending_count), bounced: formatNumber(broadcast.bounced_count), complained: formatNumber(broadcast.complained_count), suppressed: formatNumber(broadcast.suppressed_count), failed: formatNumber(broadcast.failed_count) });
  return (
    <div data-testid={testId}>
      {reached > 0 ? (
        <>
          <Meter parts={parts} label={label} />
          <div className="legend mt-2">
            {parts.filter((p) => p.value > 0).map((p) => (
              <span key={p.key}>
                <Swatch tincture={p.tincture} />
                {tText(p.label)} <b>{formatNumber(p.value)}</b>
              </span>
            ))}
          </div>
        </>
      ) : (
        <p className="text-sm text-fg-muted" data-testid="broadcast-no-recipients">{t("No fan-out yet; nobody has been reached.")}</p>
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
  useLocale();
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
        title={t("Broadcasts")}
        sub={t("Campaigns to people who agreed to hear from you.")}
        actions={
          <>
            <CurlButton path="/v1/broadcasts" />
            <Button onClick={() => void navigate(`/p/${project}/broadcasts/new`)} data-testid="open-create-broadcast">
              <Plus />{t("New broadcast")}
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
            placeholder={t("Filter broadcasts by name")}
            aria-label={t("Filter broadcasts")}
            className="h-full min-w-0 flex-1 bg-transparent outline-none placeholder:text-fg-subtle"
            data-testid="broadcast-search"
          />
        </form>
      </div>
      {shown.length === 0 ? (
        <Empty title={rows.length === 0 ? t("No broadcasts yet") : t("No broadcasts match")} action={rows.length === 0 ? <Button onClick={() => void navigate(`/p/${project}/broadcasts/new`)}><Plus />{t("New broadcast")}</Button> : undefined}>
          {rows.length === 0
            ? t("Pick a template, a segment and a topic, and herald sends to everyone who matches and consented to that topic.")
            : t('Nothing matches "{draft}".', { draft })}
        </Empty>
      ) : (
        <section className="section" aria-labelledby="broadcasts-heading">
          <div className="section-head">
            <h2 id="broadcasts-heading">{t("Broadcasts")}</h2>
            <span className="meta">{tn(shown.length, "{count} shown")}</span>
          </div>
          <table className="table table-stack" aria-label={t("Broadcasts")} data-testid="broadcasts-table">
            <colgroup>
              <col style={{ width: 130 }} />
              <col />
              <col style={{ width: "26%" }} className="hide-sm" />
              <col style={{ width: 90 }} className="hide-sm" />
              <col style={{ width: 90 }} className="hide-sm" />
              <col style={{ width: 110 }} />
            </colgroup>
            <thead>
              <tr>
                <th scope="col">{t("Status")}</th>
                <th scope="col">{t("Broadcast")}</th>
                <th scope="col" data-sm="hide">{t("Outcomes so far")}</th>
                <th scope="col" className="num" data-sm="hide">{t("Opened")}</th>
                <th scope="col" className="num" data-sm="hide">{t("Clicked")}</th>
                <th scope="col" className="num">{t("Created")}</th>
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
                    {b.recipient_count > 0 ? (
                      <div className="row-meter" data-testid="broadcast-row-stats">
                        <Meter parts={broadcastMeterParts(b)} label={t("{delivered} delivered, {bounced} bounced, {complained} complained of {reached} reached", { reached: formatNumber(b.recipient_count), delivered: formatNumber(b.delivered_count), bounced: formatNumber(b.bounced_count), complained: formatNumber(b.complained_count) })} />
                        <span>{t("{count} reached", { count: formatNumber(b.recipient_count) })}</span>
                      </div>
                    ) : <span className="subtle">{t("Not sent yet")}</span>}
                  </td>
                  <td className="num" data-sm="hide">{b.recipient_count > 0 ? `${formatPercent(share(b, b.unique_opened_count ?? 0))}%` : <span className="subtle">-</span>}</td>
                  <td className="num" data-sm="hide">{b.recipient_count > 0 ? `${formatPercent(share(b, b.unique_clicked_count ?? 0))}%` : <span className="subtle">-</span>}</td>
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
