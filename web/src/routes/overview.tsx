import { ArrowRight, Send } from "lucide-react";
import { motion } from "motion/react";
import { useRef, useState } from "react";
import { Link } from "react-router";

import type { Schemas } from "@/api/client";
import { useApiKeys, useDomains, useInboundList, useMe, useStats, useWebhookEndpoints } from "@/api/queries";
import { Call } from "@/components/brand/call";
import { CountUp } from "@/components/brand/count-up";
import { Gauge, Meter, Swatch } from "@/components/brand/devices";
import { Glyph, Mark } from "@/components/brand/marks";
import { VolumeChart } from "@/components/brand/volume-chart";
import { ErrorState, PageHead, Seg } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { formatCountdown, formatNumber, formatPercent } from "@/lib/format";
import { setupSteps } from "@/lib/setup-checklist";
import { useFirstTime } from "@/lib/motion";
import { useProject } from "@/lib/project";
import { useShell } from "@/shell/shell-context";

type Range = Schemas["StatsRange"];
const RANGE_WORDS: Record<Range, string> = { "24h": "24 hours", "7d": "7 days", "30d": "30 days" };
type GroupBy = "" | "domain" | "tag" | "provider";

function Hero({ stats, range }: { stats: Schemas["Stats"]; range: Range }) {
  const glyph = useRef<SVGSVGElement>(null);
  const play = useFirstTime("proclamation");
  const t = stats.totals;
  const rate = (n: number) => (t.sent > 0 ? n / t.sent : 0);
  const facts = [
    { status: "delivered", v: `${formatPercent(rate(t.delivered))}%`, l: "Delivered" },
    { status: "bounced", v: `${formatPercent(rate(t.bounced))}%`, l: "Bounced" },
    { status: "complained", v: `${formatPercent(rate(t.complained))}%`, l: "Complaints" },
    { status: "", v: formatNumber(stats.received), l: "Received" },
  ];
  return (
    <section className="hero on-ink" aria-label={`Last ${RANGE_WORDS[range]}`} data-testid="hero">
      <Call bell={glyph} mode={play ? "proclaim" : "still"} wave={30} spread={0.5} />
      <Glyph ref={glyph} className="glyph" />
      <div className="hero-copy">
        <div className="row-3">
          <span className="k">Sent in the last {RANGE_WORDS[range]}</span>
          <span className="live">Live</span>
        </div>
        <div className="big" data-testid="hero-figure">
          <CountUp value={t.sent} play={play} />
        </div>
        <div className="hero-facts">
          {facts.map((f, i) => (
            <motion.div
              key={f.l}
              className="hero-fact"
              initial={play ? { opacity: 0, y: 6 } : false}
              animate={{ opacity: 1, y: 0 }}
              transition={{ duration: 0.3, delay: 0.5 + i * 0.08, ease: [0.2, 0, 0, 1] }}
            >
              <div className="v">
                {f.status && <Mark status={f.status} label="" />}
                {f.v}
              </div>
              <div className="l">{f.l}</div>
            </motion.div>
          ))}
        </div>
      </div>
    </section>
  );
}

function Attention() {
  const project = useProject();
  const hooks = useWebhookEndpoints();
  const failed = useInboundList({ status: "failed" });
  const inbound = useInboundList();
  const domains = useDomains();
  const apiKeys = useApiKeys();
  const steps = setupSteps(project, {
    domains: domains.data?.data,
    // The keys list needs the admin scope; a viewer key cannot read it, so the step drops out.
    apiKeys: apiKeys.isError ? null : apiKeys.data?.data,
    endpoints: hooks.data?.data,
    inboundReceived: inbound.data?.pages[0]?.data.length,
  });
  const items: { key: string; tincture: string; status: string; title: string; text: string; go: string; to: string }[] = [];
  for (const e of hooks.data?.data ?? []) {
    if (e.status !== "failing") continue;
    items.push({
      key: e.id,
      tincture: "or",
      status: "failing",
      title: `${e.description || e.url} webhook is failing`,
      text: `${e.waiting ?? 0} deliveries waiting.${e.disable_at ? ` Disabled in ${formatCountdown(e.disable_at)} if it keeps failing.` : ""}`,
      go: "Inspect deliveries",
      to: `/p/${project}/webhooks/${e.id}`,
    });
  }
  const nFailed = failed.data?.pages[0]?.data.length ?? 0;
  if (nFailed > 0) {
    items.push({
      key: "inbound",
      tincture: "gules",
      status: "failed",
      title: `${nFailed} inbound ${nFailed === 1 ? "message" : "messages"} failed`,
      text: "Raw MIME is stored. Nothing was lost.",
      go: "Review and reprocess",
      to: `/p/${project}/inbound?status=failed`,
    });
  }
  for (const d of domains.data?.data ?? []) {
    if (d.status === "verified") continue;
    const missing = d.records_required - d.records_found;
    items.push({
      key: d.id,
      tincture: "argent",
      status: "pending",
      title: `${d.name} is not verified`,
      text: missing === 1 ? "One DNS record is missing." : `${missing} DNS records are missing.`,
      go: "Check DNS",
      to: `/p/${project}/domains/${d.id}`,
    });
  }
  if (steps === null) {
    return (
      <section className="section" aria-labelledby="attn-title">
        <div className="section-head">
          <h2 id="attn-title">Set up herald</h2>
        </div>
        <Skeleton className="h-[120px] w-full rounded-[20px] bg-bg-hover" />
      </section>
    );
  }
  if (steps.some((s) => !s.done)) {
    const doneCount = steps.filter((s) => s.done).length;
    return (
      <section className="section" aria-labelledby="attn-title">
        <div className="section-head">
          <h2 id="attn-title">Set up herald</h2>
          <span className="meta">{doneCount} of {steps.length} done</span>
        </div>
        <div className="attn setup" data-testid="setup-checklist">
          {steps.map((s) => {
            const inner = (
              <>
                <span className="t"><Mark status={s.done ? "ok" : "pending"} label="" />{s.title}</span>
                <span className="d">{s.detail}</span>
                {!s.done && s.go && <span className="go">{s.go} <ArrowRight size={15} /></span>}
              </>
            );
            return s.to && !s.done ? (
              <Link key={s.key} to={s.to} className="t-argent" data-testid="setup-step">{inner}</Link>
            ) : (
              <div key={s.key} className={`step ${s.done ? "t-vert" : "t-argent"}`} data-testid="setup-step">{inner}</div>
            );
          })}
        </div>
      </section>
    );
  }
  return (
    <section className="section" aria-labelledby="attn-title">
      <div className="section-head">
        <h2 id="attn-title">Needs attention</h2>
        <span className="meta">{items.length === 0 ? "nothing open" : `${items.length} open`}</span>
      </div>
      {items.length === 0 ? (
        <p className="text-fg-muted">Every domain is verified, every endpoint answers and every inbound message was processed.</p>
      ) : (
        <div className="attn">
          {items.slice(0, 3).map((it) => (
            <Link key={it.key} to={it.to} className={`t-${it.tincture}`} data-testid="attn-card">
              <span className="t"><Mark status={it.status} label="" />{it.title}</span>
              <span className="d">{it.text}</span>
              <span className="go">{it.go} <ArrowRight size={15} /></span>
            </Link>
          ))}
        </div>
      )}
    </section>
  );
}

export function Health({ stats }: { stats: Schemas["Stats"] }) {
  const t = stats.totals;
  const stopped = t.failed + t.suppressed;
  const rate = (n: number) => (t.sent > 0 ? n / t.sent : 0);
  const bounce = rate(t.bounced) * 100;
  const complaint = rate(t.complained) * 100;
  const bTh = stats.thresholds.bounce_rate * 100;
  const cTh = stats.thresholds.complaint_rate * 100;
  const peakBucket = stats.buckets
    .filter((b) => b.sent >= 50)
    .reduce<{ r: number; at: string } | null>((best, b) => {
      const r = (b.bounced / b.sent) * 100;
      return !best || r > best.r ? { r, at: b.start } : best;
    }, null);
  const peakWhen = peakBucket
    ? stats.range === "24h"
      ? `at ${new Date(peakBucket.at).toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit" })}`
      : `on ${new Date(peakBucket.at).toLocaleDateString("en-US", { month: "short", day: "numeric" })}`
    : "";
  return (
    <section className="section cols cols-3" aria-label="Delivery health">
      <div className="card">
        <div className="card-head"><h2>Outcomes</h2><span className="meta">{formatNumber(t.sent)} with feedback</span></div>
        <div className="figure">{formatPercent(rate(t.delivered))}<small>%</small></div>
        <div className="figure-l">delivered</div>
        <div style={{ margin: "var(--space-6) 0 var(--space-5)" }}>
          <Meter
            label={`${formatNumber(t.delivered)} delivered, ${formatNumber(t.bounced)} bounced, ${formatNumber(t.complained)} complained, ${formatNumber(stopped)} failed or suppressed`}
            parts={[
              { key: "d", label: "Delivered", value: t.delivered, tincture: "argent" },
              { key: "c", label: "Complained", value: t.complained, tincture: "purpure" },
              { key: "b", label: "Bounced", value: t.bounced, tincture: "gules" },
              { key: "s", label: "Stopped", value: stopped, tincture: "sable" },
            ]}
          />
        </div>
        <div className="legend grid grid-cols-2 gap-x-4 gap-y-2">
          <span><Swatch tincture="argent" />Delivered <b>{formatNumber(t.delivered)}</b></span>
          <span><Swatch tincture="gules" />Bounced <b>{formatNumber(t.bounced)}</b></span>
          <span><Swatch tincture="purpure" />Complained <b>{formatNumber(t.complained)}</b></span>
          <span><Swatch tincture="sable" />Stopped <b>{formatNumber(stopped)}</b></span>
        </div>
      </div>
      <div className="card gauge-card">
        <div className="card-head"><h2>Bounce rate</h2><span className="meta">alert at {formatPercent(stats.thresholds.bounce_rate)}%</span></div>
        <Gauge value={bounce} max={bTh * 2} threshold={bTh} label={`Bounce rate ${formatPercent(rate(t.bounced))}%, alert at ${formatPercent(stats.thresholds.bounce_rate)}%`}>
          <div className="figure">{formatPercent(rate(t.bounced))}<small>%</small></div>
        </Gauge>
        {peakBucket && (
          <div className="foot">
            <Mark status={peakBucket.r > bTh ? "warn" : "ok"} label="" />
            {peakBucket.r > bTh ? `Peaked at ${peakBucket.r.toFixed(1)}% ${peakWhen}` : `Peak ${peakBucket.r.toFixed(1)}% ${peakWhen}, under the limit`}
          </div>
        )}
      </div>
      <div className="card gauge-card">
        <div className="card-head"><h2>Complaint rate</h2><span className="meta">alert at {formatPercent(stats.thresholds.complaint_rate)}%</span></div>
        <Gauge value={complaint} max={cTh * 2} threshold={cTh} label={`Complaint rate ${formatPercent(rate(t.complained))}%, alert at ${formatPercent(stats.thresholds.complaint_rate)}%`}>
          <div className="figure">{formatPercent(rate(t.complained))}<small>%</small></div>
        </Gauge>
        <div className="foot">
          <Mark status={complaint > cTh ? "warn" : "ok"} label="" />
          {complaint > cTh
            ? `${formatNumber(t.complained)} complaints, over the limit`
            : `${formatNumber(t.complained)} ${t.complained === 1 ? "complaint" : "complaints"}, under the limit`}
        </div>
      </div>
    </section>
  );
}

function GroupsTable({ stats, groupBy, onPick }: { stats: Schemas["Stats"]; groupBy: Exclude<GroupBy, "">; onPick: (key: string) => void }) {
  const groups = stats.groups ?? [];
  const cols: { label: string; field: keyof Schemas["StatsCounts"] }[] = [
    { label: "Sent", field: "sent" },
    { label: "Delivered", field: "delivered" },
    { label: "Bounced", field: "bounced" },
    { label: "Complained", field: "complained" },
    { label: "Failed", field: "failed" },
    { label: "Suppressed", field: "suppressed" },
  ];
  const cell = (g: Schemas["StatsGroup"], field: keyof Schemas["StatsCounts"]) => formatNumber(g.totals[field]);
  return (
    <section className="card" aria-label="Grouped stats">
      <div className="card-head">
        <h2>{groupBy === "domain" ? "By sender domain" : groupBy === "tag" ? "By tag" : "By provider"}</h2>
        <span className="meta">{groups.length} {groups.length === 1 ? "group" : "groups"}</span>
      </div>
      {groups.length === 0 ? (
        <p className="text-sm text-fg-muted">No groups match the current filters.</p>
      ) : (
        <table className="table table-stack" aria-label="Stats groups" data-testid="stats-groups">
          <colgroup>
            <col style={{ width: "26%" }} />
            {cols.map((c) => <col key={c.field} />)}
            <col />
          </colgroup>
          <thead>
            <tr>
              <th scope="col">{groupBy === "domain" ? "Domain" : groupBy === "tag" ? "Tag" : "Provider"}</th>
              {cols.map((c) => <th scope="col" key={c.field} className="num">{c.label}</th>)}
              <th scope="col" className="num">Received</th>
            </tr>
          </thead>
          <tbody>
            {groups.map((g) => (
              <tr key={g.key} data-testid="stats-group-row">
                <td>
                  {groupBy === "provider" ? (
                    <span className="font-medium">{g.key}</span>
                  ) : (
                    <button type="button" className="font-medium hover:underline" onClick={() => onPick(g.key)} title={groupBy === "domain" ? "Filter by this domain" : "Filter by this tag"}>
                      {g.key}
                    </button>
                  )}
                </td>
                {cols.map((c) => (
                  <td key={c.field} className="num" {...(c.field === "sent" ? { "data-sm": "end" } : { "data-sm": "hide" })}>
                    {c.field === "sent" && <span className="gl-l">Sent</span>}
                    {cell(g, c.field)}
                  </td>
                ))}
                <td className="num"><span className="gl-l">Received</span>{formatNumber(g.received)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </section>
  );
}

export default function Overview() {
  const project = useProject();
  const { openSendTest } = useShell();
  const [range, setRange] = useState<Range>("24h");
  const [domain, setDomain] = useState("");
  const [domainDraft, setDomainDraft] = useState("");
  const [tag, setTag] = useState("");
  const [tagDraft, setTagDraft] = useState("");
  const [groupBy, setGroupBy] = useState<GroupBy>("");
  const stats = useStats(range, { domain: domain || undefined, tag: tag || undefined, groupBy: groupBy || undefined });
  const me = useMe();
  const projectName = me.data?.projects.find((p) => p.slug === project)?.name ?? project;
  return (
    <>
      <PageHead
        title="Overview"
        sub={domain ? `${projectName}, ${domain}` : `${projectName}, all domains`}
        actions={
          <>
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
            <Button onClick={openSendTest} data-testid="send-test-open">
              <Send />
              Send test email
            </Button>
          </>
        }
      />
      <div className="filterbar">
        <form
          className="input search"
          role="search"
          onSubmit={(e) => {
            e.preventDefault();
            setDomain(domainDraft.trim());
          }}
        >
          <input
            value={domainDraft}
            onChange={(e) => setDomainDraft(e.target.value)}
            onBlur={() => domainDraft.trim() !== domain && setDomain(domainDraft.trim())}
            placeholder="Sender domain mail.acme.test"
            aria-label="Sender domain"
            className="h-full min-w-0 flex-1 bg-transparent outline-none placeholder:text-fg-subtle"
            data-testid="stats-domain"
          />
        </form>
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
            data-testid="stats-tag"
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
            { value: "provider", label: "Provider" },
          ]}
        />
      </div>
      {stats.isError ? (
        <ErrorState error={stats.error} retry={() => void stats.refetch()} />
      ) : !stats.data ? (
        <Skeleton className="h-[300px] w-full rounded-[20px] bg-bg-hover" />
      ) : (
        <Hero stats={stats.data} range={range} />
      )}
      <Attention />
      {stats.data && stats.data.totals.sent > 0 && (
        <>
          <Health stats={stats.data} />
          <VolumeChart buckets={stats.data.buckets} hourly={range === "24h"} />
        </>
      )}
      {stats.data && groupBy !== "" && (
        <GroupsTable
          stats={stats.data}
          groupBy={groupBy}
          onPick={(key) => {
            if (groupBy === "domain") {
              setDomain(key);
              setDomainDraft(key);
            } else if (groupBy === "tag") {
              setTag(key);
              setTagDraft(key);
            }
          }}
        />
      )}
    </>
  );
}
