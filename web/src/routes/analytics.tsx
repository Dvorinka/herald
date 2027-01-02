import { Select } from "@/components/ui/select";
import { useState } from "react";

import type { Schemas } from "@/api/client";
import { useMe } from "@/api/queries/auth";
import { useDomains } from "@/api/queries/domains";
import { useDeliverabilityReports, useDmarcSummary, useStats, useTrackingLinks } from "@/api/queries/stats";
import { Meter, Notice } from "@/components/brand/devices";
import { GroupsTable } from "@/components/brand/groups-table";
import { HeatRows, type HeatRow } from "@/components/brand/heat-rows";
import { VolumeChart } from "@/components/brand/volume-chart";
import { Empty, ErrorState, PageHead, Seg } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { formatHour, formatNumber, formatPercent } from "@/lib/format";
import { intlLocale, t, tn, tText, useLocale } from "@/lib/i18n";
import { useMode } from "@/lib/mode";
import { useProject } from "@/lib/project";

import { Health } from "./overview";

type Range = Schemas["StatsRange"];
type Counts = Schemas["StatsCounts"];
type GroupBy = "" | "domain" | "tag" | "provider" | "template" | "topic";
type RateField = "delivered" | "bounced" | "complained";

const RANGE_WORDS: Record<Range, string> = { "24h": "24 hours", "7d": "7 days", "30d": "30 days", "90d": "90 days" };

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
  minSample: number;
  belowMinSample: boolean;
  bounceBreached: boolean;
  complaintBreached: boolean;
  rawBounceOver: boolean;
  rawComplaintOver: boolean;
  breached: boolean;
}

/** Whether the bounce and complaint rates cross the project's alert thresholds (requires min_sample_size sent emails). */
export function thresholdState(counts: Counts, thresholds: Schemas["Stats"]["thresholds"]): ThresholdState {
  const bounceRate = rateOf(counts.bounced, counts.sent);
  const complaintRate = rateOf(counts.complained, counts.sent);
  const minSample = thresholds.min_sample_size ?? 50;
  const belowMinSample = counts.sent < minSample;
  const rawBounceOver = bounceRate > thresholds.bounce_rate;
  const rawComplaintOver = complaintRate > thresholds.complaint_rate;
  const bounceBreached = !belowMinSample && rawBounceOver;
  const complaintBreached = !belowMinSample && rawComplaintOver;
  return {
    bounceRate,
    complaintRate,
    minSample,
    belowMinSample,
    bounceBreached,
    complaintBreached,
    rawBounceOver,
    rawComplaintOver,
    breached: bounceBreached || complaintBreached,
  };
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
  const rows = RATE_PANELS.map((p): HeatRow => {
    const limit = p.field === "bounced" ? stats.thresholds.bounce_rate : p.field === "complained" ? stats.thresholds.complaint_rate : undefined;
    const values = series.map((s) => s[p.field]);
    return {
      key: p.field, label: tText(p.label), tincture: p.tincture, values,
      // Delivery lives near the top, so its scale starts at 90%.
      ...(p.field === "delivered" ? { min: 0.9, max: 1 } : { max: Math.max(limit ?? 0, ...values, 0.0001) }),
      ...(limit === undefined ? {} : { limit }),
    };
  });
  const every = hourly ? 3 : n > 10 ? 5 : 1;
  return (
    <section className="section card" aria-labelledby="rates-title" data-testid="analytics-rates">
      <div className="card-head">
        <h2 id="rates-title">{hourly ? t("Rates per hour") : t("Rates per day")}</h2>
        <span className="meta hidden sm:inline">{t("stronger is more; a ringed cell crossed its alert level")}</span>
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
        <HeatRows rows={rows} columns={series.map((x) => bucketLabel(x.start, hourly))} every={every} />
      )}
    </section>
  );
}

function ThresholdAlert({ stats }: { stats: Schemas["Stats"] }) {
  useLocale();
  const tot = stats.totals;
  const s = thresholdState(tot, stats.thresholds);
  if (!s.breached) {
    if (tot.sent > 0 && s.belowMinSample && (s.rawBounceOver || s.rawComplaintOver)) {
      return (
        <div data-testid="analytics-low-volume-note">
          <Notice tincture="argent" status="pending" title={t("Low volume - alerts paused")}>
            {t("Rate alerts wait for at least {min} live sent emails ({sent} sent in this range). Test-mode sends and AWS SES mailbox simulator addresses (@simulator.amazonses.com) are excluded.", { min: formatNumber(s.minSample), sent: formatNumber(tot.sent) })}
          </Notice>
        </div>
      );
    }
    return null;
  }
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

/** Share of a domain's DMARC messages that aligned (SPF or DKIM pass). */
export function dmarcAlignedRate(row: Schemas["DmarcDomainSummary"]): number {
  return row.messages > 0 ? row.aligned / row.messages : 0;
}

function DmarcSection({ range, domain }: { range: Range; domain: string }) {
  useLocale();
  const q = useDmarcSummary(range, domain || undefined);
  const rows = q.data?.domains ?? [];
  return (
    <section className="section card" aria-label={t("DMARC reports")} data-testid="analytics-dmarc">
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
        <table className="table table-stack groups" aria-label={t("DMARC summary by domain")}>
          <colgroup>
            <col style={{ width: "20%" }} />
            <col />
            <col style={{ width: 100 }} />
            <col style={{ width: 110 }} />
            <col style={{ width: 90 }} />
            <col style={{ width: "26%" }} />
          </colgroup>
          <thead>
            <tr>
              <th scope="col">{t("Domain")}</th>
              <th scope="col"><span className="sr-only">{t("Aligned %")}</span></th>
              <th scope="col" className="num">{t("Aligned %")}</th>
              <th scope="col" className="num">{t("Messages")}</th>
              <th scope="col" className="num">{t("Reports")}</th>
              <th scope="col">{t("Top failing sources")}</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => (
              <tr key={r.domain} data-testid="analytics-dmarc-row">
                <td className="font-medium">{r.domain}</td>
                <td data-sm="hide">
                  <div className="groups-bar" title={t("SPF {spf}, DKIM {dkim}, quarantined {quarantined}, rejected {rejected}", { spf: formatNumber(r.spf_pass), dkim: formatNumber(r.dkim_pass), quarantined: formatNumber(r.disposition_quarantine), rejected: formatNumber(r.disposition_reject) })}>
                    <Meter
                      label={t("{aligned} of {messages} messages aligned", { aligned: formatNumber(r.aligned), messages: formatNumber(r.messages) })}
                      parts={[
                        { key: "a", label: "Aligned", value: r.aligned, tincture: "vert" },
                        { key: "f", label: "Failing", value: r.messages - r.aligned, tincture: "gules" },
                      ]}
                    />
                  </div>
                </td>
                <td className="num" data-sm="end">{formatPercent(dmarcAlignedRate(r))}%</td>
                <td className="num" data-sm="hide">{formatNumber(r.messages)}</td>
                <td className="num" data-sm="hide">{formatNumber(r.reports)}</td>
                <td data-sm="hide">
                  {r.top_failing_sources.length === 0
                    ? "-"
                    : r.top_failing_sources.map((x) => <span key={x.source_ip} className="val" title={x.header_from}>{x.source_ip} · {formatNumber(x.messages)}</span>)}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </section>
  );
}

function TrackingLinksSection() {
  useLocale();
  const q = useTrackingLinks();
  const rows = q.data?.data ?? [];
  return (
    <section className="section card" aria-label={t("Tracked links")} data-testid="analytics-tracking-links">
      <div className="card-head">
        <h2>{t("Tracked links")}</h2>
        <span className="meta hidden sm:inline">{t("human clicks exclude bot-flagged hits")}</span>
      </div>
      {q.isError ? (
        <ErrorState error={q.error} retry={() => void q.refetch()} />
      ) : !q.data ? (
        <Skeleton className="h-[120px] w-full rounded-[20px] bg-bg-hover" />
      ) : rows.length === 0 ? (
        <p className="text-sm text-fg-muted">
          {t("No tracked links yet. Links appear here once a project with click tracking on sends a message.")}
        </p>
      ) : (
        <table className="table table-stack groups" aria-label={t("Tracked links")}>
          <thead>
            <tr>
              <th scope="col">{t("Link")}</th>
              <th scope="col">{t("Channel")}</th>
              <th scope="col" className="num">{t("Human clicks")}</th>
              <th scope="col" className="num">{t("Unique")}</th>
              <th scope="col" className="num">{t("All clicks")}</th>
              <th scope="col">{t("Last clicked")}</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => (
              <tr key={r.id} data-testid="analytics-tracking-link-row">
                <td>
                  <div className="font-medium">{r.label || r.target_url}</div>
                  <div className="subtle mono">{r.label ? r.target_url : r.subject_id}</div>
                </td>
                <td>{r.channel}</td>
                <td className="num">{formatNumber(r.human_clicks)}</td>
                <td className="num">{formatNumber(r.unique_clicks)}</td>
                <td className="num">{formatNumber(r.clicks)}</td>
                <td>{r.last_clicked_at ? new Date(r.last_clicked_at).toLocaleString(intlLocale()) : "-"}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </section>
  );
}

function summaryLine(summary: Schemas["DeliverabilityReport"]["summary"]): string {
  return Object.entries(summary)
    .map(([k, v]) => `${k}: ${typeof v === "object" && v !== null ? JSON.stringify(v) : String(v)}`)
    .join(" · ");
}

function DeliverabilitySection({ domain }: { domain: string }) {
  useLocale();
  const q = useDeliverabilityReports({ domain: domain || undefined });
  const rows = q.data?.data ?? [];
  return (
    <section className="section card" aria-label={t("Deliverability snapshots")} data-testid="analytics-deliverability">
      <div className="card-head">
        <h2>{t("Deliverability snapshots")}</h2>
        <span className="meta hidden sm:inline">{t("domain-level Postmaster and seed-placement imports")}</span>
      </div>
      {q.isError ? (
        <ErrorState error={q.error} retry={() => void q.refetch()} />
      ) : !q.data ? (
        <Skeleton className="h-[120px] w-full rounded-[20px] bg-bg-hover" />
      ) : rows.length === 0 ? (
        <p className="text-sm text-fg-muted">
          {t("No deliverability snapshots yet. Import a Google Postmaster or seed-placement report with POST /v1/deliverability/reports.")}
        </p>
      ) : (
        <table className="table table-stack groups" aria-label={t("Deliverability snapshots")}>
          <thead>
            <tr>
              <th scope="col">{t("Domain")}</th>
              <th scope="col">{t("Kind")}</th>
              <th scope="col">{t("Period")}</th>
              <th scope="col">{t("Source")}</th>
              <th scope="col">{t("Summary")}</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => (
              <tr key={r.id} data-testid="analytics-deliverability-row">
                <td className="font-medium">{r.domain}</td>
                <td>{r.kind}</td>
                <td>{new Date(r.period_start).toLocaleDateString(intlLocale())} - {new Date(r.period_end).toLocaleDateString(intlLocale())}</td>
                <td>{r.source || "-"}</td>
                <td className="mono text-xs">{summaryLine(r.summary)}</td>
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
  const mode = useMode();
  const [range, setRange] = useState<Range>("24h");
  const [domain, setDomain] = useState("");
  const [tag, setTag] = useState("");
  const [tagDraft, setTagDraft] = useState("");
  const [groupBy, setGroupBy] = useState<GroupBy>("");
  const stats = useStats(range, { mode, domain: domain || undefined, tag: tag || undefined, groupBy: groupBy || undefined });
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
          <div className="flex flex-wrap items-center gap-2">
            <Seg
              label={t("Range")}
              value={range}
              onChange={setRange}
              options={[
                { value: "24h", label: "24 h" },
                { value: "7d", label: "7 d" },
                { value: "30d", label: "30 d" },
                { value: "90d", label: "90 d" },
              ]}
            />
            <a
              className="btn secondary sm inline-flex items-center rounded-full border border-border-strong px-3 py-1.5 text-xs font-medium hover:bg-bg-hover"
              href={`/v1/stats/export?range=${range}&mode=${mode}&format=csv`}
              download={`herald-stats-${range}.csv`}
              data-testid="analytics-export-csv"
            >
              {t("Export CSV")}
            </a>
            <a
              className="btn secondary sm inline-flex items-center rounded-full border border-border-strong px-3 py-1.5 text-xs font-medium hover:bg-bg-hover"
              href={`/v1/stats/export?range=${range}&mode=${mode}&format=json`}
              download={`herald-stats-${range}.json`}
              data-testid="analytics-export-json"
            >
              {t("Export JSON")}
            </a>
          </div>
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
          <VolumeChart buckets={stats.data.buckets} hourly={range === "24h"} received={stats.data.received} />
          {stats.data.totals.sent > 0 && (
            <>
              <Health stats={stats.data} />
              <RateChart stats={stats.data} hourly={range === "24h"} />
            </>
          )}
          {stats.data.latency && stats.data.latency.sample_size > 0 && (
            <section className="card grid gap-3" style={{ padding: "var(--card-pad)" }} data-testid="analytics-latency-card">
              <div className="flex items-center justify-between gap-2">
                <h2 className="text-lg font-medium">{t("Delivery latency")}</h2>
                <span className="meta">{tn(stats.data.latency.sample_size, "{count} sample")}</span>
              </div>
              <div className="grid grid-cols-3 gap-4 text-sm">
                <div><div className="text-xs text-fg-subtle">p50</div><div className="mono text-xl font-medium">{formatNumber(Math.round(stats.data.latency.p50_ms))} ms</div></div>
                <div><div className="text-xs text-fg-subtle">p95</div><div className="mono text-xl font-medium">{formatNumber(Math.round(stats.data.latency.p95_ms))} ms</div></div>
                <div><div className="text-xs text-fg-subtle">p99</div><div className="mono text-xl font-medium">{formatNumber(Math.round(stats.data.latency.p99_ms))} ms</div></div>
              </div>
            </section>
          )}
          {stats.data.mailbox_providers && stats.data.mailbox_providers.length > 0 && (
            <section className="card grid gap-3" style={{ padding: "var(--card-pad)" }} data-testid="analytics-mailbox-providers">
              <h2 className="text-lg font-medium">{t("Mailbox providers")}</h2>
              <table className="table table-compact" aria-label={t("Mailbox providers")}>
                <thead>
                  <tr>
                    <th scope="col">{t("Provider")}</th>
                    <th scope="col" className="num">{t("Sent")}</th>
                    <th scope="col" className="num">{t("Delivered")}</th>
                    <th scope="col" className="num">{t("Bounced")}</th>
                  </tr>
                </thead>
                <tbody>
                  {stats.data.mailbox_providers.map((mp) => (
                    <tr key={mp.provider}>
                      <td className="font-medium capitalize">{mp.provider}</td>
                      <td className="num mono">{formatNumber(mp.sent)}</td>
                      <td className="num mono">{formatNumber(mp.delivered)}</td>
                      <td className="num mono">{formatNumber(mp.bounced)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </section>
          )}
          {groupBy !== "" && (
            <GroupsTable
              stats={stats.data}
              kind={groupBy}
              title={tText(GROUP_LABELS[groupBy].title)}
              column={tText(GROUP_LABELS[groupBy].column)}
              testId="analytics-groups"
              rowTestId="analytics-group-row"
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
      {/* These read their own endpoints, so they stay visible even when the
          sending stats above are empty or errored. */}
      <TrackingLinksSection />
      <DeliverabilitySection domain={domain} />
      <DmarcSection range={range} domain={domain} />
    </>
  );
}
