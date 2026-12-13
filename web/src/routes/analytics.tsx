import { useState } from "react";

import type { Schemas } from "@/api/client";
import { useDmarcSummary, useDomains, useMe, useStats } from "@/api/queries";
import { Swatch, Notice } from "@/components/brand/devices";
import { Mark } from "@/components/brand/marks";
import { smoothPath, VolumeChart } from "@/components/brand/volume-chart";
import { Empty, ErrorState, PageHead, Seg } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { formatNumber, formatPercent } from "@/lib/format";
import { useProject } from "@/lib/project";

import { Health } from "./overview";

type Range = Schemas["StatsRange"];
type Counts = Schemas["StatsCounts"];
type GroupBy = "" | "domain" | "tag";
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
    ? new Date(start).toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit" })
    : new Date(start).toLocaleDateString("en-US", { weekday: "short", day: "numeric" });
}

const RATE_PANELS: { field: RateField; label: string; tincture: "vert" | "gules" | "purpure"; stroke: string }[] = [
  { field: "delivered", label: "Delivered", tincture: "vert", stroke: "var(--vert)" },
  { field: "bounced", label: "Bounced", tincture: "gules", stroke: "var(--gules)" },
  { field: "complained", label: "Complained", tincture: "purpure", stroke: "var(--purpure)" },
];

function RateChart({ stats, hourly }: { stats: Schemas["Stats"]; hourly: boolean }) {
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
        <h2 id="rates-title">Rates per {hourly ? "hour" : "day"}</h2>
        <span className="meta hidden sm:inline">each panel its own scale; the dashed line is the alert threshold</span>
        <div className="actions">
          <Button variant="ghost" size="sm" onClick={() => setAsTable((v) => !v)} aria-pressed={asTable}>
            {asTable ? "Show as chart" : "Show as table"}
          </Button>
        </div>
      </div>
      {asTable ? (
        <div className="overflow-x-auto">
          <table className="table table-plain table-compact" aria-label="Rates per bucket">
            <thead>
              <tr>
                <th scope="col">{hourly ? "Hour" : "Day"}</th>
                {RATE_PANELS.map((p) => (
                  <th key={p.field} scope="col" className="num">{p.label}</th>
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
            <span className="row-3"><Swatch tincture={p.tincture} /><b>{p.label}</b></span>
            <span>peak {formatPercent(p.peak)}%</span>
            {p.threshold !== undefined && <span>alert at {formatPercent(p.threshold)}%</span>}
          </div>
          <div className="vol" style={{ height: 90 }}>
            <div className="y"><span>{formatPercent(p.max)}%</span><span>{formatPercent(p.max / 2)}%</span><span>0</span></div>
            <div className="plot" role="img" aria-label={`${p.label} rate per ${hourly ? "hour" : "day"}, peak ${formatPercent(p.peak)}%`}>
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

function Totals({ stats, range }: { stats: Schemas["Stats"]; range: Range }) {
  const t = stats.totals;
  const r = ratesOf(t);
  const cards: { label: string; status: string; value: number; sub: string; meta?: string }[] = [
    { label: "Sent", status: "sent", value: t.sent, sub: `in the last ${RANGE_WORDS[range]}` },
    { label: "Delivered", status: "delivered", value: t.delivered, sub: `${formatPercent(r.delivered)}% of sent` },
    { label: "Bounced", status: "bounced", value: t.bounced, sub: `${formatPercent(r.bounced)}% of sent`, meta: `alert at ${formatPercent(stats.thresholds.bounce_rate)}%` },
    { label: "Complained", status: "complained", value: t.complained, sub: `${formatPercent(r.complained)}% of sent`, meta: `alert at ${formatPercent(stats.thresholds.complaint_rate)}%` },
    { label: "Failed", status: "failed", value: t.failed, sub: `${formatPercent(r.failed)}% of sent` },
    { label: "Suppressed", status: "suppressed", value: t.suppressed, sub: `${formatPercent(r.suppressed)}% of sent` },
    { label: "Received", status: "received", value: stats.received, sub: "inbound messages" },
  ];
  return (
    <section className="section cols cols-3" aria-label="Totals" data-testid="analytics-totals">
      {cards.map((c) => (
        <div className="card" key={c.label}>
          <div className="card-head">
            <h2>{c.label}</h2>
            {c.meta && <span className="meta">{c.meta}</span>}
          </div>
          <div className="figure">
            <Mark status={c.status} label="" />{formatNumber(c.value)}
          </div>
          <div className="figure-l">{c.sub}</div>
        </div>
      ))}
    </section>
  );
}

function ThresholdAlert({ stats }: { stats: Schemas["Stats"] }) {
  const t = stats.totals;
  const s = thresholdState(t, stats.thresholds);
  if (!s.breached) return null;
  const parts: string[] = [];
  if (s.bounceBreached) parts.push(`bounce rate ${formatPercent(s.bounceRate)}% is over the ${formatPercent(stats.thresholds.bounce_rate)}% alert level (${formatNumber(t.bounced)} bounced of ${formatNumber(t.sent)} sent)`);
  if (s.complaintBreached) parts.push(`complaint rate ${formatPercent(s.complaintRate)}% is over the ${formatPercent(stats.thresholds.complaint_rate)}% alert level (${formatNumber(t.complained)} complaints of ${formatNumber(t.sent)} sent)`);
  return (
    <div data-testid="analytics-threshold-alert">
      <Notice tincture="gules" status="warn" title="Alert threshold crossed">
        {parts.join("; ")}.
      </Notice>
    </div>
  );
}

function GroupsTable({ stats, groupBy, onPick }: { stats: Schemas["Stats"]; groupBy: Exclude<GroupBy, "">; onPick: (key: string) => void }) {
  const groups = stats.groups ?? [];
  const cols: { label: string; field: keyof Counts }[] = [
    { label: "Sent", field: "sent" },
    { label: "Delivered", field: "delivered" },
    { label: "Bounced", field: "bounced" },
    { label: "Complained", field: "complained" },
    { label: "Failed", field: "failed" },
    { label: "Suppressed", field: "suppressed" },
  ];
  return (
    <section className="card" aria-label="Grouped stats">
      <div className="card-head">
        <h2>{groupBy === "domain" ? "By sender domain" : "By tag"}</h2>
        <span className="meta">{groups.length} {groups.length === 1 ? "group" : "groups"}</span>
      </div>
      {groups.length === 0 ? (
        <p className="text-sm text-fg-muted">No groups match the current filters.</p>
      ) : (
        <table className="table table-stack" aria-label="Stats groups" data-testid="analytics-groups">
          <thead>
            <tr>
              <th scope="col">{groupBy === "domain" ? "Domain" : "Tag"}</th>
              {cols.map((c) => <th scope="col" key={c.field} className="num">{c.label}</th>)}
              <th scope="col" className="num">Delivered %</th>
              <th scope="col" className="num">Bounce %</th>
              <th scope="col" className="num">Complaint %</th>
              <th scope="col" className="num">Received</th>
            </tr>
          </thead>
          <tbody>
            {groups.map((g) => {
              const r = ratesOf(g.totals);
              const s = thresholdState(g.totals, stats.thresholds);
              return (
                <tr key={g.key} data-testid="analytics-group-row">
                  <td>
                    <button type="button" className="font-medium hover:underline" onClick={() => onPick(g.key)} title={groupBy === "domain" ? "Filter by this domain" : "Filter by this tag"}>
                      {g.key}
                    </button>
                  </td>
                  {cols.map((c) => (
                    <td key={c.field} className="num" {...(c.field === "sent" ? { "data-sm": "end" } : { "data-sm": "hide" })}>
                      {c.field === "sent" && <span className="gl-l">Sent</span>}
                      {formatNumber(g.totals[c.field])}
                    </td>
                  ))}
                  <td className="num" data-sm="hide"><span className="gl-l">Delivered %</span>{formatPercent(r.delivered)}%</td>
                  <td className="num" data-sm="hide">
                    <span className="gl-l">Bounce %</span>{formatPercent(r.bounced)}%
                    {s.bounceBreached && <Mark status="warn" label="Over the bounce alert threshold" />}
                  </td>
                  <td className="num" data-sm="hide">
                    <span className="gl-l">Complaint %</span>{formatPercent(r.complained)}%
                    {s.complaintBreached && <Mark status="warn" label="Over the complaint alert threshold" />}
                  </td>
                  <td className="num" data-sm="hide"><span className="gl-l">Received</span>{formatNumber(g.received)}</td>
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
  const q = useDmarcSummary(range, domain || undefined);
  const rows = q.data?.domains ?? [];
  return (
    <section className="card" aria-label="DMARC reports" data-testid="analytics-dmarc">
      <div className="card-head">
        <h2>DMARC reports</h2>
        <span className="meta hidden sm:inline">aggregate (rua) reports from the last {RANGE_WORDS[range]}</span>
      </div>
      {q.isError ? (
        <Notice tincture="gules" status="warn" title="Could not read DMARC reports">
          The summary failed to load.{" "}
          <Button variant="secondary" size="sm" onClick={() => void q.refetch()}>Retry</Button>
        </Notice>
      ) : !q.data ? (
        <Skeleton className="h-[120px] w-full rounded-[20px] bg-bg-hover" />
      ) : rows.length === 0 ? (
        <p className="text-sm text-fg-muted">
          No DMARC aggregate reports in this range. Point a domain&rsquo;s <code>rua=</code> at an inbound
          mailbox and providers&rsquo; daily reports will be parsed and charted here.
        </p>
      ) : (
        <table className="table table-stack" aria-label="DMARC summary by domain">
          <thead>
            <tr>
              <th scope="col">Domain</th>
              <th scope="col" className="num">Reports</th>
              <th scope="col" className="num">Messages</th>
              <th scope="col" className="num">Aligned %</th>
              <th scope="col" className="num" data-sm="hide">SPF pass</th>
              <th scope="col" className="num" data-sm="hide">DKIM pass</th>
              <th scope="col" className="num" data-sm="hide">Quarantine</th>
              <th scope="col" className="num" data-sm="hide">Reject</th>
              <th scope="col" data-sm="hide">Top failing sources</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => (
              <tr key={r.domain} data-testid="analytics-dmarc-row">
                <td className="font-medium">{r.domain}</td>
                <td className="num" data-sm="hide"><span className="gl-l">Reports</span>{formatNumber(r.reports)}</td>
                <td className="num"><span className="gl-l">Messages</span>{formatNumber(r.messages)}</td>
                <td className="num"><span className="gl-l">Aligned %</span>{formatPercent(dmarcAlignedRate(r))}%</td>
                <td className="num" data-sm="hide"><span className="gl-l">SPF pass</span>{formatNumber(r.spf_pass)}</td>
                <td className="num" data-sm="hide"><span className="gl-l">DKIM pass</span>{formatNumber(r.dkim_pass)}</td>
                <td className="num" data-sm="hide"><span className="gl-l">Quarantine</span>{formatNumber(r.disposition_quarantine)}</td>
                <td className="num" data-sm="hide"><span className="gl-l">Reject</span>{formatNumber(r.disposition_reject)}</td>
                <td data-sm="hide">
                  <span className="gl-l">Top failing sources</span>
                  {r.top_failing_sources.length === 0
                    ? "—"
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
        title="Analytics"
        sub={`${projectName}, last ${RANGE_WORDS[range]}${domain ? `, ${domain}` : ""}${tag ? `, tag ${tag}` : ""}`}
        actions={
          <Seg
            label="Range"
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
        <select
          className="select"
          value={domain}
          onChange={(e) => setDomain(e.target.value)}
          aria-label="Sender domain"
          data-testid="analytics-domain"
        >
          <option value="">All domains</option>
          {domainOptions.map((name) => (
            <option key={name} value={name}>{name}</option>
          ))}
        </select>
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
            placeholder="Tag kind=receipt"
            aria-label="Tag"
            className="h-full min-w-0 flex-1 bg-transparent outline-none placeholder:text-fg-subtle"
            data-testid="analytics-tag"
          />
        </form>
        <Seg
          label="Group by"
          value={groupBy}
          onChange={setGroupBy}
          options={[
            { value: "", label: "No grouping" },
            { value: "domain", label: "Domain" },
            { value: "tag", label: "Tag" },
          ]}
        />
      </div>
      {stats.isError ? (
        <ErrorState error={stats.error} retry={() => void stats.refetch()} />
      ) : !stats.data ? (
        <Skeleton className="h-[300px] w-full rounded-[20px] bg-bg-hover" />
      ) : empty ? (
        <Empty
          title="No mail in this range"
          action={(domain || tag) ? <Button variant="secondary" size="sm" onClick={clearFilters}>Clear filters</Button> : undefined}
        >
          Nothing was sent or received in the last {RANGE_WORDS[range]}
          {domain ? ` from ${domain}` : ""}
          {tag ? ` with tag ${tag}` : ""}. Widen the range or clear the filters to see volume here.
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
                if (groupBy === "domain") {
                  setDomain(key);
                } else {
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
