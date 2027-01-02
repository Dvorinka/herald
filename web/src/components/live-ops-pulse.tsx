import { Activity, ArrowRight, Radio } from "lucide-react";
import { Link } from "react-router";

import type { Schemas } from "@/api/client";
import { useDashboardBootstrap, useHealth, usePosture } from "@/api/queries/stats";
import { Mark } from "@/components/brand/marks";
import { formatNumber, formatVersion } from "@/lib/format";
import { t, useLocale } from "@/lib/i18n";
import { useMode } from "@/lib/mode";
import { useProject } from "@/lib/project";
import { useShell } from "@/shell/shell-context";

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

/** Calm horizontal operations status bar backed by dashboard bootstrap, health, posture, and SSE status. */
export function LiveOpsPulse() {
  useLocale();
  const project = useProject();
  const mode = useMode();
  const { streamStatus } = useShell();
  const health = useHealth();
  const posture = usePosture();
  const boot = useDashboardBootstrap(mode);

  const h = health.data;
  const summary = posture.data?.summary;
  const queueDepth = boot.data?.worker_health.queue_depth ?? h?.queue_depth ?? 0;
  const oldestSec = boot.data?.worker_health.oldest_queued_seconds ?? h?.oldest_job_seconds ?? 0;
  const p95 = boot.data?.latency_24h?.p95_ms ?? 0;
  const sampleSize = boot.data?.latency_24h?.sample_size ?? 0;
  const running = h ? Math.min(h.workers.running, Math.max(h.workers.total, 1)) : 0;
  const total = h ? Math.max(h.workers.total, 1) : 1;
  const statusWord = h?.status === "healthy" ? t("Workers healthy") : h?.status === "degraded" ? t("Workers degraded") : t("Workers down");
  const streamWord = streamStatus === "live" ? t("Live stream") : streamStatus === "reconnecting" ? t("Reconnecting") : t("Polling fallback");

  return (
    <section
      className="card flex flex-wrap items-center justify-between gap-4"
      style={{ padding: "var(--card-pad)" }}
      aria-label={t("Live Ops Pulse")}
      data-testid="live-ops-pulse"
    >
      <div className="flex flex-wrap items-center gap-x-6 gap-y-3">
        <div className="flex items-center gap-2 text-sm" data-testid="ops-heartbeat">
          <Mark status={h?.status ?? "down"} label="" />
          <span className="font-medium">{h ? statusWord : t("Checking workers")}</span>
          <span className="mono text-xs text-fg-subtle">{running}/{total}</span>
        </div>

        <div className="flex items-baseline gap-1.5 text-sm">
          <span className="text-fg-subtle">{t("Queue depth")}</span>
          <span className="mono font-medium">{formatNumber(queueDepth)}</span>
        </div>

        <div className="flex items-baseline gap-1.5 text-sm">
          <span className="text-fg-subtle">{t("Oldest job")}</span>
          <span className="mono font-medium">{formatNumber(Math.round(oldestSec))} s</span>
        </div>

        <div className="flex items-baseline gap-1.5 text-sm" data-testid="ops-latency">
          <span className="text-fg-subtle">{t("24h p95")}</span>
          <span className="mono font-medium">{sampleSize > 0 ? formatLatency(p95) : "-"}</span>
        </div>

        <div className="flex items-center gap-1.5 text-xs text-fg-subtle" data-testid="ops-stream-status">
          <Radio size={13} aria-hidden="true" />
          <span>{streamWord}</span>
        </div>

        {summary && (
          <div className="flex items-baseline gap-1.5 text-sm" data-testid="ops-sovereignty">
            <span className="text-fg-subtle">{t("Sovereignty")}</span>
            <span className="mono font-medium">{summary.self_hosted}/{summary.total_active}</span>
          </div>
        )}
      </div>

      <div className="flex items-center gap-3 text-xs text-fg-subtle">
        <span className="inline-flex items-center gap-1">
          <Activity size={13} aria-hidden="true" />
          {h ? formatVersion(h.version) : t("Loading")}
        </span>
        <Link to={`/p/${project}/settings?tab=sovereignty`} className="link inline-flex min-h-6 items-center gap-1">
          {t("Inspect posture")} <ArrowRight size={13} aria-hidden="true" />
        </Link>
      </div>
    </section>
  );
}
