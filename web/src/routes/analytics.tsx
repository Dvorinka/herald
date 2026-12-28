import { Select } from "@/components/ui/select";
import { useState } from "react";

import type { Schemas } from "@/api/client";
import { useMe } from "@/api/queries/auth";
import { useDomains } from "@/api/queries/domains";
import { useDmarcSummary, useStats } from "@/api/queries/stats";
import { Swatch, Notice } from "@/components/brand/devices";
import { Mark } from "@/components/brand/marks";
import { Tiles } from "@/components/brand/tiles";
import { smoothPath, VolumeChart } from "@/components/brand/volume-chart";
import { Empty, ErrorState, PageHead, Seg } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { formatHour, formatNumber, formatPercent } from "@/lib/format";
import { intlLocale, t, tn, tText, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";

import { Health } from "./overview";

type Range = Schemas["StatsRange"];
type Counts = Schemas["StatsCounts"];
type GroupBy = "" | "domain" | "tag" | "provider" | "template" | "topic";
type RateField = "delivered" | "bounced" | "complained";

const RANGE_WORDS: Record<Range, string> = { "24h": "24 hours", "7d": "7 days", "30d": "30 days" };

/** A count as a share of sent; a bucket with nothing sent has no rates, not NaN. */
export function rateOf(count: number, sent: number): number {
  return sent > 0 ? count / sent : 0;
}

export function ratesOf(counts: Counts): Record<RateField, number> & { failed: number; suppressed: number } {
  return {
    delivered: rateOf(counts.delivered, counts.sent),
    bounced: rateOf(counts.bounced, counts.sent),
    complained: rateOf(counts.complained, counts.sent),
    failed: rateOf(counts.failed, counts.sent),
    suppressed: rateOf(counts.suppressed, counts.sent),
  };
}

/** Per-bucket rates in bucket order, for the rate chart. */
export function rateSeries(buckets: Schemas["Stats"]["buckets"]) {
  return buckets.map((b) => ({ start: b.start, ...ratesOf(b) }));
}

export interface ThresholdState {
  bounceRate: number;
  complaintRate: number;
  bounceBreached: boolean;
  complaintBreached: boolean;
  breached: boolean;
}

/** Whether the bounce and complaint rates cross the project's alert thresholds. */
export function thresholdState(counts: Counts, thresholds: Schemas["Stats"]["thresholds"]): ThresholdState {
  const bounceRate = rateOf(counts.bounced, counts.sent);
  const complaintRate = rateOf(counts.complained, counts.sent);
  const bounceBreached = bounceRate > thresholds.bounce_rate;
  const complaintBreached = complaintRate > thresholds.complaint_rate;
  return { bounceRate, complaintRate, bounceBreached, complaintBreached, breached: bounceBreached || complaintBreached };
}

function bucketLabel(start: string, hourly: boolean): string {
  return hourly
    ? formatHour(start)
    : new Date(start).toLocaleDateString(intlLocale(), { weekday: "short", day: "numeric" });
}

const RATE_PANELS: { field: RateField; label: string; tincture: "vert" | "gules" | "purpure"; stroke: string }[] = [
  { field: "delivered", label: "Delivered", tincture: "vert", stroke: "var(--vert)" },
  { field: "bounced", label: "Bounced", tincture: "gules", stroke: "var(--gules)" },
  { field: "complained", label: "Complained", tincture: "purpure", stroke: "var(--purpure)" },
];

function RateChart({ stats, hourly }: { stats: Schemas["Stats"]; hourly: boolean }) {
  useLocale();
  const [asTable, setAsTable] = useState(false);
  const series = rateSeries(stats.buckets);
  const n = series.length;
  const maxFor = (field: RateField, threshold: number): number => {
    if (field === "delivered") return 1;
    return Math.max(threshold * 2, ...series.map((s) => s[field]), 0.0001);
  };
  const panels = RATE_PANELS.map((p) => {
    const threshold = p.field === "bounced" ? stats.thresholds.bounce_rate : p.field === "complained" ? stats.thresholds.complaint_rate : undefined;
    const max = maxFor(p.field, threshold ?? 0);
    const peak = Math.max(0, ...series.map((s) => s[p.field]));
    const pts = series.map((s, i): [number, number] => [((i + 0.5) / n) * 240, 100 - (s[p.field] / max) * 100]);
    return { ...p, max, threshold, peak, line: smoothPath(pts) };
  });
  const every = hourly ? 3 : n > 10 ? 5 : 1;
  return (
    <section className="section card" aria-labelledby="rates-title" data-testid="analytics-rates">
      <div className="card-head">
        <h2 id="rates-title">{hourly ? t("Rates per hour") : t("Rates per day")}</h2>
        <span className="meta hidden sm:inline">{t("each panel its own scale; the dashed line is the alert threshold")}</span>
        <div className="actions">
          <Button variant="ghost" size="sm" onClick={() => setAsTable((v) => !v)} aria-pressed={asTable}>
            {asTable ? t("Show as chart") : t("Show as table")}
          </Button>
        </div>
      </div>
      {asTable ? (
        <div className="overflow-x-auto">
          <table className="table table-plain table-compact" aria-label={t("Rates per bucket")}>
            <thead>
              <tr>
                <th scope="col">{hourly ? t("Hour") : t("Day")}</th>
                {RATE_PANELS.map((p) => (
                  <th key={p.field} scope="col" className="num">{tText(p.label)}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {series.map((s) => (
                <tr key={s.start}>
                  <td>{bucketLabel(s.start, hourly)}</td>
                  {RATE_PANELS.map((p) => (
                    <td key={p.field} className="num">{formatPercent(s[p.field])}%</td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        <>
          {panels.map((p, pi) => (
        <div key={p.field}>
          <div className="plot-label" style={{ margin: "var(--space-5) 0 var(--space-3) 20px" }}>
            <span className="row-3"><Swatch tincture={p.tincture} /><b>{tText(p.label)}</b></span>
            <span>{t("peak {value}%", { value: formatPercent(p.peak) })}</span>
            {p.threshold !== undefined && <span>{t("alert at {value}%", { value: formatPercent(p.threshold) })}</span>}
          </div>
          <div className="vol" style={{ height: 90 }}>
            <div className="y"><span>{formatPercent(p.max)}%</span><span>{formatPercent(p.max / 2)}%</span><span>0</span></div>
            <div className="plot" role="img" aria-label={t("{label} rate per {unit}, peak {peak}%", { label: tText(p.label), unit: hourly ? t("hour") : t("day"), peak: formatPercent(p.peak) })}>
              <div className="g"><i /><i /><i /></div>
              {p.threshold !== undefined && (
                <div
                  aria-hidden="true"
                  style={{ position: "absolute", left: 0, right: 0, bottom: `${(p.threshold / p.max) * 100}%`, borderTop: "1px dashed var(--fg-subtle)" }}
                />
              )}
              <svg className="area" viewBox="0 0 240 100" preserveAspectRatio="none" aria-hidden="true">
                <path className="line" d={p.line} style={{ stroke: p.stroke }} />
              </svg>
            </div>
          </div>
          {pi === panels.length - 1 && (
            <div className="vol">
              <div />
              <div className="xlab">
                {series.map((s, i) => (
                  <span key={s.start}>{i % every === 0 ? bucketLabel(s.start, hourly) : ""}</span>
                ))}
              </div>
            </div>
          )}
        </div>
          ))}
        </>
      )}
    </section>
  );
}

const ofSent = (rate: number) => t("{value}% of sent", { value: formatPercent(rate) });
const alertAt = (rate: number) => t("alert at {value}%", { value: formatPercent(rate) });

function Totals({ stats, range }: { stats: Schemas["Stats"]; range: Range }) {
  useLocale();
  const tot = stats.totals;
  const r = ratesOf(tot);
  return (
    <section className="section" aria-label={t("Totals")}>
      <Tiles label={t("Totals")} testId="analytics-totals" tiles={[
        { key: "sent", label: t("Sent"), value: formatNumber(tot.sent), tincture: "azure", share: 1, sub: t("in the last {range}", { range: tText(RANGE_WORDS[range]) }) },
        { key: "delivered", label: t("Delivered"), value: formatNumber(tot.delivered), tincture: "vert", share: r.delivered, sub: ofSent(r.delivered) },
        { key: "received", label: t("Received"), value: formatNumber(stats.received), tincture: "azure", sub: t("inbound messages") },
      ]} />
      <div className="mt-4">
        <Tiles label={t("Exceptions")} tiles={[
          { key: "bounced", label: t("Bounced"), value: formatNumber(tot.bounced), tincture: "gules", share: r.bounced / Math.max(stats.thresholds.bounce_rate, 1e-9), sub: `${ofSent(r.bounced)}, ${alertAt(stats.thresholds.bounce_rate)}` },
          { key: "complained", label: t("Complained"), value: formatNumber(tot.complained), tincture: "purpure", share: r.complained / Math.max(stats.thresholds.complaint_rate, 1e-9), sub: `${ofSent(r.complained)}, ${alertAt(stats.thresholds.complaint_rate)}` },
          { key: "failed", label: t("Failed"), value: formatNumber(tot.failed), tincture: "sable", share: r.failed, sub: ofSent(r.failed) },
          { key: "suppressed", label: t("Suppressed"), value: formatNumber(tot.suppressed), tincture: "argent", share: r.suppressed, sub: ofSent(r.suppressed) },
        ]} />
      </div>
    </section>
  );
}

function ThresholdAlert({ stats }: { stats: Schemas["Stats"] }) {
  useLocale();
  const tot = stats.totals;
  const s = thresholdState(tot, stats.thresholds);
  if (!s.breached) return null;
  const parts: string[] = [];
  if (s.bounceBreached) parts.push(t("bounce rate {rate}% is over the {limit}% alert level ({bounced} bounced of {sent} sent)", { rate: formatPercent(s.bounceRate), limit: formatPercent(stats.thresholds.bounce_rate), bounced: formatNumber(tot.bounced), sent: formatNumber(tot.sent) }));
  if (s.complaintBreached) parts.push(`${t("complaint rate {rate}% is over the {limit}% alert level (", { rate: formatPercent(s.complaintRate), limit: formatPercent(stats.thresholds.complaint_rate) })}${tn(tot.complained, "{count} complaint of {sent} sent", { sent: formatNumber(tot.sent) })})`);
  return (
    <div data-testid="analytics-threshold-alert">
      <Notice tincture="gules" status="warn" title={t("Alert threshold crossed")}>
        {parts.join("; ")}.
      </Notice>
    </div>
  );
}

const GROUP_LABELS: Record<Exclude<GroupBy, "">, { title: string; column: string }> = {
  domain: { title: "By sender domain", column: "Domain" },
  tag: { title: "By tag", column: "Tag" },
  provider: { title: "By provider", column: "Provider" },
  template: { title: "By template", column: "Template" },
  topic: { title: "By topic", column: "Topic" },
};

function GroupsTable({ stats, groupBy, onPick }: { stats: Schemas["Stats"]; groupBy: Exclude<GroupBy, "">; onPick: (key: string) => void }) {
  useLocale();
  const groups = stats.groups ?? [];
  const labels = GROUP_LABELS[groupBy];
  const filterable = groupBy === "domain" || groupBy === "tag";
  const cols: { label: string; field: keyof Counts }[] = [
    { label: "Sent", field: "sent" },
    { label: "Delivered", field: "delivered" },
    { label: "Bounced", field: "bounced" },
    { label: "Complained", field: "complained" },
    { label: "Failed", field: "failed" },
    { label: "Suppressed", field: "suppressed" },
  ];
  return (
    <section className="card" aria-label={t("Grouped stats")}>
      <div className="card-head">
        <h2>{tText(labels.title)}</h2>
        <span className="meta">{tn(groups.length, "{count} group")}</span>
      </div>
      {groups.length === 0 ? (
        <p className="text-sm text-fg-muted">{t("No groups match the current filters.")}</p>
      ) : (
        <table className="table table-stack" aria-label={t("Stats groups")} data-testid="analytics-groups">
          <thead>
            <tr>
              <th scope="col">{tText(labels.column)}</th>
              {cols.map((c) => <th scope="col" key={c.field} className="num">{tText(c.label)}</th>)}
              <th scope="col" className="num">{t("Delivered %")}</th>
              <th scope="col" className="num">{t("Bounce %")}</th>
              <th scope="col" className="num">{t("Complaint %")}</th>
              <th scope="col" className="num">{t("Received")}</th>
            </tr>
          </thead>
          <tbody>
            {groups.map((g) => {
              const r = ratesOf(g.totals);
              const s = thresholdState(g.totals, stats.thresholds);
              return (
                <tr key={g.key} data-testid="analytics-group-row">
                  <td>
                    {filterable ? (
                      <button type="button" className="font-medium hover:underline" onClick={() => onPick(g.key)} title={groupBy === "domain" ? t("Filter by this domain") : t("Filter by this tag")}>
                        {g.key}
                      </button>
                    ) : (
                      <span className="font-medium">{g.key}</span>
                    )}
                  </td>
                  {cols.map((c) => (
                    <td key={c.field} className="num" {...(c.field === "sent" ? { "data-sm": "end" } : { "data-sm": "hide" })}>
                      {c.field === "sent" && <span className="gl-l">{t("Sent")}</span>}
                      {formatNumber(g.totals[c.field])}
                    </td>
                  ))}
                  <td className="num" data-sm="hide"><span className="gl-l">{t("Delivered %")}</span>{formatPercent(r.delivered)}%</td>
                  <td className="num" data-sm="hide">
                    <span className="gl-l">{t("Bounce %")}</span>{formatPercent(r.bounced)}%
                    {s.bounceBreached && <Mark status="warn" label={t("Over the bounce alert threshold")} />}
                  </td>
                  <td className="num" data-sm="hide">
                    <span className="gl-l">{t("Complaint %")}</span>{formatPercent(r.complained)}%
                    {s.complaintBreached && <Mark status="warn" label={t("Over the complaint alert threshold")} />}
                  </td>
                  <td className="num" data-sm="hide"><span className="gl-l">{t("Received")}</span>{formatNumber(g.received)}</td>
                </tr>
              );
            })}
          </tbody>
        </table>
      )}
    </section>
  );
}

/** Share of a domain's DMARC messages that aligned (SPF or DKIM pass). */
export function dmarcAlignedRate(row: Schemas["DmarcDomainSummary"]): number {
  return row.messages > 0 ? row.aligned / row.messages : 0;
}

function DmarcSection({ range, domain }: { range: Range; domain: string }) {
  useLocale();
  const q = useDmarcSummary(range, domain || undefined);
  const rows = q.data?.domains ?? [];
  return (
    <section className="card" aria-label={t("DMARC reports")} data-testid="analytics-dmarc">
      <div className="card-head">
        <h2>{t("DMARC reports")}</h2>
        <span className="meta hidden sm:inline">{t("aggregate (rua) reports from the last {range}", { range: tText(RANGE_WORDS[range]) })}</span>
      </div>
      {q.isError ? (
        <Notice tincture="gules" status="warn" title={t("Could not read DMARC reports")}>
          {t("The summary failed to load.")}{" "}
          <Button variant="secondary" size="sm" onClick={() => void q.refetch()}>{t("Retry")}</Button>
        </Notice>
      ) : !q.data ? (
        <Skeleton className="h-[120px] w-full rounded-[20px] bg-bg-hover" />
      ) : rows.length === 0 ? (
        <p className="text-sm text-fg-muted">
          {t("No DMARC aggregate reports in this range. Point a domain's ")}<code>rua=</code>{t(" at an inbound mailbox and providers' daily reports will be parsed and charted here.")}
        </p>
      ) : (
        <table className="table table-stack" aria-label={t("DMARC summary by domain")}>
          <thead>
            <tr>
              <th scope="col">{t("Domain")}</th>
              <th scope="col" className="num">{t("Reports")}</th>
              <th scope="col" className="num">{t("Messages")}</th>
              <th scope="col" className="num">{t("Aligned %")}</th>
              <th scope="col" className="num" data-sm="hide">{t("SPF pass")}</th>
              <th scope="col" className="num" data-sm="hide">{t("DKIM pass")}</th>
              <th scope="col" className="num" data-sm="hide">{t("Quarantine")}</th>
              <th scope="col" className="num" data-sm="hide">{t("Reject")}</th>
              <th scope="col" data-sm="hide">{t("Top failing sources")}</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => (
              <tr key={r.domain} data-testid="analytics-dmarc-row">
                <td className="font-medium">{r.domain}</td>
                <td className="num" data-sm="hide"><span className="gl-l">{t("Reports")}</span>{formatNumber(r.reports)}</td>
                <td className="num"><span className="gl-l">{t("Messages")}</span>{formatNumber(r.messages)}</td>
                <td className="num"><span className="gl-l">{t("Aligned %")}</span>{formatPercent(dmarcAlignedRate(r))}%</td>
                <td className="num" data-sm="hide"><span className="gl-l">{t("SPF pass")}</span>{formatNumber(r.spf_pass)}</td>
                <td className="num" data-sm="hide"><span className="gl-l">{t("DKIM pass")}</span>{formatNumber(r.dkim_pass)}</td>
                <td className="num" data-sm="hide"><span className="gl-l">{t("Quarantine")}</span>{formatNumber(r.disposition_quarantine)}</td>
                <td className="num" data-sm="hide"><span className="gl-l">{t("Reject")}</span>{formatNumber(r.disposition_reject)}</td>
                <td data-sm="hide">
                  <span className="gl-l">{t("Top failing sources")}</span>
                  {r.top_failing_sources.length === 0
                    ? "-"
                    : r.top_failing_sources.map((s) => `${s.source_ip} (${s.header_from}) · ${formatNumber(s.messages)}`).join("; ")}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </section>
  );
}

export default function Analytics() {
  useLocale();
  const project = useProject();
  const [range, setRange] = useState<Range>("24h");
  const [domain, setDomain] = useState("");
  const [tag, setTag] = useState("");
  const [tagDraft, setTagDraft] = useState("");
  const [groupBy, setGroupBy] = useState<GroupBy>("");
  const stats = useStats(range, { domain: domain || undefined, tag: tag || undefined, groupBy: groupBy || undefined });
  const domains = useDomains();
  const me = useMe();
  const projectName = me.data?.projects.find((p) => p.slug === project)?.name ?? project;
  const domainNames = domains.data?.data.map((d) => d.name) ?? [];
  const domainOptions = domain && !domainNames.includes(domain) ? [domain, ...domainNames] : domainNames;
  const empty = stats.data !== undefined && stats.data.totals.sent === 0 && stats.data.received === 0;
  const clearFilters = () => {
    setDomain("");
    setTag("");
    setTagDraft("");
  };
  return (
    <>
      <PageHead
        title={t("Analytics")}
        sub={`${t("{project}, last {range}", { project: projectName, range: tText(RANGE_WORDS[range]) })}${domain ? t(", {domain}", { domain }) : ""}${tag ? t(", tag {tag}", { tag }) : ""}`}
        actions={
          <Seg
            label={t("Range")}
            value={range}
            onChange={setRange}
            options={[
              { value: "24h", label: "24 h" },
              { value: "7d", label: "7 d" },
              { value: "30d", label: "30 d" },
            ]}
          />
        }
      />
      <div className="filterbar">
        <Select
          className="select"
          value={domain}
          onChange={(e) => setDomain(e.target.value)}
          aria-label={t("Sender domain")}
          data-testid="analytics-domain"
        >
          <option value="">{t("All domains")}</option>
          {domainOptions.map((name) => (
            <option key={name} value={name}>{name}</option>
          ))}
        </Select>
        <form
          className="input search"
          role="search"
          onSubmit={(e) => {
            e.preventDefault();
            setTag(tagDraft.trim());
          }}
        >
          <input
            value={tagDraft}
            onChange={(e) => setTagDraft(e.target.value)}
            onBlur={() => tagDraft.trim() !== tag && setTag(tagDraft.trim())}
            placeholder={t("Tag kind=receipt")}
            aria-label={t("Tag")}
            className="h-full min-w-0 flex-1 bg-transparent outline-none placeholder:text-fg-subtle"
            data-testid="analytics-tag"
          />
        </form>
        <Seg
          wrap
          label={t("Group by")}
          value={groupBy}
          onChange={setGroupBy}
          options={[
            { value: "", label: t("No grouping") },
            { value: "domain", label: t("Domain") },
            { value: "tag", label: t("Tag") },
            { value: "provider", label: t("Provider") },
            { value: "template", label: t("Template") },
            { value: "topic", label: t("Topic") },
          ]}
        />
      </div>
      {stats.isError ? (
        <ErrorState error={stats.error} retry={() => void stats.refetch()} />
      ) : !stats.data ? (
        <Skeleton className="h-[300px] w-full rounded-[20px] bg-bg-hover" />
      ) : empty ? (
        <Empty
          title={t("No mail in this range")}
          action={(domain || tag) ? <Button variant="secondary" size="sm" onClick={clearFilters}>{t("Clear filters")}</Button> : undefined}
        >
          {`${t("Nothing was sent or received in the last {range}", { range: tText(RANGE_WORDS[range]) })}${domain ? t(" from {domain}", { domain }) : ""}${tag ? t(" with tag {tag}", { tag }) : ""}${t(". Widen the range or clear the filters to see volume here.")}`}
        </Empty>
      ) : (
        <>
          <ThresholdAlert stats={stats.data} />
          <Totals stats={stats.data} range={range} />
          {stats.data.totals.sent > 0 && (
            <>
              <Health stats={stats.data} />
              <VolumeChart buckets={stats.data.buckets} hourly={range === "24h"} />
              <RateChart stats={stats.data} hourly={range === "24h"} />
            </>
          )}
          {groupBy !== "" && (
            <GroupsTable
              stats={stats.data}
              groupBy={groupBy}
              onPick={(key) => {
                if (groupBy === "domain") setDomain(key);
                else if (groupBy === "tag") {
                  setTag(key);
                  setTagDraft(key);
                }
              }}
            />
          )}
        </>
      )}
      {/* DMARC reads its own endpoint, so it stays visible even when the
          sending stats above are empty or errored. */}
      <DmarcSection range={range} domain={domain} />
    </>
  );
}
