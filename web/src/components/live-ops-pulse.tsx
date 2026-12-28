import { ArrowRight, Activity } from "lucide-react";
import { useMemo } from "react";
import { Link } from "react-router";

import type { Schemas } from "@/api/client";
import { useEmailPulse } from "@/api/queries/emails";
import { useHealth, usePosture } from "@/api/queries/stats";
import { Gauge, Seal } from "@/components/brand/devices";
import { Mark } from "@/components/brand/marks";
import { Terrain } from "@/components/brand/terrain";
import { formatNumber, formatVersion } from "@/lib/format";
import { t, tn, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";

/** Median and p95 milliseconds between acceptance and the latest delivery event for delivered emails. */
export function deliveryLatency(emails: readonly Schemas["EmailSummary"][]): { medianMs: number; p95Ms: number; count: number } | null {
  const samples: number[] = [];
  for (const e of emails) {
    if (e.status !== "delivered" || !e.last_event_at) continue;
    const created = Date.parse(e.created_at);
    const done = Date.parse(e.last_event_at);
    if (!Number.isFinite(created) || !Number.isFinite(done) || done < created) continue;
    samples.push(done - created);
  }
  if (samples.length === 0) return null;
  samples.sort((a, b) => a - b);
  const median = samples[Math.floor((samples.length - 1) / 2)] ?? 0;
  const p95 = samples[Math.min(samples.length - 1, Math.ceil(samples.length * 0.95) - 1)] ?? 0;
  return { medianMs: median, p95Ms: p95, count: samples.length };
}

/** How many deliveries took how long, in equal steps from zero to a little past p95. */
export function latencyBins(emails: readonly Schemas["EmailSummary"][], topMs: number, n = 24): number[] {
  const bins = Array.from({ length: n }, () => 0);
  for (const e of emails) {
    if (e.status !== "delivered" || !e.last_event_at) continue;
    const took = Date.parse(e.last_event_at) - Date.parse(e.created_at);
    if (!(took >= 0) || topMs <= 0) continue;
    const i = Math.min(n - 1, Math.floor((took / topMs) * n));
    bins[i] = (bins[i] ?? 0) + 1;
  }
  return bins;
}

export function formatLatency(ms: number): string {
  if (ms < 1000) return `${Math.max(0, Math.round(ms))} ms`;
  if (ms < 60_000) return `${(ms / 1000).toFixed(1)} s`;
  return `${Math.floor(ms / 60_000)} m ${Math.round((ms % 60_000) / 1000)} s`;
}

/** Overview Live Ops Pulse: worker heartbeat, sovereignty score and real delivery latency. */
export function LiveOpsPulse() {
  useLocale();
  const project = useProject();
  const health = useHealth();
  const posture = usePosture();
  const pulse = useEmailPulse();
  const h = health.data;
  const summary = posture.data?.summary;
  const latency = deliveryLatency(pulse.data?.data ?? []);
  const topMs = (latency?.p95Ms ?? 0) * 1.25;
  const bins = useMemo(() => latencyBins(pulse.data?.data ?? [], topMs), [pulse.data, topMs]);
  const running = h ? Math.min(h.workers.running, Math.max(h.workers.total, 1)) : 0;
  const total = h ? Math.max(h.workers.total, 1) : 1;
  const tincture = h?.status === "healthy" ? "vert" : h?.status === "degraded" ? "or" : "gules";
  const statusWord = h?.status === "healthy" ? t("Workers healthy") : h?.status === "degraded" ? t("Workers degraded") : t("Workers down");

  return (
    <section className="card ops-pulse" aria-label={t("Live Ops Pulse")} data-testid="live-ops-pulse">
      <div className="ops-head">
        <div className="min-w-0">
          <h2 className="ops-title">{t("What the instance is doing right now")}</h2>
        </div>
        <span className="meta inline-flex items-center gap-1.5 text-xs text-fg-subtle">
          <Activity size={14} aria-hidden="true" /> {h ? formatVersion(h.version) : t("Loading")}
        </span>
      </div>
      <div className="ops-grid">
        <div className="ops-cell" data-testid="ops-heartbeat">
          <Seal of={total} done={running} tincture={tincture} size={124} label={t("{running} of {total} workers running", { running: formatNumber(running), total: formatNumber(total) })}>
            <div className="figure num">{running}/{total}</div>
            <div className="of">{t("workers")}</div>
          </Seal>
          <div className="min-w-0">
            <div className="ops-k">{t("Worker heartbeat")}</div>
            <div className="ops-status">
              <Mark status={h?.status ?? "down"} label="" /> {h ? statusWord : t("Checking workers")}
            </div>
            {h && (
              <dl className="ops-facts">
                <div><dt>{t("Queue depth")}</dt><dd className="num">{formatNumber(h.queue_depth)}</dd></div>
                <div><dt>{t("Oldest job")}</dt><dd className="num">{formatNumber(h.oldest_job_seconds)} s</dd></div>
              </dl>
            )}
          </div>
        </div>

        <div className="ops-cell ops-score" data-testid="ops-sovereignty">
          <div className="ops-k">{t("Sovereignty score")}</div>
          {summary ? (
            <>
              <Gauge
                value={summary.sovereignty_pct}
                max={100}
                threshold={80}
                higherIsBetter
                label={t("Sovereignty score {value}%, {self} of {total} active subsystems self-hosted", {
                  value: summary.sovereignty_pct,
                  self: summary.self_hosted,
                  total: summary.total_active,
                })}
              >
                <div className="figure num">{formatNumber(summary.sovereignty_pct)}<small>%</small></div>
                <div className="figure-l">
                  {t("{self} of {total} self-hosted", { self: formatNumber(summary.self_hosted), total: formatNumber(summary.total_active) })}
                </div>
              </Gauge>
              <p className="ops-note">
                {tn(summary.external, "{count} active subsystem relies on an external service.")}
              </p>
            </>
          ) : (
            <div className="ops-empty">{health.isError || posture.isError ? t("Posture is unavailable.") : t("Loading…")}</div>
          )}
          <Link className="link inline-flex min-h-6 items-center gap-1 text-sm font-medium" to={`/p/${project}/settings?tab=sovereignty`}>
            {t("Review posture")} <ArrowRight size={14} aria-hidden="true" />
          </Link>
        </div>

        <div className="ops-cell ops-latency" data-testid="ops-latency">
          <div className="ops-k">{t("Delivery latency")}</div>
          <div className="ops-figure num">{latency ? formatLatency(latency.medianMs) : "-"}</div>
          {latency && (
            <div className="ops-land t-vert">
              <Terrain values={bins} max={Math.max(1, ...bins)} cell={4} />
              <div className="ops-axis" aria-hidden="true"><span>0</span><span>{formatLatency(topMs)}</span></div>
            </div>
          )}
          <p className="ops-note">
            {latency
              ? t("median acceptance to delivery · p95 {p95} · {count} delivered emails", {
                  p95: formatLatency(latency.p95Ms),
                  count: formatNumber(latency.count),
                })
              : pulse.isError
                ? t("Recent emails are unavailable.")
                : t("No delivered emails in the latest sample yet.")}
          </p>
        </div>
      </div>
    </section>
  );
}
