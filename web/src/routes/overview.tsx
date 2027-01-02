import { ArrowRight, Coins, Inbox, MessageSquareText, PhoneCall, Send, SlidersHorizontal } from "lucide-react";
import { m } from "motion/react";
import { useMemo, useState } from "react";
import { Link } from "react-router";

import type { Schemas } from "@/api/client";
import { useApiKeys } from "@/api/queries/api-keys";
import { useMe } from "@/api/queries/auth";
import { useDomains } from "@/api/queries/domains";
import { useInboundList } from "@/api/queries/inbound";
import { useCosts, useStats } from "@/api/queries/stats";
import { useWebhookEndpoints } from "@/api/queries/webhooks";
import { CountUp } from "@/components/brand/count-up";
import { CapCells, Gauge } from "@/components/brand/devices";
import { DotField } from "@/components/brand/dot-field";
import { GroupsTable } from "@/components/brand/groups-table";
import { Mark } from "@/components/brand/marks";
import { Terrain } from "@/components/brand/terrain";
import { bucketLabel, exceptionLayers, peakIndex } from "@/components/brand/volume-chart";
import { ErrorState, PageHead, Seg } from "@/components/common";
import { LiveOpsPulse } from "@/components/live-ops-pulse";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { computeSpendSummary, formatUsd, loadCostPreferences } from "@/lib/cost";
import { formatCountdown, formatHour, formatNumber, formatPercent } from "@/lib/format";
import { intlLocale, t, tn, tText, useLocale } from "@/lib/i18n";
import { setupSteps } from "@/lib/setup-checklist";
import { useFirstTime } from "@/lib/motion";
import { LIVE } from "@/api/queries/shared";
import { modeSuffix, useMode } from "@/lib/mode";
import { useUIPrefs } from "@/lib/theme";
import { useProject } from "@/lib/project";
import { statusOf } from "@/lib/status";
import { useShell } from "@/shell/shell-context";

type Range = Schemas["StatsRange"];
const RANGE_WORDS: Record<Range, string> = { "24h": "24 hours", "7d": "7 days", "30d": "30 days", "90d": "90 days" };
type GroupBy = "" | "domain" | "tag" | "provider";

function Hero({ stats, range, includeSms }: { stats: Schemas["Stats"]; range: Range; includeSms: boolean }) {
  useLocale();
  const project = useProject();
  const mode = useMode();
  const play = useFirstTime("proclamation");
  const [hover, setHover] = useState<number | null>(null);
  const hourly = range === "24h";
  const tot = stats.totals;
  const sms = includeSms ? stats.sms : undefined;
  const smsSent = sms?.sent ?? 0;
  const totalSent = tot.sent + smsSent;
  const rate = (n: number) => (tot.sent > 0 ? n / tot.sent : 0);
  const values = useMemo(() => stats.buckets.map((b) => b.sent), [stats.buckets]);
  const below = useMemo(() => exceptionLayers(stats.buckets, 7), [stats.buckets]);
  const peakI = peakIndex(stats.buckets);
  const shownI = hover ?? peakI;
  const shown = stats.buckets[shownI];
  const every = hourly ? 3 : stats.buckets.length > 10 ? 5 : 1;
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
    ...(sms ? [{ status: "", v: formatNumber(smsSent), l: "SMS", to: `/p/${project}/sms${modeSuffix(mode)}` }] : []),
  ];
  return (
    <section className="hero on-ink" aria-label={t("Last {range}", { range: tText(RANGE_WORDS[range]) })} data-testid="hero">
      <div className="hero-copy">
        <div className="row-3">
          <span className="k">{t("Sent in the last {range}", { range: tText(RANGE_WORDS[range]) })}</span>
          <span className="live">{t("Live")}</span>
        </div>
        <div className="big" data-testid="hero-figure">
          <CountUp value={totalSent} play={play} />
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
      {tot.sent > 0 && shown && (
        <div className="hero-land" data-testid="volume">
          <div className="hero-read" data-live={hover !== null || undefined} style={{ left: `clamp(0px, calc(${((shownI + 0.5) / stats.buckets.length) * 100}% - 75px), calc(100% - 150px))` }} aria-hidden="true">
            <b>{formatNumber(shown.sent)}</b>
            <span>{hover === null ? t("peak") : t("Sent")} · {bucketLabel(shown, hourly)}</span>
          </div>
          <div className="land" role="img" aria-label={t("Emails sent per {unit}, peak {peak} at {when}", { unit: hourly ? t("hour") : t("day"), peak: formatNumber(stats.buckets[peakI]?.sent ?? 0), when: bucketLabel(stats.buckets[peakI] ?? shown, hourly) })}>
            <Terrain values={values} max={Math.max(1, ...values) * 1.04} below={below} live active={hover} onActive={setHover} />
          </div>
          <div className="land-x" aria-hidden="true">
            {stats.buckets.map((b, i) => <span key={b.start} data-at={hover === i || undefined} className={i % (every * 2) === 0 ? undefined : "max-sm:invisible"}>{i % every === 0 ? bucketLabel(b, hourly) : ""}</span>)}
          </div>
        </div>
      )}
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
  const domainList = domains.data?.data ?? [];
  for (const d of domainList) {
    if (d.status === "verified") continue;
    const missing = Math.max(0, d.records_required - d.records_found);
    const domainRole = tText(d.sending && d.receiving ? "sending and receiving" : d.receiving ? "receiving" : d.sending ? "sending" : "paused");
    const isApex = d.name.split(".").length === 2;
    const verifiedSub = isApex ? domainList.find((x) => x.status === "verified" && x.name.endsWith(`.${d.name}`)) : undefined;
    const detail = verifiedSub
      ? t("Subdomain {sub} is already verified; review or remove if unused.", { sub: verifiedSub.name })
      : missing === 0
        ? t("Pending DNS check ({role}).", { role: domainRole })
        : `${tn(missing, "{count} DNS record is missing.")} (${domainRole})`;
    items.push({
      key: d.id,
      tincture: "argent",
      status: "pending",
      title: t("{name} is not verified", { name: d.name }),
      text: detail,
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

function ChannelSnapshot({ stats, range }: { stats: Schemas["Stats"]; range: Range }) {
  useLocale();
  const project = useProject();
  const mode = useMode();
  const rangeLabel = tText(RANGE_WORDS[range]);
  const tot = stats.totals;
  const values = useMemo(() => stats.buckets.map((b) => b.sent), [stats.buckets]);
  const rate = (n: number) => (tot.sent > 0 ? n / tot.sent : 0);
  const inbox = useInboundList().data?.pages[0]?.data ?? [];
  const sms = stats.sms;
  const voice = stats.voice;
  return (
    <section className="section" aria-labelledby="channels-title" data-testid="channel-snapshot">
      <div className="section-head">
        <h2 id="channels-title">{t("Channels")}</h2>
        <span className="meta">{t("in the last {range}", { range: rangeLabel })}</span>
      </div>
      <div className="channel-grid">
        <Link className="channel-card t-azure" to={`/p/${project}/emails${modeSuffix(mode)}`} data-testid="channel-card-email" data-wide>
          <span className="channel-top">
            <span className="channel-icon"><Send size={15} aria-hidden="true" /></span>
            <span className="channel-name">{t("Email")}</span>
            <ArrowRight size={15} className="channel-arrow" aria-hidden="true" />
          </span>
          <span className="channel-figure">{formatNumber(tot.sent)}</span>
          <span className="figure-l">{t("Sent")}</span>
          <span className="channel-land t-azure"><Terrain values={values} max={Math.max(1, ...values)} cell={4} /></span>
          <span className="channel-foot">
            {formatPercent(rate(tot.delivered))}% {t("Delivered")} · {formatPercent(rate(tot.bounced))}% {t("Bounced")}
          </span>
        </Link>

        <Link className="channel-card t-azure" to={`/p/${project}/inbound${modeSuffix(mode)}`} data-testid="channel-card-inbound">
          <span className="channel-top">
            <span className="channel-icon"><Inbox size={15} aria-hidden="true" /></span>
            <span className="channel-name">{t("Inbound")}</span>
            <ArrowRight size={15} className="channel-arrow" aria-hidden="true" />
          </span>
          <span className="channel-figure">{formatNumber(stats.received)}</span>
          <span className="figure-l">{t("Received")}</span>
          {inbox.length > 0 && (
            <span className="capcells" aria-hidden="true">
              {inbox.slice(0, 36).toReversed().map((x) => <i key={x.id} data-on className={`t-${statusOf(x.status).tincture}`} />)}
            </span>
          )}
          <span className="channel-foot">{t("in the last {range}", { range: rangeLabel })}</span>
        </Link>

        {sms && (
          <Link className="channel-card t-vert" to={`/p/${project}/sms${modeSuffix(mode)}`} data-testid="channel-card-sms">
            <span className="channel-top">
              <span className="channel-icon"><MessageSquareText size={15} aria-hidden="true" /></span>
              <span className="channel-name">{t("SMS")}</span>
              <ArrowRight size={15} className="channel-arrow" aria-hidden="true" />
            </span>
            <span className="channel-figure">
              {formatNumber(sms.today_sent ?? 0)}{sms.daily_cap ? <small> / {formatNumber(sms.daily_cap)}</small> : null}
            </span>
            <span className="figure-l">{t("SMS requests today (UTC)")}</span>
            {sms.daily_cap ? <CapCells used={sms.today_sent ?? 0} cap={sms.daily_cap} /> : null}
            <span className="channel-foot">
              {t("{sent} sent, {segments} est. segments in {range}", { sent: formatNumber(sms.sent ?? 0), segments: formatNumber(sms.segments ?? 0), range: rangeLabel })}
            </span>
          </Link>
        )}

        {voice && (
          <Link className="channel-card t-vert" to={`/p/${project}/voice${modeSuffix(mode)}`} data-testid="channel-card-voice">
            <span className="channel-top">
              <span className="channel-icon"><PhoneCall size={15} aria-hidden="true" /></span>
              <span className="channel-name">{t("Voice")}</span>
              <ArrowRight size={15} className="channel-arrow" aria-hidden="true" />
            </span>
            <span className="channel-figure">
              {formatNumber(voice.today_dialed ?? 0)}{voice.daily_cap ? <small> / {formatNumber(voice.daily_cap)}</small> : null}
            </span>
            <span className="figure-l">{t("Calls started today (UTC)")}</span>
            {voice.daily_cap ? <CapCells used={voice.today_dialed ?? 0} cap={voice.daily_cap} /> : null}
            <span className="channel-foot">
              {t("{dialed} dialed, {completed} completed in {range}", { dialed: formatNumber(voice.dialed ?? 0), completed: formatNumber(voice.completed ?? 0), range: rangeLabel })}
            </span>
          </Link>
        )}
      </div>
    </section>
  );
}

function SpendSnapshot({ range }: { range: Range }) {
  useLocale();
  const project = useProject();
  const costs = useCosts(range);
  const providerStats = useStats(range, { groupBy: "provider" });
  const prefs = useMemo(() => loadCostPreferences(), []);
  if (costs.isError || providerStats.isError || !costs.data || !providerStats.data) return null;
  const emailGroups = (providerStats.data.groups ?? []).map((g) => ({ key: g.key, sent: g.totals.sent }));
  const smsGroups = costs.data.sms.groups.map((g) => ({ key: g.key, messages: g.messages }));
  const summary = computeSpendSummary({
    range,
    emailGroups,
    smsGroups,
    manualMonthly: costs.data.manual_monthly_total,
    emailRates: prefs.rates,
    smsRates: prefs.smsRates,
    benchmarkRate: prefs.benchmark,
  });
  const rangeLabel = tText(RANGE_WORDS[range]);
  const pct = Math.round(Math.abs(summary.savingsPct));
  return (
    <section className="section card" aria-labelledby="overview-spend-title" data-testid="overview-spend-snapshot">
      <div className="card-head">
        <h2 id="overview-spend-title" className="inline-flex items-center gap-2">
          <Coins size={16} aria-hidden="true" />
          {t("Estimated spend")}
        </h2>
        <Link className="link inline-flex min-h-6 items-center gap-1 text-sm" to={`/p/${project}/costs`}>
          {t("Open costs")} <ArrowRight size={14} aria-hidden="true" />
        </Link>
      </div>
      <div className="cols cols-3 mt-4 gap-4">
        <div className="gate">
          <div className="gate-k">{t("Period spend")}</div>
          <div className="figure">{formatUsd(summary.providerCost)}</div>
          <div className="figure-l">
            {t("email {email} - SMS {sms} in {range}", {
              email: formatUsd(summary.emailCost),
              sms: formatUsd(summary.smsCost),
              range: rangeLabel,
            })}
          </div>
        </div>
        <div className="gate">
          <div className="gate-k">{t("Projected 30-day total")}</div>
          <div className="figure">{formatUsd(summary.projectedMonthlyTotal)}</div>
          <div className="figure-l">
            {t("{provider} providers + {manual} recurring", {
              provider: formatUsd(summary.monthlyProviderCost),
              manual: formatUsd(summary.manualMonthly),
            })}
          </div>
        </div>
        <div className="gate">
          <div className="gate-k">{t("Versus hosted benchmark")}</div>
          <div className="figure">{formatUsd(Math.abs(summary.savingsUsd))}</div>
          <div className="figure-l">
            {summary.benchmarkCost <= 0
              ? t("Enter email volume or a benchmark rate on Costs.")
              : summary.savingsUsd >= 0
                ? t("{pct}% saved vs {benchmark}", { pct: formatNumber(pct), benchmark: formatUsd(summary.benchmarkCost) })
                : t("{pct}% above {benchmark}", { pct: formatNumber(pct), benchmark: formatUsd(summary.benchmarkCost) })}
          </div>
        </div>
      </div>
    </section>
  );
}

export function Health({ stats }: { stats: Schemas["Stats"] }) {
  useLocale();
  const project = useProject();
  const mode = useMode();
  const link = (status: string) => `/p/${project}/emails?status=${status}${mode === "test" ? "&mode=test" : ""}`;
  const tot = stats.totals;
  const stopped = tot.failed + tot.suppressed;
  const rate = (n: number) => (tot.sent > 0 ? n / tot.sent : 0);
  const bounce = rate(tot.bounced) * 100;
  const complaint = rate(tot.complained) * 100;
  const bTh = stats.thresholds.bounce_rate * 100;
  const cTh = stats.thresholds.complaint_rate * 100;
  const minSample = stats.thresholds.min_sample_size ?? 50;
  const lowSample = tot.sent < minSample;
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
    <section className="section bento" aria-label={t("Delivery health")}>
      <div className="card">
        <div className="card-head"><h2>{t("Outcomes")}</h2><span className="meta">{t("{value}% delivered", { value: formatPercent(rate(tot.delivered)) })}</span></div>
        <DotField
          label={tot.opened > 0 || tot.clicked > 0
            ? t("{delivered} delivered, {bounced} bounced, {complained} complained, {stopped} failed or suppressed, {opened} opened, {clicked} clicked", { delivered: formatNumber(tot.delivered), bounced: formatNumber(tot.bounced), complained: formatNumber(tot.complained), stopped: formatNumber(stopped), opened: formatNumber(tot.opened), clicked: formatNumber(tot.clicked) })
            : t("{delivered} delivered, {bounced} bounced, {complained} complained, {stopped} failed or suppressed", { delivered: formatNumber(tot.delivered), bounced: formatNumber(tot.bounced), complained: formatNumber(tot.complained), stopped: formatNumber(stopped) })}
          parts={[
            { key: "delivered", label: t("Delivered"), value: tot.delivered, tincture: "vert", to: link("delivered") },
            { key: "bounced", label: t("Bounced"), value: tot.bounced, tincture: "gules", to: link("bounced") },
            { key: "complained", label: t("Complained"), value: tot.complained, tincture: "purpure", to: link("complained") },
            { key: "stopped", label: t("Stopped"), value: stopped, tincture: "sable", to: link("suppressed") },
            ...(tot.opened > 0 ? [{ key: "opened", label: t("Opened"), value: tot.opened, tincture: "azure" as const }] : []),
            ...(tot.clicked > 0 ? [{ key: "clicked", label: t("Clicked"), value: tot.clicked, tincture: "or" as const }] : []),
          ]}
        />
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
          <Mark status={lowSample ? "pending" : complaint > cTh ? "warn" : "ok"} label="" />
          {lowSample
            ? t("Waiting for {min} live sends before alerting ({sent} sent)", { min: formatNumber(minSample), sent: formatNumber(tot.sent) })
            : complaint > cTh
              ? tn(tot.complained, "{count} complaint, over the limit")
              : tn(tot.complained, "{count} complaint, under the limit")}
        </div>
      </div>
    </section>
  );
}

const DEFAULT_OVERVIEW_SECTIONS = ["hero", "filters", "attention", "channels", "spend", "health", "ops"] as const;
type OverviewSection = (typeof DEFAULT_OVERVIEW_SECTIONS)[number];
const SECTION_LABELS: Record<OverviewSection, string> = {
  hero: "Volume hero",
  filters: "Filters & grouping",
  attention: "Attention",
  channels: "Channels snapshot",
  spend: "Spend snapshot",
  health: "Bounce & complaint gauges",
  ops: "Ops status bar",
};

const OVERVIEW_SECTION_SET = new Set<string>(DEFAULT_OVERVIEW_SECTIONS);
function parseOverviewSections(raw: string[] | undefined): OverviewSection[] {
  if (!raw || raw.length === 0) return [...DEFAULT_OVERVIEW_SECTIONS];
  const valid = raw.filter((s): s is OverviewSection => OVERVIEW_SECTION_SET.has(s));
  return valid.length > 0 ? valid : [...DEFAULT_OVERVIEW_SECTIONS];
}

export default function Overview() {
  useLocale();
  const project = useProject();
  const mode = useMode();
  const { openSendTest, streamStatus } = useShell();
  const { prefs, update: updatePrefs } = useUIPrefs();
  const [range, setRange] = useState<Range>(() => prefs.default_range ?? "24h");
  const [domain, setDomain] = useState("");
  const [domainDraft, setDomainDraft] = useState("");
  const [tag, setTag] = useState("");
  const [tagDraft, setTagDraft] = useState("");
  const [groupBy, setGroupBy] = useState<GroupBy>("");
  const [customizing, setCustomizing] = useState(false);
  const sections = parseOverviewSections(prefs.overview_sections);
  const stats = useStats(
    range,
    { mode, domain: domain || undefined, tag: tag || undefined, groupBy: groupBy || undefined },
    streamStatus === "live" ? false : LIVE,
  );
  const me = useMe();
  const projectName = me.data?.projects.find((p) => p.slug === project)?.name ?? project;

  const toggleSection = (sec: OverviewSection) => {
    const next = sections.includes(sec) ? sections.filter((s) => s !== sec) : [...sections, sec];
    if (next.length === 0) return;
    updatePrefs({ overview_sections: next });
  };
  const moveSection = (sec: OverviewSection, dir: -1 | 1) => {
    const idx = sections.indexOf(sec);
    const target = idx + dir;
    if (idx < 0 || target < 0 || target >= sections.length) return;
    const next = [...sections];
    const tmp = next[idx];
    const swap = next[target];
    if (!tmp || !swap) return;
    next[idx] = swap;
    next[target] = tmp;
    updatePrefs({ overview_sections: next });
  };

  const renderSection = (sec: OverviewSection) => {
    switch (sec) {
      case "hero":
        return stats.isError ? (
          <ErrorState key={sec} error={stats.error} retry={() => void stats.refetch()} />
        ) : !stats.data ? (
          <Skeleton key={sec} className="h-[300px] w-full rounded-[20px] bg-bg-hover" />
        ) : (
          <Hero key={sec} stats={stats.data} range={range} includeSms={!domain && !tag} />
        );
      case "filters":
        return (
          <div key={sec}>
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
            {stats.data && groupBy !== "" && (
              <GroupsTable
                stats={stats.data}
                kind={groupBy}
                title={groupBy === "domain" ? t("By sender domain") : groupBy === "tag" ? t("By tag") : t("By provider")}
                column={groupBy === "domain" ? t("Domain") : groupBy === "tag" ? t("Tag") : t("Provider")}
                testId="stats-groups"
                rowTestId="stats-group-row"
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
          </div>
        );
      case "attention":
        return <Attention key={sec} />;
      case "channels":
        return stats.data ? <ChannelSnapshot key={sec} stats={stats.data} range={range} /> : null;
      case "spend":
        return <SpendSnapshot key={sec} range={range} />;
      case "health":
        return stats.data && stats.data.totals.sent > 0 ? <Health key={sec} stats={stats.data} /> : null;
      case "ops":
        return <div key={sec} className="mt-6"><LiveOpsPulse /></div>;
    }
  };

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
                { value: "90d", label: "90 d" },
              ]}
            />
            <Button variant="secondary" onClick={() => setCustomizing((v) => !v)} data-testid="overview-customize">
              <SlidersHorizontal size={15} />
              {t("Customize")}
            </Button>
            <Button onClick={openSendTest} data-testid="send-test-open">
              <Send />
              {t("Send test email")}
            </Button>
          </>
        }
      />
      {customizing && (
        <section className="card mb-4 grid gap-2 p-4 text-sm" data-testid="overview-customize-panel">
          <div className="flex items-center justify-between gap-2">
            <span className="font-medium">{t("Customize overview sections")}</span>
            <button type="button" className="text-xs text-fg-subtle underline" onClick={() => updatePrefs({ overview_sections: [...DEFAULT_OVERVIEW_SECTIONS] })}>
              {t("Reset")}
            </button>
          </div>
          <div className="grid gap-1.5 sm:grid-cols-2">
            {DEFAULT_OVERVIEW_SECTIONS.map((sec) => {
              const idx = sections.indexOf(sec);
              const visible = idx >= 0;
              return (
                <div key={sec} className="flex items-center justify-between gap-2 rounded-md border border-border px-3 py-1.5">
                  <button type="button" className="text-left font-medium" onClick={() => toggleSection(sec)}>
                    {visible ? t("Hide") : t("Show")} · {tText(SECTION_LABELS[sec])}
                  </button>
                  {visible && (
                    <div className="flex shrink-0 gap-1 text-xs">
                      <button type="button" disabled={idx === 0} className="px-1 disabled:opacity-40" onClick={() => moveSection(sec, -1)} aria-label={t("Move up")}>
                        ↑
                      </button>
                      <button type="button" disabled={idx === sections.length - 1} className="px-1 disabled:opacity-40" onClick={() => moveSection(sec, 1)} aria-label={t("Move down")}>
                        ↓
                      </button>
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        </section>
      )}
      {sections.map(renderSection)}
    </>
  );
}
