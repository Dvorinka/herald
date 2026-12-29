import { useQueryClient } from "@tanstack/react-query";
import { Coins, Pencil, Plus, Trash2 } from "lucide-react";
import { useEffect, useMemo, useState, type FormEvent } from "react";
import { Link } from "react-router";

import { ApiError, api, scoped, unwrap, type Schemas } from "@/api/client";
import { useCosts, useStats } from "@/api/queries/stats";
import { CapCells } from "@/components/brand/devices";
import { CurlButton, Empty, ErrorState, Loading, PageHead, Seg } from "@/components/common";
import { Picker } from "@/components/pickers";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  DEFAULT_BENCHMARK_RATE,
  DEFAULT_PROVIDER_RATES,
  DEFAULT_SMS_RATES,
  INVICO_EMAIL_RATE_PER_THOUSAND,
  INVICO_MAIL_VOLUMES,
  INVICO_SMS_RATE_PER_MESSAGE,
  INVICO_SMS_VOLUMES,
  defaultRateFor,
  defaultSmsRateFor,
  estimateCost,
  estimateSmsCost,
  formatUsd,
  parseRatePerThousand,
  providerShare,
} from "@/lib/cost";
import { formatNumber } from "@/lib/format";
import { t, tText, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";

type Range = Schemas["StatsRange"];
type CostEntry = Schemas["CostEntry"];
const RANGE_WORDS: Record<Range, string> = { "24h": "24 hours", "7d": "7 days", "30d": "30 days" };
const RATES_KEY = "herald.costRates";
const SMS_RATES_KEY = "herald.costSmsRates";
const BENCH_KEY = "herald.costBenchmark";

interface RateBook {
  [provider: string]: string;
}

function readRateBook(key: string, defaults: Record<string, string>): RateBook {
  try {
    const raw = localStorage.getItem(key);
    if (raw) {
      const parsed: unknown = JSON.parse(raw);
      if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
        const entries: [string, string][] = [];
        for (const [k, value] of Object.entries(parsed)) if (typeof value === "string") entries.push([k, value]);
        return Object.fromEntries(entries);
      }
    }
  } catch {
    // storage blocked or invalid: fall back to the example rates
  }
  return { ...defaults };
}

function loadBenchmark(): string {
  try {
    return localStorage.getItem(BENCH_KEY) ?? DEFAULT_BENCHMARK_RATE;
  } catch {
    return DEFAULT_BENCHMARK_RATE;
  }
}

function bucketLabel(isoStart: string, range: Range): string {
  const d = new Date(isoStart);
  if (range === "24h") return `${String(d.getUTCHours()).padStart(2, "0")}:00`;
  return `${d.getUTCDate()}. ${d.getUTCMonth() + 1}.`;
}

const CATEGORIES = ["hosting", "provider", "software", "domain", "other"] as const;
type CostCategory = (typeof CATEGORIES)[number];

export default function Costs() {
  useLocale();
  const project = useProject();
  const qc = useQueryClient();
  const [range, setRange] = useState<Range>("30d");
  const stats = useStats(range, { groupBy: "provider" });
  const costs = useCosts(range);
  const [rates, setRates] = useState<RateBook>(() => readRateBook(RATES_KEY, DEFAULT_PROVIDER_RATES));
  const [smsRates, setSmsRates] = useState<RateBook>(() => readRateBook(SMS_RATES_KEY, DEFAULT_SMS_RATES));
  const [benchmark, setBenchmark] = useState(loadBenchmark);
  const [chartMetric, setChartMetric] = useState<"cost" | "volume">("cost");
  const [entryLabel, setEntryLabel] = useState("");
  const [entryCategory, setEntryCategory] = useState<CostCategory>("hosting");
  const [entryAmount, setEntryAmount] = useState("");
  const [editingId, setEditingId] = useState("");
  const [entryErr, setEntryErr] = useState("");
  const [entryBusy, setEntryBusy] = useState(false);

  useEffect(() => {
    try {
      localStorage.setItem(RATES_KEY, JSON.stringify(rates));
    } catch {
      // storage blocked: the estimate still follows this page's inputs
    }
  }, [rates]);
  useEffect(() => {
    try {
      localStorage.setItem(SMS_RATES_KEY, JSON.stringify(smsRates));
    } catch {
      // storage blocked
    }
  }, [smsRates]);
  useEffect(() => {
    try {
      localStorage.setItem(BENCH_KEY, benchmark);
    } catch {
      // storage blocked
    }
  }, [benchmark]);

  const emailGroups = stats.data?.groups ?? [];
  const emailRows = emailGroups.map((g) => {
    const input = rates[g.key] ?? defaultRateFor(g.key);
    const rate = parseRatePerThousand(input);
    const messages = g.totals.sent;
    return { key: g.key, messages, delivered: g.totals.delivered, input, valid: rate !== null, cost: rate === null ? 0 : estimateCost(messages, rate) };
  });
  const totalMessages = emailRows.reduce((sum, r) => sum + r.messages, 0);
  const emailInvalid = emailRows.filter((r) => !r.valid);
  const emailCost = emailRows.reduce((sum, r) => sum + r.cost, 0);

  const smsGroups = costs.data?.sms.groups ?? [];
  const smsRows = smsGroups.map((g) => {
    const input = smsRates[g.key] ?? defaultSmsRateFor(g.key);
    const rate = parseRatePerThousand(input);
    const messages = g.messages;
    return { key: g.key, messages, delivered: g.delivered, input, valid: rate !== null, cost: rate === null ? 0 : estimateSmsCost(messages, rate) };
  });
  const totalSms = smsRows.reduce((sum, r) => sum + r.messages, 0);
  const smsInvalid = smsRows.filter((r) => !r.valid);
  const smsCost = smsRows.reduce((sum, r) => sum + r.cost, 0);

  const sms = stats.data?.sms;
  const voice = stats.data?.voice;
  const limits = stats.data?.limits;
  const manualEntries = costs.data?.manual_entries ?? [];
  const manualMonthly = costs.data?.manual_monthly_total ?? 0;
  const providerCost = emailCost + smsCost;
  const rangeDays = range === "24h" ? 1 : range === "7d" ? 7 : 30;
  const monthlyProvider = rangeDays === 30 ? providerCost : (providerCost * 30) / rangeDays;
  const combinedMonthly = manualMonthly + monthlyProvider;

  const rangeLabel = tText(RANGE_WORDS[range]);
  const benchmarkRate = parseRatePerThousand(benchmark);
  const benchmarkCost = benchmarkRate === null ? 0 : estimateCost(totalMessages, benchmarkRate);
  const difference = benchmarkCost - emailCost;

  const avgEmailPerMessage = totalMessages > 0 ? emailCost / totalMessages : 0;
  const avgSmsPerMessage = totalSms > 0 ? smsCost / totalSms : 0;
  const manualPerBucket = manualMonthly / 30 / (range === "24h" ? 24 : 1);
  const buckets = costs.data?.buckets ?? [];
  const chartPoints = buckets.map((b) => {
    const volume = b.email_sent + b.sms_messages;
    const cost = b.email_sent * avgEmailPerMessage + b.sms_messages * avgSmsPerMessage + manualPerBucket;
    return { start: b.start, volume, cost };
  });
  const chartMax = Math.max(1e-9, ...chartPoints.map((p) => (chartMetric === "cost" ? p.cost : p.volume)));

  const refreshCosts = () => qc.invalidateQueries({ queryKey: [project, "costs"] });

  const resetEntryForm = () => {
    setEntryLabel("");
    setEntryCategory("hosting");
    setEntryAmount("");
    setEditingId("");
    setEntryErr("");
  };

  const saveEntry = async (e: FormEvent) => {
    e.preventDefault();
    setEntryErr("");
    const label = entryLabel.trim();
    const amount = parseRatePerThousand(entryAmount);
    if (!label) {
      setEntryErr(t("Enter a label for the cost."));
      return;
    }
    if (amount === null || amount < 0 || amount > 1_000_000) {
      setEntryErr(t("Enter a non-negative amount in USD."));
      return;
    }
    setEntryBusy(true);
    try {
      const body = { label, category: entryCategory, amount_usd: amount } satisfies Schemas["CostEntryRequest"];
      if (editingId) {
        await unwrap(api.PATCH("/v1/costs/entries/{id}", { params: { header: scoped(project), path: { id: editingId } }, body }));
      } else {
        await unwrap(api.POST("/v1/costs/entries", { params: { header: scoped(project) }, body }));
      }
      await refreshCosts();
      resetEntryForm();
    } catch (err) {
      setEntryErr(err instanceof ApiError ? err.message : t("The cost entry could not be saved."));
    } finally {
      setEntryBusy(false);
    }
  };

  const editEntry = (entry: CostEntry) => {
    setEditingId(entry.id);
    setEntryLabel(entry.label);
    setEntryCategory(CATEGORIES.find((c) => c === entry.category) ?? "other");
    setEntryAmount(String(entry.amount_usd));
    setEntryErr("");
  };

  const removeEntry = async (id: string) => {
    setEntryErr("");
    setEntryBusy(true);
    try {
      await unwrap(api.DELETE("/v1/costs/entries/{id}", { params: { header: scoped(project), path: { id } } }));
      await refreshCosts();
      if (editingId === id) resetEntryForm();
    } catch (err) {
      setEntryErr(err instanceof ApiError ? err.message : t("The cost entry could not be deleted."));
    } finally {
      setEntryBusy(false);
    }
  };

  const invicoMail = useMemo(
    () => INVICO_MAIL_VOLUMES.map((volume) => ({ volume, cost: estimateCost(volume, INVICO_EMAIL_RATE_PER_THOUSAND) })),
    [],
  );
  const invicoSms = useMemo(
    () => INVICO_SMS_VOLUMES.map((volume) => ({ volume, cost: estimateSmsCost(volume, INVICO_SMS_RATE_PER_MESSAGE) })),
    [],
  );

  const loading = stats.isLoading || costs.isLoading || !stats.data || !costs.data;
  const failed = stats.isError || costs.isError;

  return (
    <>
      <PageHead
        title={t("Costs")}
        sub={t("Automatic provider usage from email and SMS, manual monthly costs, charts, and editable rates. herald itself has no per-message bill.")}
        actions={
          <>
            <CurlButton path={`/v1/costs?range=${range}`} />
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
          </>
        }
      />
      {failed ? (
        <ErrorState error={stats.error ?? costs.error} retry={() => { void stats.refetch(); void costs.refetch(); }} />
      ) : loading ? (
        <Loading rows={4} />
      ) : (
        <>
          <section className="section cols cols-3" aria-label={t("Cost summary")} data-testid="costs-totals">
            <div className="card">
              <div className="card-head"><h2>{t("Provider messages")}</h2><span className="meta">{RANGE_WORDS[range]}</span></div>
              <div className="figure"><Coins size={20} aria-hidden="true" />{formatNumber(totalMessages + totalSms)}</div>
              <div className="figure-l">{t("{email} email · {sms} SMS handed to providers", { email: formatNumber(totalMessages), sms: formatNumber(totalSms) })}</div>
            </div>
            <div className="card" data-testid="costs-provider-total">
              <div className="card-head"><h2>{t("Estimated provider cost")}</h2><span className="meta">{t("USD")}</span></div>
              <div className="figure">{formatUsd(providerCost)}</div>
              <div className="figure-l">{t("email {email} · SMS {sms} at the rates you entered", { email: formatUsd(emailCost), sms: formatUsd(smsCost) })}</div>
            </div>
            <div className="card" data-testid="costs-benchmark-total">
              <div className="card-head"><h2>{t("Versus a hosted benchmark")}</h2><span className="meta">$ / 1,000</span></div>
              <div className="figure">{formatUsd(Math.abs(difference))}</div>
              <div className="figure-l">
                {difference >= 0
                  ? t("kept compared with {benchmark} at the benchmark rate", { benchmark: formatUsd(benchmarkCost) })
                  : t("{benchmark} more than the benchmark rate", { benchmark: formatUsd(-difference) })}
              </div>
            </div>
          </section>

          {(sms || voice || limits) && (
            <section className="section card" aria-labelledby="costs-guardrails-title" data-testid="costs-guardrails">
              <div className="card-head">
                <h2 id="costs-guardrails-title">{t("Multi-channel usage and spending guardrails")}</h2>
                <span className="meta">{t("live instance limits")}</span>
              </div>
              <div className={limits?.project_monthly_limit != null ? "cols cols-4 mt-4 gap-4" : "cols cols-3 mt-4 gap-4"}>
                {sms && (
                  <div className="gate">
                    <div className="gate-k">{t("SMS requests today (UTC)")}</div>
                    <div className="figure">
                      {formatNumber(sms.today_sent ?? 0)}{sms.daily_cap ? <small> / {formatNumber(sms.daily_cap)}</small> : null}
                    </div>
                    {sms.daily_cap ? <CapCells used={sms.today_sent ?? 0} cap={sms.daily_cap} /> : null}
                    <div className="figure-l">
                      {t("{sent} sent, {segments} est. segments in {range}", {
                        sent: formatNumber(sms.sent ?? 0),
                        segments: formatNumber(sms.segments ?? 0),
                        range: rangeLabel,
                      })}
                    </div>
                  </div>
                )}
                {voice && (
                  <div className="gate">
                    <div className="gate-k">{t("Calls started today (UTC)")}</div>
                    <div className="figure">
                      {formatNumber(voice.today_dialed ?? 0)}{voice.daily_cap ? <small> / {formatNumber(voice.daily_cap)}</small> : null}
                    </div>
                    {voice.daily_cap ? <CapCells used={voice.today_dialed ?? 0} cap={voice.daily_cap} /> : null}
                    <div className="figure-l">
                      {t("{dialed} dialed, {completed} completed in {range}", {
                        dialed: formatNumber(voice.dialed ?? 0),
                        completed: formatNumber(voice.completed ?? 0),
                        range: rangeLabel,
                      })}
                    </div>
                  </div>
                )}
                {limits && (
                  <div className="gate">
                    <div className="gate-k">{t("Organization monthly quota")}</div>
                    <div className="figure">
                      {limits.org_monthly_limit != null
                        ? `${formatNumber(limits.org_monthly_used ?? 0)} / ${formatNumber(limits.org_monthly_limit)}`
                        : t("Unlimited")}
                    </div>
                    {limits.org_monthly_limit != null && <CapCells used={limits.org_monthly_used ?? 0} cap={limits.org_monthly_limit} />}
                    <div className="figure-l">
                      {(limits.allowed_destination_prefixes?.length ?? 0) > 0
                        ? t("Allowed E.164 prefixes: {prefixes}", { prefixes: limits.allowed_destination_prefixes?.join(", ") ?? "" })
                        : t("All valid E.164 destinations allowed")}
                    </div>
                  </div>
                )}
                {limits && limits.project_monthly_limit != null && (
                  <div className="gate" data-testid="costs-project-limit">
                    <div className="gate-k">{t("Project monthly limit")}</div>
                    <div className="figure">
                      {formatNumber(limits.project_monthly_used ?? 0)} / {formatNumber(limits.project_monthly_limit)}
                    </div>
                    <CapCells used={limits.project_monthly_used ?? 0} cap={limits.project_monthly_limit} />
                    <div className="figure-l">{t("Live emails created this UTC month against the project cap.")}</div>
                  </div>
                )}
              </div>
            </section>
          )}

          <section className="section cols cols-3" aria-label={t("Monthly run rate")}>
            <div className="card" data-testid="costs-manual-total">
              <div className="card-head"><h2>{t("Manual monthly costs")}</h2><span className="meta">{t("recurring")}</span></div>
              <div className="figure">{formatUsd(manualMonthly)}</div>
              <div className="figure-l">{t("{count} manual entries", { count: manualEntries.length })}</div>
            </div>
            <div className="card" data-testid="costs-combined-total">
              <div className="card-head"><h2>{t("Combined monthly estimate")}</h2><span className="meta">{t("USD")}</span></div>
              <div className="figure">{formatUsd(combinedMonthly)}</div>
              <div className="figure-l">{t("manual plus provider volume normalized to 30 days")}</div>
            </div>
            <div className="card">
              <div className="card-head"><h2>{t("SMS messages")}</h2><span className="meta">{RANGE_WORDS[range]}</span></div>
              <div className="figure">{formatNumber(totalSms)}</div>
              <div className="figure-l">{t("{delivered} delivered", { delivered: formatNumber(smsRows.reduce((sum, r) => sum + r.delivered, 0)) })}</div>
            </div>
          </section>

          {chartPoints.length > 0 && (
            <section className="section card" aria-labelledby="costs-chart-title" data-testid="costs-chart">
              <div className="card-head">
                <h2 id="costs-chart-title">{t("Cost over time")}</h2>
                <Seg
                  label={t("Chart metric")}
                  value={chartMetric}
                  onChange={setChartMetric}
                  options={[
                    { value: "cost", label: t("Cost") },
                    { value: "volume", label: t("Volume") },
                  ]}
                />
              </div>
              <div className="overflow-x-auto">
                <svg viewBox="0 0 760 210" className="h-auto w-full" role="img" aria-label={t("Chart of {metric} per bucket over {range}", { metric: chartMetric, range: RANGE_WORDS[range] })}>
                  <line x1="44" x2="748" y1="168" y2="168" stroke="currentColor" strokeOpacity="0.18" />
                  <line x1="44" x2="748" y1="96" y2="96" stroke="currentColor" strokeOpacity="0.08" />
                  <line x1="44" x2="748" y1="24" y2="24" stroke="currentColor" strokeOpacity="0.08" />
                  <text x="40" y="172" textAnchor="end" fontSize="10" fill="currentColor" fillOpacity="0.55">
                    {chartMetric === "cost" ? formatUsd(0) : "0"}
                  </text>
                  <text x="40" y="28" textAnchor="end" fontSize="10" fill="currentColor" fillOpacity="0.55">
                    {chartMetric === "cost" ? formatUsd(chartMax) : formatNumber(Math.round(chartMax))}
                  </text>
                  {chartPoints.map((p, i) => {
                    const value = chartMetric === "cost" ? p.cost : p.volume;
                    const barH = Math.max(0, (value / chartMax) * 144);
                    const slot = 704 / chartPoints.length;
                    const barW = Math.max(1.5, slot * 0.68);
                    const x = 44 + i * slot + (slot - barW) / 2;
                    return (
                      <rect key={p.start} x={x} y={168 - barH} width={barW} height={barH} rx={Math.min(2, barW / 2)} fill="currentColor" fillOpacity="0.72">
                        <title>{bucketLabel(p.start, range)}: {chartMetric === "cost" ? formatUsd(p.cost) : formatNumber(p.volume)}</title>
                      </rect>
                    );
                  })}
                  {chartPoints.length > 0 && (
                    <>
                      <text x="44" y="190" fontSize="10" fill="currentColor" fillOpacity="0.55">{bucketLabel(chartPoints[0]!.start, range)}</text>
                      <text x="748" y="190" textAnchor="end" fontSize="10" fill="currentColor" fillOpacity="0.55">{bucketLabel(chartPoints[chartPoints.length - 1]!.start, range)}</text>
                    </>
                  )}
                </svg>
              </div>
            </section>
          )}

          {(emailRows.length === 0 && smsRows.length === 0) ? (
            <section className="section card">
              <Empty title={t("No provider volume in this range")}>
                {t("Costs appear once messages are handed to a provider in the last {range}. Send a message or widen the range to see the estimate.", { range: RANGE_WORDS[range] })}
                <div className="mt-4">
                  <Link className="link" to={`/p/${project}/emails`}>{t("Open emails")}</Link>
                </div>
              </Empty>
            </section>
          ) : null}

          {emailRows.length > 0 && (
            <section className="section card" aria-labelledby="costs-providers-title" data-testid="costs-providers">
              <div className="card-head">
                <h2 id="costs-providers-title">{t("Email by provider")}</h2>
                <span className="meta">{t("messages handed off in the last {range}", { range: RANGE_WORDS[range] })}</span>
              </div>
              <div className="overflow-x-auto">
                <table className="table table-stack" aria-label={t("Provider costs")}>
                  <thead>
                    <tr>
                      <th scope="col">{t("Provider")}</th>
                      <th scope="col" className="num">{t("Messages")}</th>
                      <th scope="col">{t("Share")}</th>
                      <th scope="col" className="num">{t("Delivered")}</th>
                      <th scope="col" className="num">{t("Rate (USD / 1,000)")}</th>
                      <th scope="col" className="num">{t("Estimated cost")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {emailRows.map((r) => {
                      const share = providerShare(r.messages, totalMessages);
                      return (
                        <tr key={r.key} data-testid="costs-provider-row">
                          <td className="font-medium">{r.key}</td>
                          <td className="num">{formatNumber(r.messages)}</td>
                          <td>
                            <div className="flex items-center gap-2">
                              <div className="h-2 min-w-20 flex-1 overflow-hidden rounded-full bg-bg-selected" aria-hidden="true">
                                <div className="h-full rounded-full" style={{ width: `${share * 100}%`, background: "var(--fg)" }} />
                              </div>
                              <span className="w-12 text-right text-xs tabular-nums text-fg-muted">{Math.round(share * 100)}%</span>
                            </div>
                          </td>
                          <td className="num">{formatNumber(r.delivered)}</td>
                          <td className="num">
                            <Input
                              aria-label={t("Rate for {provider} in USD per 1,000 messages", { provider: r.key })}
                              aria-invalid={!r.valid || undefined}
                              inputMode="decimal"
                              className="ml-auto w-24 text-right"
                              value={r.input}
                              onChange={(e) => setRates((cur) => ({ ...cur, [r.key]: e.target.value }))}
                              data-testid={`costs-rate-${r.key}`}
                            />
                          </td>
                          <td className="num font-medium" data-testid="costs-provider-cost">{r.valid ? formatUsd(r.cost) : "—"}</td>
                        </tr>
                      );
                    })}
                  </tbody>
                  <tfoot>
                    <tr>
                      <th scope="row">{t("Total")}</th>
                      <td className="num">{formatNumber(totalMessages)}</td>
                      <td aria-hidden="true" />
                      <td className="num">{formatNumber(emailRows.reduce((sum, r) => sum + r.delivered, 0))}</td>
                      <td />
                      <td className="num font-semibold">{formatUsd(emailCost)}</td>
                    </tr>
                  </tfoot>
                </table>
              </div>
              {emailInvalid.length > 0 && (
                <p className="mt-3 text-sm t-gules" role="alert">
                  {t("Some rates are not valid non-negative numbers: {providers}. Those rows estimate $0 until corrected.", { providers: emailInvalid.map((r) => r.key).join(", ") })}
                </p>
              )}
            </section>
          )}

          {smsRows.length > 0 && (
            <section className="section card" aria-labelledby="costs-sms-title" data-testid="costs-sms">
              <div className="card-head">
                <h2 id="costs-sms-title">{t("SMS by sender kind")}</h2>
                <span className="meta">{t("messages handed off in the last {range}", { range: RANGE_WORDS[range] })}</span>
              </div>
              <div className="overflow-x-auto">
                <table className="table table-stack" aria-label={t("SMS costs")}>
                  <thead>
                    <tr>
                      <th scope="col">{t("Sender kind")}</th>
                      <th scope="col" className="num">{t("Messages")}</th>
                      <th scope="col" className="num">{t("Delivered")}</th>
                      <th scope="col" className="num">{t("Rate (USD / message)")}</th>
                      <th scope="col" className="num">{t("Estimated cost")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {smsRows.map((r) => (
                      <tr key={r.key} data-testid="costs-sms-row">
                        <td className="font-medium">{r.key}</td>
                        <td className="num">{formatNumber(r.messages)}</td>
                        <td className="num">{formatNumber(r.delivered)}</td>
                        <td className="num">
                          <Input
                            aria-label={t("Rate for {provider} in USD per message", { provider: r.key })}
                            aria-invalid={!r.valid || undefined}
                            inputMode="decimal"
                            className="ml-auto w-28 text-right"
                            value={r.input}
                            onChange={(e) => setSmsRates((cur) => ({ ...cur, [r.key]: e.target.value }))}
                            data-testid={`costs-sms-rate-${r.key}`}
                          />
                        </td>
                        <td className="num font-medium" data-testid="costs-sms-cost">{r.valid ? formatUsd(r.cost) : "—"}</td>
                      </tr>
                    ))}
                  </tbody>
                  <tfoot>
                    <tr>
                      <th scope="row">{t("Total")}</th>
                      <td className="num">{formatNumber(totalSms)}</td>
                      <td className="num">{formatNumber(smsRows.reduce((sum, r) => sum + r.delivered, 0))}</td>
                      <td />
                      <td className="num font-semibold">{formatUsd(smsCost)}</td>
                    </tr>
                  </tfoot>
                </table>
              </div>
              {smsInvalid.length > 0 && (
                <p className="mt-3 text-sm t-gules" role="alert">
                  {t("Some rates are not valid non-negative numbers: {providers}. Those rows estimate $0 until corrected.", { providers: smsInvalid.map((r) => r.key).join(", ") })}
                </p>
              )}
            </section>
          )}

          <section className="section card" aria-labelledby="costs-manual-title" data-testid="costs-manual">
            <div className="card-head">
              <h2 id="costs-manual-title">{t("Manual monthly costs")}</h2>
              <span className="meta">{t("hosting, databases, domains and other tools")}</span>
            </div>
            <form className="mb-4 flex flex-wrap items-end gap-3" onSubmit={(e) => void saveEntry(e)} data-testid="costs-manual-form">
              <div className="field min-w-44 flex-1">
                <Label htmlFor="costs-entry-label">{t("Label")}</Label>
                <Input id="costs-entry-label" value={entryLabel} onChange={(e) => setEntryLabel(e.target.value)} placeholder={t("App server")} data-testid="costs-entry-label" />
              </div>
              <div className="field w-40">
                <Label htmlFor="costs-entry-category">{t("Category")}</Label>
                <Picker
                  id="costs-entry-category"
                  value={entryCategory}
                  onChange={(v) => { const next = CATEGORIES.find((c) => c === v); if (next) setEntryCategory(next); }}
                  options={CATEGORIES.map((c) => ({ id: c, label: t(c) }))}
                  testId="costs-entry-category"
                />
              </div>
              <div className="field w-36">
                <Label htmlFor="costs-entry-amount">{t("USD / month")}</Label>
                <Input id="costs-entry-amount" inputMode="decimal" value={entryAmount} onChange={(e) => setEntryAmount(e.target.value)} placeholder="12.00" data-testid="costs-entry-amount" />
              </div>
              <div className="flex gap-2">
                <Button type="submit" disabled={entryBusy} className="w-fit" data-testid="costs-entry-save">
                  {editingId ? t("Save entry") : <><Plus size={14} aria-hidden="true" />{t("Add entry")}</>}
                </Button>
                {editingId && (
                  <Button type="button" variant="secondary" disabled={entryBusy} onClick={resetEntryForm}>
                    {t("Cancel")}
                  </Button>
                )}
              </div>
            </form>
            {entryErr && <p className="mb-3 text-sm t-gules-text" role="alert">{entryErr}</p>}
            {manualEntries.length === 0 ? (
              <p className="sub">{t("No manual costs yet. Add your server, database or domain bill so the monthly estimate includes it.")}</p>
            ) : (
              <div className="overflow-x-auto">
                <table className="table table-stack" aria-label={t("Manual monthly costs")}>
                  <thead>
                    <tr>
                      <th scope="col">{t("Label")}</th>
                      <th scope="col">{t("Category")}</th>
                      <th scope="col" className="num">{t("USD / month")}</th>
                      <th scope="col" className="text-right">{t("Actions")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {manualEntries.map((entry) => (
                      <tr key={entry.id} data-testid="costs-manual-row">
                        <td className="font-medium">{entry.label}</td>
                        <td>{tText(entry.category)}</td>
                        <td className="num">{formatUsd(entry.amount_usd)}</td>
                        <td>
                          <div className="flex justify-end gap-1">
                            <Button type="button" variant="ghost" size="icon" aria-label={t("Edit {label}", { label: entry.label })} onClick={() => editEntry(entry)} data-testid="costs-manual-edit">
                              <Pencil size={14} aria-hidden="true" />
                            </Button>
                            <Button type="button" variant="ghost" size="icon" aria-label={t("Delete {label}", { label: entry.label })} disabled={entryBusy} onClick={() => void removeEntry(entry.id)} data-testid="costs-manual-delete">
                              <Trash2 size={14} aria-hidden="true" />
                            </Button>
                          </div>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                  <tfoot>
                    <tr>
                      <th scope="row">{t("Manual total")}</th>
                      <td />
                      <td className="num font-semibold">{formatUsd(manualMonthly)}</td>
                      <td />
                    </tr>
                  </tfoot>
                </table>
              </div>
            )}
          </section>

          <section className="section card" aria-labelledby="costs-invico-title" data-testid="costs-invico">
            <div className="card-head">
              <h2 id="costs-invico-title">{t("Invico expected costs")}</h2>
              <span className="meta">{t("Amazon SES + Amazon SNS, Czechia · checked 2026-12-29")}</span>
            </div>
            <p className="sub">
              {t("Reference monthly bills for Invico's own senders. SES is $0.10 per 1,000 emails; SNS SMS to Czech numbers is $0.06609 per sent message. Provider prices change; verify before quoting.")}
            </p>
            <div className="grid gap-5 md:grid-cols-2">
              <div>
                <h3 className="mb-2 text-sm font-semibold">{t("Mail via Amazon SES")}</h3>
                <table className="table" aria-label={t("Expected mail costs")}>
                  <thead><tr><th scope="col">{t("Emails / month")}</th><th scope="col" className="num">{t("Expected cost")}</th></tr></thead>
                  <tbody>
                    {invicoMail.map((r) => (
                      <tr key={r.volume}><td>{formatNumber(r.volume)}</td><td className="num">{formatUsd(r.cost)}</td></tr>
                    ))}
                  </tbody>
                </table>
              </div>
              <div>
                <h3 className="mb-2 text-sm font-semibold">{t("SMS via Amazon SNS (CZ)")}</h3>
                <table className="table" aria-label={t("Expected SMS costs")}>
                  <thead><tr><th scope="col">{t("SMS / month")}</th><th scope="col" className="num">{t("Expected cost")}</th></tr></thead>
                  <tbody>
                    {invicoSms.map((r) => (
                      <tr key={r.volume}><td>{formatNumber(r.volume)}</td><td className="num">{formatUsd(r.cost)}</td></tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </div>
          </section>

          <section className="section card" aria-labelledby="costs-benchmark-title" data-testid="costs-benchmark">
            <div className="card-head">
              <h2 id="costs-benchmark-title">{t("Compare with a hosted API")}</h2>
              <span className="meta">{t("optional")}</span>
            </div>
            <p className="sub">
              {t("Enter a reference hosted price to compare against what your providers charge. $0.40 per 1,000 is the example $20 plan for 50,000 messages; it is only a benchmark, not a quote.")}
            </p>
            <div className="flex flex-wrap items-end gap-4">
              <div className="field">
                <Label htmlFor="costs-benchmark-rate">{t("Hosted benchmark (USD / 1,000)")}</Label>
                <Input
                  id="costs-benchmark-rate"
                  inputMode="decimal"
                  value={benchmark}
                  onChange={(e) => setBenchmark(e.target.value)}
                  aria-invalid={benchmarkRate === null || undefined}
                  data-testid="costs-benchmark-rate"
                />
              </div>
              <p className="sub mb-2" data-testid="costs-benchmark-note">
                {benchmarkRate === null
                  ? t("Enter a non-negative number to compare.")
                  : t("{messages} messages would cost {cost} at this benchmark; your provider estimate is {own}.", { messages: formatNumber(totalMessages), cost: formatUsd(benchmarkCost), own: formatUsd(emailCost) })}
              </p>
            </div>
          </section>
        </>
      )}
    </>
  );
}
