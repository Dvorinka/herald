import { Coins } from "lucide-react";
import { useEffect, useState } from "react";
import { Link } from "react-router";

import type { Schemas } from "@/api/client";
import { useStats } from "@/api/queries/stats";
import { CapCells } from "@/components/brand/devices";
import { CurlButton, Empty, ErrorState, Loading, PageHead, Seg } from "@/components/common";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { DEFAULT_BENCHMARK_RATE, DEFAULT_PROVIDER_RATES, defaultRateFor, estimateCost, formatUsd, parseRatePerThousand, providerShare } from "@/lib/cost";
import { formatNumber } from "@/lib/format";
import { t, tText, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";

type Range = Schemas["StatsRange"];
const RANGE_WORDS: Record<Range, string> = { "24h": "24 hours", "7d": "7 days", "30d": "30 days" };
const RATES_KEY = "herald.costRates";
const BENCH_KEY = "herald.costBenchmark";

interface RateBook {
  [provider: string]: string;
}

function loadRates(): RateBook {
  try {
    const raw = localStorage.getItem(RATES_KEY);
    if (raw) {
      const parsed: unknown = JSON.parse(raw);
      if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
        const entries: [string, string][] = [];
        for (const [key, value] of Object.entries(parsed)) if (typeof value === "string") entries.push([key, value]);
        return Object.fromEntries(entries);
      }
    }
  } catch {
    // storage blocked or invalid: fall back to the example rates
  }
  return { ...DEFAULT_PROVIDER_RATES };
}

function loadBenchmark(): string {
  try {
    return localStorage.getItem(BENCH_KEY) ?? DEFAULT_BENCHMARK_RATE;
  } catch {
    return DEFAULT_BENCHMARK_RATE;
  }
}

export default function Costs() {
  useLocale();
  const project = useProject();
  const [range, setRange] = useState<Range>("30d");
  const stats = useStats(range, { groupBy: "provider" });
  const [rates, setRates] = useState<RateBook>(loadRates);
  const [benchmark, setBenchmark] = useState(loadBenchmark);

  useEffect(() => {
    try {
      localStorage.setItem(RATES_KEY, JSON.stringify(rates));
    } catch {
      // storage blocked: the estimate still follows this page's inputs
    }
  }, [rates]);
  useEffect(() => {
    try {
      localStorage.setItem(BENCH_KEY, benchmark);
    } catch {
      // storage blocked
    }
  }, [benchmark]);

  const groups = stats.data?.groups ?? [];
  const rows = groups.map((g) => {
    const input = rates[g.key] ?? defaultRateFor(g.key);
    const rate = parseRatePerThousand(input);
    const messages = g.totals.sent;
    return { key: g.key, messages, delivered: g.totals.delivered, input, valid: rate !== null, cost: rate === null ? 0 : estimateCost(messages, rate) };
  });
  const totalMessages = rows.reduce((sum, r) => sum + r.messages, 0);
  const invalidRates = rows.filter((r) => !r.valid);
  const totalCost = rows.reduce((sum, r) => sum + r.cost, 0);
  const benchmarkRate = parseRatePerThousand(benchmark);
  const benchmarkCost = benchmarkRate === null ? 0 : estimateCost(totalMessages, benchmarkRate);
  const difference = benchmarkCost - totalCost;
  const rangeLabel = tText(RANGE_WORDS[range]);
  const sms = stats.data?.sms;
  const voice = stats.data?.voice;
  const limits = stats.data?.limits;
  const hasAnyChannel = totalMessages > 0 || (sms?.sent ?? 0) > 0 || (voice?.dialed ?? 0) > 0;

  return (
    <>
      <PageHead
        title={t("Costs")}
        sub={t("Estimate what your own sending providers charge. herald itself has no per-message bill; every rate below is an editable assumption saved in this browser.")}
        actions={
          <>
            <CurlButton path={`/v1/stats?range=${range}&group_by=provider`} />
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
      {stats.isError ? (
        <ErrorState error={stats.error} retry={() => void stats.refetch()} />
      ) : !stats.data ? (
        <Loading rows={4} />
      ) : (
        <>
          {!hasAnyChannel ? (
        <Empty title={t("No provider volume in this range")}>
          {t("Costs appear once messages are handed to a provider in the last {range}. Send a message or widen the range to see the estimate.", { range: rangeLabel })}
          <div className="mt-4">
            <Link className="link" to={`/p/${project}/emails`}>{t("Open emails")}</Link>
          </div>
        </Empty>
          ) : (
          <section className="section cols cols-3" aria-label={t("Cost summary")} data-testid="costs-totals">
            <div className="card">
              <div className="card-head"><h2>{t("Email messages")}</h2><span className="meta">{rangeLabel}</span></div>
              <div className="figure inline-flex items-center gap-2"><Coins size={20} aria-hidden="true" /><span>{formatNumber(totalMessages)}</span></div>
              <div className="figure-l">{t("handed off to email providers")}</div>
            </div>
            <div className="card" data-testid="costs-provider-total">
              <div className="card-head"><h2>{t("Estimated email cost")}</h2><span className="meta">{t("USD")}</span></div>
              <div className="figure">{formatUsd(totalCost)}</div>
              <div className="figure-l">{t("at the rates you entered")}</div>
            </div>
            <div className="card" data-testid="costs-benchmark-total">
              <div className="card-head"><h2>{t("Versus a hosted benchmark")}</h2><span className="meta whitespace-nowrap">$ / 1,000</span></div>
              <div className="figure">{formatUsd(Math.abs(difference))}</div>
              <div className="figure-l">
                {difference >= 0
                  ? t("saved compared with {benchmark} at the hosted rate", { benchmark: formatUsd(benchmarkCost) })
                  : t("{benchmark} more than the benchmark rate", { benchmark: formatUsd(-difference) })}
              </div>
            </div>
          </section>

          )}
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

          {rows.length > 0 && totalMessages > 0 && (
          <section className="section card" aria-labelledby="costs-providers-title" data-testid="costs-providers">
            <div className="card-head">
              <h2 id="costs-providers-title" className="shrink-0">{t("By provider")}</h2>
              <span className="meta">{t("messages handed off in the last {range}", { range: rangeLabel })}</span>
            </div>
            <div className="overflow-x-auto">
              <table className="table table-stack cost-table" aria-label={t("Provider costs")}>
                <thead>
                  <tr>
                    <th scope="col">{t("Provider")}</th>
                    <th scope="col" className="num">{t("Messages")}</th>
                    <th scope="col" data-sm="hide">{t("Share")}</th>
                    <th scope="col" className="num" data-sm="hide">{t("Delivered")}</th>
                    <th scope="col" className="num">{t("Rate (USD / 1,000)")}</th>
                    <th scope="col" className="num" data-sm="end">{t("Estimated cost")}</th>
                  </tr>
                </thead>
                <tbody>
                  {rows.map((r) => {
                    const share = providerShare(r.messages, totalMessages);
                    return (
                      <tr key={r.key} data-testid="costs-provider-row">
                        <td className="font-medium">{r.key}</td>
                        <td className="num"><span className="gl-l">{t("Messages")}</span>{formatNumber(r.messages)}</td>
                        <td data-sm="hide">
                          <div className="flex items-center gap-2">
                            <CapCells used={share} cap={1} n={20} plain />
                            <span className="w-12 text-right text-xs tabular-nums text-fg-muted">{Math.round(share * 100)}%</span>
                          </div>
                        </td>
                        <td className="num" data-sm="hide">{formatNumber(r.delivered)}</td>
                        <td className="num">
                          <span className="gl-l">{t("Rate (USD / 1,000)")}</span>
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
                        <td className="num font-medium" data-sm="end" data-testid="costs-provider-cost"><span className="gl-l">{t("Estimated cost")}</span>{r.valid ? formatUsd(r.cost) : "-"}</td>
                      </tr>
                    );
                  })}
                </tbody>
                <tfoot>
                  <tr>
                    <th scope="row">{t("Total")}</th>
                    <td className="num">{formatNumber(totalMessages)}</td>
                    <td data-sm="hide" aria-hidden="true" />
                    <td className="num" data-sm="hide">{formatNumber(rows.reduce((sum, r) => sum + r.delivered, 0))}</td>
                    <td data-sm="hide" />
                    <td className="num font-semibold" data-sm="end">{formatUsd(totalCost)}</td>
                  </tr>
                </tfoot>
              </table>
            </div>
            {invalidRates.length > 0 && (
              <p className="mt-3 text-sm text-gules-text" role="alert">
                {t("Some rates are not valid non-negative numbers: {providers}. Those rows estimate $0 until corrected.", { providers: invalidRates.map((r) => r.key).join(", ") })}
              </p>
            )}
          </section>
          )}

          <section className="section card" aria-labelledby="costs-benchmark-title" data-testid="costs-benchmark">
            <div className="card-head">
              <h2 id="costs-benchmark-title">{t("Compare with a hosted API")}</h2>
              <span className="meta">{t("optional")}</span>
            </div>
            <p className="sub">
              {t("Enter a reference hosted price to compare against what your providers charge. $0.40 per 1,000 is the example $20 plan for 50,000 messages; it is only a benchmark, not a quote.")}
            </p>
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-xs text-fg-subtle">{t("Presets:")}</span>
              {[
                { label: "Amazon SES $0.10", value: "0.10" },
                { label: "Resend $0.40", value: "0.40" },
                { label: "Postmark $1.50", value: "1.50" },
              ].map((preset) => (
                <button key={preset.value} type="button" className="chip text-xs" aria-pressed={benchmark === preset.value} onClick={() => setBenchmark(preset.value)}>
                  {preset.label}
                </button>
              ))}
            </div>
            <div className="flex flex-wrap items-center gap-4">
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
              <p className="sub m-0" data-testid="costs-benchmark-note">
                {benchmarkRate === null
                  ? t("Enter a non-negative number to compare.")
                  : t("{messages} messages would cost {cost} at this benchmark; your provider estimate is {own}.", { messages: formatNumber(totalMessages), cost: formatUsd(benchmarkCost), own: formatUsd(totalCost) })}
              </p>
            </div>
            {benchmarkRate !== null && (totalCost > 0 || benchmarkCost > 0) && (
              <div className="bench-compare" aria-label={t("Cost comparison")}>
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="text-sm font-medium">{t("Side-by-side estimate")}</span>
                  <span className={`pill t-${difference >= 0 ? "vert" : "or"}`}>
                    {benchmarkCost > 0
                      ? (difference >= 0
                        ? t("{pct}% saved", { pct: String(Math.round((difference / benchmarkCost) * 100)) })
                        : t("{pct}% higher", { pct: String(Math.round((-difference / benchmarkCost) * 100)) }))
                      : "-"}
                  </span>
                </div>
                <div className="bench-bar t-vert">
                  <div className="bench-bar-top"><span>{t("Your providers")}</span><b>{formatUsd(totalCost)}</b></div>
                  <CapCells used={totalCost} cap={Math.max(totalCost, benchmarkCost, 0.0001)} n={32} />
                </div>
                <div className="bench-bar t-argent">
                  <div className="bench-bar-top"><span>{t("Hosted benchmark")}</span><b>{formatUsd(benchmarkCost)}</b></div>
                  <CapCells used={benchmarkCost} cap={Math.max(totalCost, benchmarkCost, 0.0001)} n={32} plain />
                </div>
              </div>
            )}
          </section>
        </>
      )}
    </>
  );
}
