import { ArrowRight, Inbox, MessageSquareText, PhoneCall, Send } from "lucide-react";
import { m } from "motion/react";
import { useRef, useState } from "react";
import { Link } from "react-router";

import type { Schemas } from "@/api/client";
import { useApiKeys } from "@/api/queries/api-keys";
import { useMe } from "@/api/queries/auth";
import { useDomains } from "@/api/queries/domains";
import { useInboundList } from "@/api/queries/inbound";
import { useStats } from "@/api/queries/stats";
import { useWebhookEndpoints } from "@/api/queries/webhooks";
import { Call } from "@/components/brand/call";
import { CountUp } from "@/components/brand/count-up";
import { Gauge, Meter, Swatch } from "@/components/brand/devices";
import { Glyph, Mark } from "@/components/brand/marks";
import { VolumeChart } from "@/components/brand/volume-chart";
import { ErrorState, PageHead, Seg } from "@/components/common";
import { LiveOpsPulse } from "@/components/live-ops-pulse";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { formatCountdown, formatHour, formatNumber, formatPercent } from "@/lib/format";
import { intlLocale, t, tn, tText, useLocale } from "@/lib/i18n";
import { setupSteps } from "@/lib/setup-checklist";
import { useFirstTime } from "@/lib/motion";
import { modeSuffix, useMode } from "@/lib/mode";
import { useProject } from "@/lib/project";
import { useShell } from "@/shell/shell-context";

type Range = Schemas["StatsRange"];
const RANGE_WORDS: Record<Range, string> = { "24h": "24 hours", "7d": "7 days", "30d": "30 days" };
type GroupBy = "" | "domain" | "tag" | "provider";

function Hero({ stats, range }: { stats: Schemas["Stats"]; range: Range }) {
  useLocale();
  const project = useProject();
  const mode = useMode();
  const glyph = useRef<SVGSVGElement>(null);
  const play = useFirstTime("proclamation");
  const tot = stats.totals;
  const rate = (n: number) => (tot.sent > 0 ? n / tot.sent : 0);
  const emailLink = (status: string) => {
    const q = new URLSearchParams({ status });
    if (mode === "test") q.set("mode", "test");
    return `/p/${project}/emails?${q.toString()}`;
  };
  const facts = [
    { status: "delivered", v: `${formatPercent(rate(tot.delivered))}%`, l: "Delivered", to: emailLink("delivered") },
    { status: "bounced", v: `${formatPercent(rate(tot.bounced))}%`, l: "Bounced", to: emailLink("bounced") },
    { status: "complained", v: `${formatPercent(rate(tot.complained))}%`, l: "Complaints", to: emailLink("complained") },
    { status: "", v: formatNumber(stats.received), l: "Received", to: `/p/${project}/inbound${modeSuffix(mode)}` },
  ];
  return (
    <section className="hero on-ink" aria-label={t("Last {range}", { range: tText(RANGE_WORDS[range]) })} data-testid="hero">
      <Call bell={glyph} mode={play ? "proclaim" : "still"} wave={30} spread={0.5} />
      <Glyph ref={glyph} className="glyph" />
      <div className="hero-copy">
        <div className="row-3">
          <span className="k">{t("Sent in the last {range}", { range: tText(RANGE_WORDS[range]) })}</span>
          <span className="live">{t("Live")}</span>
        </div>
        <div className="big" data-testid="hero-figure">
          <CountUp value={tot.sent} play={play} />
        </div>
        <div className="hero-facts">
          {facts.map((f, i) => (
            <m.div
              key={f.l}
              className="hero-fact"
              initial={play ? { opacity: 0, y: 6 } : false}
              animate={{ opacity: 1, y: 0 }}
              transition={{ duration: 0.3, delay: 0.5 + i * 0.08, ease: [0.2, 0, 0, 1] }}
            >
              <Link className="hero-fact-link" to={f.to}>
                <span className="v">
                  {f.status && <Mark status={f.status} label="" />}
                  {f.v}
                </span>
                <span className="l">{tText(f.l)}</span>
              </Link>
            </m.div>
          ))}
        </div>
      </div>
    </section>
  );
}

function Attention() {
  useLocale();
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
      title: t("{name} webhook is failing", { name: e.description || e.url }),
      text: `${tn(e.waiting ?? 0, "{count} delivery waiting.")}${e.disable_at ? t(" Disabled in {when} if it keeps failing.", { when: formatCountdown(e.disable_at) }) : ""}`,
      go: t("Inspect deliveries"),
      to: `/p/${project}/webhooks/${e.id}`,
    });
  }
  const nFailed = failed.data?.pages[0]?.data.length ?? 0;
  if (nFailed > 0) {
    items.push({
      key: "inbound",
      tincture: "gules",
      status: "failed",
      title: tn(nFailed, "{count} inbound message failed"),
      text: t("Raw MIME is stored. Nothing was lost."),
      go: t("Review and reprocess"),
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
      title: t("{name} is not verified", { name: d.name }),
      text: tn(missing, "{count} DNS record is missing."),
      go: t("Check DNS"),
      to: `/p/${project}/domains/${d.id}`,
    });
  }
  if (steps === null) {
    return (
      <section className="section" aria-labelledby="attn-title">
        <div className="section-head">
          <h2 id="attn-title">{t("Set up herald")}</h2>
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
          <h2 id="attn-title">{t("Set up herald")}</h2>
          <span className="meta">{t("{done} of {total} done", { done: formatNumber(doneCount), total: formatNumber(steps.length) })}</span>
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
        <h2 id="attn-title">{t("Needs attention")}</h2>
        <span className="meta">{items.length === 0 ? t("nothing open") : tn(items.length, "{count} open")}</span>
      </div>
      {items.length === 0 ? (
        <p className="text-fg-muted">{t("Every domain is verified, every endpoint answers and every inbound message was processed.")}</p>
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

function percentUsed(used: number | undefined, cap: number | undefined): number {
  return cap && cap > 0 ? Math.min(100, ((used ?? 0) / cap) * 100) : 0;
}

function ChannelSnapshot({ stats, range }: { stats: Schemas["Stats"]; range: Range }) {
  useLocale();
  const project = useProject();
  const mode = useMode();
  const rangeLabel = tText(RANGE_WORDS[range]);
  const tot = stats.totals;
  const stopped = tot.failed + tot.suppressed;
  const rate = (n: number) => (tot.sent > 0 ? n / tot.sent : 0);
  const sms = stats.sms;
  const voice = stats.voice;
  const smsPct = percentUsed(sms?.today_sent, sms?.daily_cap);
  const voicePct = percentUsed(voice?.today_dialed, voice?.daily_cap);
  return (
    <section className="section" aria-labelledby="channels-title" data-testid="channel-snapshot">
      <div className="section-head">
        <h2 id="channels-title">{t("Channels")}</h2>
        <span className="meta">{t("in the last {range}", { range: rangeLabel })}</span>
      </div>
      <div className="channel-grid">
        <Link className="channel-card" to={`/p/${project}/emails${modeSuffix(mode)}`} data-testid="channel-card-email">
          <span className="channel-top">
            <span className="channel-icon"><Send size={15} aria-hidden="true" /></span>
            <span className="channel-name">{t("Email")}</span>
            <ArrowRight size={15} className="channel-arrow" aria-hidden="true" />
          </span>
          <span className="channel-figure">{formatNumber(tot.sent)}</span>
          <span className="figure-l">{t("Sent")}</span>
          {tot.sent > 0 ? (
            <Meter
              label={t("{delivered} delivered, {bounced} bounced, {complained} complained, {stopped} failed or suppressed", { delivered: formatNumber(tot.delivered), bounced: formatNumber(tot.bounced), complained: formatNumber(tot.complained), stopped: formatNumber(stopped) })}
              parts={[
                { key: "d", label: "Delivered", value: tot.delivered, tincture: "argent" },
                { key: "c", label: "Complained", value: tot.complained, tincture: "purpure" },
                { key: "b", label: "Bounced", value: tot.bounced, tincture: "gules" },
                { key: "s", label: t("Stopped"), value: stopped, tincture: "sable" },
              ]}
            />
          ) : (
            <div className="channel-meter" aria-hidden="true"><i style={{ width: "0%" }} /></div>
          )}
          <span className="channel-foot">
            {formatPercent(rate(tot.delivered))}% {t("Delivered")} · {formatPercent(rate(tot.bounced))}% {t("Bounced")}
          </span>
        </Link>

        <Link className="channel-card" to={`/p/${project}/inbound${modeSuffix(mode)}`} data-testid="channel-card-inbound">
          <span className="channel-top">
            <span className="channel-icon"><Inbox size={15} aria-hidden="true" /></span>
            <span className="channel-name">{t("Inbound")}</span>
            <ArrowRight size={15} className="channel-arrow" aria-hidden="true" />
          </span>
          <span className="channel-figure">{formatNumber(stats.received)}</span>
          <span className="figure-l">{t("Received")}</span>
          <span className="channel-foot">{t("in the last {range}", { range: rangeLabel })}</span>
        </Link>

        {sms && (
          <Link className="channel-card" to={`/p/${project}/sms${modeSuffix(mode)}`} data-testid="channel-card-sms">
            <span className="channel-top">
              <span className="channel-icon"><MessageSquareText size={15} aria-hidden="true" /></span>
              <span className="channel-name">{t("SMS")}</span>
              <ArrowRight size={15} className="channel-arrow" aria-hidden="true" />
            </span>
            <span className="channel-figure">
              {formatNumber(sms.today_sent ?? 0)}{sms.daily_cap ? <small> / {formatNumber(sms.daily_cap)}</small> : null}
            </span>
            <span className="figure-l">{t("SMS requests today (UTC)")}</span>
            <div className={`channel-meter${smsPct >= 80 ? " near-cap" : ""}`} aria-hidden="true"><i style={{ width: `${smsPct}%` }} /></div>
            <span className="channel-foot">
              {t("{sent} sent, {segments} est. segments in {range}", { sent: formatNumber(sms.sent ?? 0), segments: formatNumber(sms.segments ?? 0), range: rangeLabel })}
            </span>
          </Link>
        )}

        {voice && (
          <Link className="channel-card" to={`/p/${project}/voice${modeSuffix(mode)}`} data-testid="channel-card-voice">
            <span className="channel-top">
              <span className="channel-icon"><PhoneCall size={15} aria-hidden="true" /></span>
              <span className="channel-name">{t("Voice")}</span>
              <ArrowRight size={15} className="channel-arrow" aria-hidden="true" />
            </span>
            <span className="channel-figure">
              {formatNumber(voice.today_dialed ?? 0)}{voice.daily_cap ? <small> / {formatNumber(voice.daily_cap)}</small> : null}
            </span>
            <span className="figure-l">{t("Calls started today (UTC)")}</span>
            <div className={`channel-meter${voicePct >= 80 ? " near-cap" : ""}`} aria-hidden="true"><i style={{ width: `${voicePct}%` }} /></div>
            <span className="channel-foot">
              {t("{dialed} dialed, {completed} completed in {range}", { dialed: formatNumber(voice.dialed ?? 0), completed: formatNumber(voice.completed ?? 0), range: rangeLabel })}
            </span>
          </Link>
        )}
      </div>
    </section>
  );
}

export function Health({ stats }: { stats: Schemas["Stats"] }) {
  useLocale();
  const tot = stats.totals;
  const stopped = tot.failed + tot.suppressed;
  const rate = (n: number) => (tot.sent > 0 ? n / tot.sent : 0);
  const bounce = rate(tot.bounced) * 100;
  const complaint = rate(tot.complained) * 100;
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
      ? t("at {when}", { when: formatHour(peakBucket.at) })
      : t("on {when}", { when: new Date(peakBucket.at).toLocaleDateString(intlLocale(), { month: "short", day: "numeric" }) })
    : "";
  return (
    <section className="section cols cols-3" aria-label={t("Delivery health")}>
      <div className="card">
        <div className="card-head"><h2>{t("Outcomes")}</h2><span className="meta">{t("{count} with feedback", { count: formatNumber(tot.sent) })}</span></div>
        <div className="figure">{formatPercent(rate(tot.delivered))}<small>%</small></div>
        <div className="figure-l">{t("delivered")}</div>
        <div style={{ margin: "var(--space-6) 0 var(--space-5)" }}>
          <Meter
            label={t("{delivered} delivered, {bounced} bounced, {complained} complained, {stopped} failed or suppressed", { delivered: formatNumber(tot.delivered), bounced: formatNumber(tot.bounced), complained: formatNumber(tot.complained), stopped: formatNumber(stopped) })}
            parts={[
              { key: "d", label: "Delivered", value: tot.delivered, tincture: "argent" },
              { key: "c", label: "Complained", value: tot.complained, tincture: "purpure" },
              { key: "b", label: "Bounced", value: tot.bounced, tincture: "gules" },
              { key: "s", label: t("Stopped"), value: stopped, tincture: "sable" },
            ]}
          />
        </div>
        <div className="legend grid grid-cols-2 gap-x-4 gap-y-2">
          <span><Swatch tincture="argent" />{t("Delivered")} <b>{formatNumber(tot.delivered)}</b></span>
          <span><Swatch tincture="gules" />{t("Bounced")} <b>{formatNumber(tot.bounced)}</b></span>
          <span><Swatch tincture="purpure" />{t("Complained")} <b>{formatNumber(tot.complained)}</b></span>
          <span><Swatch tincture="sable" />{t("Stopped")} <b>{formatNumber(stopped)}</b></span>
        </div>
      </div>
      <div className="card gauge-card">
        <div className="card-head"><h2>{t("Bounce rate")}</h2><span className="meta">{t("alert at {value}%", { value: formatPercent(stats.thresholds.bounce_rate) })}</span></div>
        <Gauge value={bounce} max={bTh * 2} threshold={bTh} label={t("Bounce rate {value}%, alert at {limit}%", { value: formatPercent(rate(tot.bounced)), limit: formatPercent(stats.thresholds.bounce_rate) })}>
          <div className="figure">{formatPercent(rate(tot.bounced))}<small>%</small></div>
        </Gauge>
        {peakBucket && (
          <div className="foot">
            <Mark status={peakBucket.r > bTh ? "warn" : "ok"} label="" />
            {peakBucket.r > bTh ? t("Peaked at {value}% {when}", { value: formatPercent(peakBucket.r / 100), when: peakWhen }) : t("Peak {value}% {when}, under the limit", { value: formatPercent(peakBucket.r / 100), when: peakWhen })}
          </div>
        )}
      </div>
      <div className="card gauge-card">
        <div className="card-head"><h2>{t("Complaint rate")}</h2><span className="meta">{t("alert at {value}%", { value: formatPercent(stats.thresholds.complaint_rate) })}</span></div>
        <Gauge value={complaint} max={cTh * 2} threshold={cTh} label={t("Complaint rate {value}%, alert at {limit}%", { value: formatPercent(rate(tot.complained)), limit: formatPercent(stats.thresholds.complaint_rate) })}>
          <div className="figure">{formatPercent(rate(tot.complained))}<small>%</small></div>
        </Gauge>
        <div className="foot">
          <Mark status={complaint > cTh ? "warn" : "ok"} label="" />
          {complaint > cTh
            ? tn(tot.complained, "{count} complaint, over the limit")
            : tn(tot.complained, "{count} complaint, under the limit")}
        </div>
      </div>
    </section>
  );
}

const formatGroupCell = (g: Schemas["StatsGroup"], field: keyof Schemas["StatsCounts"]) => formatNumber(g.totals[field]);

function GroupsTable({ stats, groupBy, onPick }: { stats: Schemas["Stats"]; groupBy: Exclude<GroupBy, "">; onPick: (key: string) => void }) {
  useLocale();
  const groups = stats.groups ?? [];
  const cols: { label: string; field: keyof Schemas["StatsCounts"] }[] = [
    { label: "Sent", field: "sent" },
    { label: "Delivered", field: "delivered" },
    { label: "Bounced", field: "bounced" },
    { label: "Complained", field: "complained" },
    { label: "Failed", field: "failed" },
    { label: "Suppressed", field: "suppressed" },
  ];
  const cell = formatGroupCell;
  return (
    <section className="card" aria-label={t("Grouped stats")}>
      <div className="card-head">
        <h2>{groupBy === "domain" ? t("By sender domain") : groupBy === "tag" ? t("By tag") : t("By provider")}</h2>
        <span className="meta">{tn(groups.length, "{count} group")}</span>
      </div>
      {groups.length === 0 ? (
        <p className="text-sm text-fg-muted">{t("No groups match the current filters.")}</p>
      ) : (
        <table className="table table-stack" aria-label={t("Stats groups")} data-testid="stats-groups">
          <colgroup>
            <col style={{ width: "26%" }} />
            {cols.map((c) => <col key={c.field} />)}
            <col />
          </colgroup>
          <thead>
            <tr>
              <th scope="col">{groupBy === "domain" ? t("Domain") : groupBy === "tag" ? t("Tag") : t("Provider")}</th>
              {cols.map((c) => <th scope="col" key={c.field} className="num">{tText(c.label)}</th>)}
              <th scope="col" className="num">{t("Received")}</th>
            </tr>
          </thead>
          <tbody>
            {groups.map((g) => (
              <tr key={g.key} data-testid="stats-group-row">
                <td>
                  {groupBy === "provider" ? (
                    <span className="font-medium">{g.key}</span>
                  ) : (
                    <button type="button" className="font-medium hover:underline" onClick={() => onPick(g.key)} title={groupBy === "domain" ? t("Filter by this domain") : t("Filter by this tag")}>
                      {g.key}
                    </button>
                  )}
                </td>
                {cols.map((c) => (
                  <td key={c.field} className="num" {...(c.field === "sent" ? { "data-sm": "end" } : { "data-sm": "hide" })}>
                    {c.field === "sent" && <span className="gl-l">{t("Sent")}</span>}
                    {cell(g, c.field)}
                  </td>
                ))}
                <td className="num"><span className="gl-l">{t("Received")}</span>{formatNumber(g.received)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </section>
  );
}

export default function Overview() {
  useLocale();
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
        title={t("Overview")}
        sub={domain ? t("{project}, {domain}", { project: projectName, domain }) : t("{project}, all domains", { project: projectName })}
        actions={
          <>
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
            <Button onClick={openSendTest} data-testid="send-test-open">
              <Send />
              {t("Send test email")}
            </Button>
          </>
        }
      />
      {stats.isError ? (
        <ErrorState error={stats.error} retry={() => void stats.refetch()} />
      ) : !stats.data ? (
        <Skeleton className="h-[300px] w-full rounded-[20px] bg-bg-hover" />
      ) : (
        <Hero stats={stats.data} range={range} />
      )}
      <div className="filterbar overview-filters">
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
            placeholder={t("Sender domain mail.acme.test")}
            aria-label={t("Sender domain")}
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
            placeholder={t("Tag kind=receipt")}
            aria-label={t("Tag")}
            className="h-full min-w-0 flex-1 bg-transparent outline-none placeholder:text-fg-subtle"
            data-testid="stats-tag"
          />
        </form>
        <Seg
          label={t("Group by")}
          wrap
          value={groupBy}
          onChange={setGroupBy}
          options={[
            { value: "", label: t("No grouping") },
            { value: "domain", label: t("Domain") },
            { value: "tag", label: t("Tag") },
            { value: "provider", label: t("Provider") },
          ]}
        />
      </div>
      <Attention />
      {stats.data && <ChannelSnapshot stats={stats.data} range={range} />}
      {stats.data && stats.data.totals.sent > 0 && (
        <>
          <Health stats={stats.data} />
          <VolumeChart buckets={stats.data.buckets} hourly={range === "24h"} />
        </>
      )}
      <div className="mt-8">
        <LiveOpsPulse />
      </div>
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
