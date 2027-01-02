import { ArrowRight } from "lucide-react";
import { useState } from "react";
import { Link } from "react-router";

import type { Schemas } from "@/api/client";
import { usePosture } from "@/api/queries/stats";
import { Disclosure } from "@/components/ui/disclosure";
import { CopyButton } from "@/components/brand/copy-button";
import { Meter, Seal } from "@/components/brand/devices";
import { Mark } from "@/components/brand/marks";
import { ErrorState, Loading } from "@/components/common";
import { selfHostingAdvice } from "@/lib/advisor";
import { formatNumber } from "@/lib/format";
import { t, tn, tText, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";

type PostureStatus = Schemas["PostureStatus"];
type Filter = "all" | PostureStatus;

type ObservedHost = string | { host: string; scope?: "project" | "instance"; requests?: number; last_seen?: string; last_seen_at?: string };

type PostureExtra = {
  airgap?: boolean;
  observed_external_hosts?: ObservedHost[];
  security_warnings?: string[];
  security_controls?: Schemas["SecurityControls"];
};

const CONTROL_ROWS = [
  { key: "strict_callback_auth", label: "Strict callback auth" },
  { key: "secure_cookies", label: "Secure cookies" },
  { key: "trusted_proxies_configured", label: "Trusted proxies configured" },
  { key: "rate_limits_enabled", label: "Rate limits enabled" },
  { key: "callback_rate_limit_enabled", label: "Callback rate limit" },
  { key: "oidc_enabled", label: "OIDC sign-in" },
  { key: "key_rotation_configured", label: "Secret key rotation" },
  { key: "operator_audit_token_configured", label: "Operator audit token" },
  { key: "webhook_pq_signing_configured", label: "Post-quantum webhook signing" },
  { key: "audit_pq_signing_configured", label: "Post-quantum audit checkpoints" },
  { key: "encrypt_bodies_at_rest_default", label: "Body encryption at rest default" },
] as const satisfies readonly { key: keyof Schemas["SecurityControls"]; label: string }[];

const STATUS_MARK: Record<PostureStatus, string> = {
  self_hosted: "verified",
  hybrid: "degraded",
  external: "sent",
  disabled: "disabled",
};

const STATUS_LABEL: Record<PostureStatus, "Self-hosted" | "Hybrid" | "External" | "Disabled"> = {
  self_hosted: "Self-hosted",
  hybrid: "Hybrid",
  external: "External",
  disabled: "Disabled",
};


function observedHostName(entry: ObservedHost): string {
  return typeof entry === "string" ? entry : entry.host;
}

function observedHostRequests(entry: ObservedHost): number | null {
  return typeof entry === "string" ? null : (entry.requests ?? null);
}

/** One subsystem's concrete path from an external service to a self-hosted one. */
function Advisor({ id, status }: { id: string; status: PostureStatus }) {
  useLocale();
  const advice = selfHostingAdvice(id);
  const disconnected = status === "disabled";
  return (
    <Disclosure
      className="advisor"
      testId={`advisor-${id}`}
      summary={disconnected ? t("Enable with self-hosted steps") : t("Self-hosting steps")}
    >
      <ol>
        {advice.steps.map((step) => (
          <li key={step}>{tText(step)}</li>
        ))}
      </ol>
      {advice.env && (
        <div className="advisor-env">
          <code className="mono">{advice.env}</code>
          <CopyButton value={advice.env} label={t("Copy environment hint")} />
        </div>
      )}
    </Disclosure>
  );
}

export function PosturePanel() {
  useLocale();
  const project = useProject();
  const posture = usePosture();
  const [filter, setFilter] = useState<Filter>("all");

  if (posture.isError) return <ErrorState error={posture.error} retry={() => void posture.refetch()} />;
  if (!posture.data) return <Loading rows={4} />;

  const { summary, subsystems } = posture.data;
  // SAFETY: v1.8 adds optional posture fields (airgap, observed_external_hosts); they are read defensively below.
  const extra = posture.data as typeof posture.data & PostureExtra;
  const observed = extra.observed_external_hosts ?? [];
  const shown = filter === "all" ? subsystems : subsystems.filter((s) => s.status === filter);
  const sealTincture = summary.sovereignty_pct >= 80 ? "vert" : summary.sovereignty_pct >= 50 ? "or" : "azure";

  const meterParts = [
    { key: "self_hosted", label: t("Self-hosted"), value: summary.self_hosted, tincture: "vert" as const },
    { key: "hybrid", label: t("Hybrid"), value: summary.hybrid, tincture: "or" as const },
    { key: "external", label: t("External"), value: summary.external, tincture: "azure" as const },
  ];

  const chips: { value: Filter; label: string; count: number }[] = [
    { value: "all", label: t("All"), count: subsystems.length },
    { value: "external", label: t("External"), count: summary.external },
    { value: "hybrid", label: t("Hybrid"), count: summary.hybrid },
    { value: "self_hosted", label: t("Self-hosted"), count: summary.self_hosted },
    { value: "disabled", label: t("Disabled"), count: summary.disabled },
  ];

  return (
    <div className="stack" data-testid="posture-panel">
      {extra.airgap && (
        <div className="notice t-argent" role="status" data-testid="airgap-banner">
          <div className="title"><Mark status="disabled" label="" /> {t("Air-gap mode is enabled")}</div>
          <div className="text">
            {t("HERALD_AIRGAP=true disables optional external helpers such as DNSBL checks and public-IP discovery. Configured mail, SMS, push, voice and webhook transports still run only where you point them.")}
          </div>
        </div>
      )}
      {(extra.security_warnings?.length ?? 0) > 0 && (
        <div className="notice t-or" role="alert" data-testid="security-warnings">
          <div className="title"><Mark status="degraded" label="" /> {t("Security posture warnings")}</div>
          <ul className="mt-1 list-disc space-y-1 pl-5 text-sm">
            {(extra.security_warnings ?? []).map((warning) => (
              <li key={warning}>{warning}</li>
            ))}
          </ul>
        </div>
      )}
      {extra.security_controls && (
        <section className="card p-5" aria-label={t("Security controls")} data-testid="security-controls">
          <h2 className="text-base font-semibold">{t("Security controls")}</h2>
          <dl className="mt-3 grid gap-2 sm:grid-cols-2">
            {extra.security_controls.pq_tls_mode && (
              <div className="flex items-center justify-between gap-2 rounded-md border border-border px-3 py-2 text-sm sm:col-span-2">
                <dt>{t("Post-quantum TLS mode")}</dt>
                <dd className="inline-flex items-center gap-2 font-mono text-xs font-medium">
                  <span>{extra.security_controls.pq_tls_mode}</span>
                  <span className="text-fg-muted">
                    {t("({pq} PQ / {classic} classical)", {
                      pq: formatNumber(extra.security_controls.pq_handshakes_total ?? 0),
                      classic: formatNumber(extra.security_controls.classical_handshakes_total ?? 0),
                    })}
                  </span>
                </dd>
              </div>
            )}
            {CONTROL_ROWS.map((row) => {
              const on = extra.security_controls?.[row.key] === true;
              return (
                <div key={row.key} className="flex items-center justify-between gap-2 rounded-md border border-border px-3 py-2 text-sm">
                  <dt>{t(row.label)}</dt>
                  <dd className="inline-flex items-center gap-1.5 text-xs font-medium">
                    <Mark status={on ? "verified" : "disabled"} label="" />
                    {on ? t("On") : t("Off")}
                  </dd>
                </div>
              );
            })}
          </dl>
        </section>
      )}
      <section className="card card-flush" aria-label={t("Platform sovereignty summary")}>
        <div className="flex flex-wrap items-center gap-8 p-6">
          <Seal of={Math.max(1, summary.total_active)} done={summary.self_hosted} tincture={sealTincture} size={156} label={t("{done} of {total} active subsystems self-hosted", { done: formatNumber(summary.self_hosted), total: formatNumber(summary.total_active) })}>
            <div className="figure num" data-testid="posture-score">{formatNumber(summary.sovereignty_pct)}%</div>
            <div className="of">{t("{done} of {total}", { done: formatNumber(summary.self_hosted), total: formatNumber(summary.total_active) })}</div>
          </Seal>
          <div className="min-w-0 flex-1 space-y-4">
            <div>
              <h2 className="text-xl font-semibold">{t("Self-hosted posture")}</h2>
              <p className="mt-1 text-sm text-fg-muted">
                {tn(summary.external, "{count} active subsystem relies on an external service.")}
                {" "}
                {t("{hybrid} hybrid, {self} self-hosted, {disabled} disabled.", {
                  hybrid: formatNumber(summary.hybrid),
                  self: formatNumber(summary.self_hosted),
                  disabled: formatNumber(summary.disabled),
                })}
              </p>
            </div>
            <Meter
              parts={meterParts}
              label={t("{self} self-hosted, {hybrid} hybrid, {external} external", {
                self: formatNumber(summary.self_hosted),
                hybrid: formatNumber(summary.hybrid),
                external: formatNumber(summary.external),
              })}
            />
            <div className="flex flex-wrap gap-5 text-xs text-fg-muted">
              {meterParts.map((m) => (
                <span key={m.key} className="inline-flex items-center gap-2">
                  <span className={`swatch tinct t-${m.tincture}`} aria-hidden="true" />
                  <span>{m.label}</span>
                  <strong className="num text-fg">{formatNumber(m.value)}</strong>
                </span>
              ))}
            </div>
          </div>
        </div>
      </section>

      <div className="flex flex-wrap gap-2" role="group" aria-label={t("Filter subsystems")}>
        {chips.map((c) => (
          <button
            key={c.value}
            type="button"
            aria-pressed={filter === c.value}
            data-testid={`posture-filter-${c.value}`}
            onClick={() => setFilter(c.value)}
            className="chip"
          >
            <span>{c.label}</span>
            <span className="n">{formatNumber(c.count)}</span>
          </button>
        ))}
      </div>

      <div className="grid gap-4 md:grid-cols-2">
        {shown.map((sub) => (
          <article key={sub.id} className="card flex flex-col gap-3 p-5" data-testid={`posture-card-${sub.id}`}>
            <div className="flex items-start justify-between gap-3">
              <div className="min-w-0">
                <h3 className="text-base font-semibold">{sub.name}</h3>
                {sub.active.length > 0 && (
                  <div className="mt-1.5 flex flex-wrap gap-1.5">
                    {sub.active.map((a) => (
                      <span key={a} className="mono rounded-sm border border-border bg-bg-sunken px-1.5 py-0.5 text-2xs text-fg-muted">
                        {a}
                      </span>
                    ))}
                  </div>
                )}
              </div>
              <span className="inline-flex shrink-0 items-center gap-1.5 rounded-full border border-border px-2.5 py-0.5 text-xs font-medium">
                <Mark status={STATUS_MARK[sub.status]} label="" />
                {t(STATUS_LABEL[sub.status])}
              </span>
            </div>

            <div className="text-sm">
              <div className="text-xs font-medium text-fg-subtle">{t("External dependencies")}</div>
              {sub.external_services.length > 0 ? (
                <ul className="mt-1 flex flex-wrap gap-1.5">
                  {sub.external_services.map((ext) => (
                    <li key={ext} className="mono rounded-sm bg-bg-hover px-2 py-0.5 text-xs text-fg">
                      {ext}
                    </li>
                  ))}
                </ul>
              ) : (
                <p className="mt-1 text-fg-muted">{t("None - stays on your infrastructure.")}</p>
              )}
            </div>

            <p className="text-xs text-fg-muted">{sub.self_hosted_option}</p>

            <Advisor id={sub.id} status={sub.status} />

            {sub.manage_path !== "" && (
              <div className="mt-auto pt-1">
                <Link
                  to={`/p/${project}/${sub.manage_path}`}
                  className="inline-flex items-center gap-1.5 text-sm font-medium text-fg hover:underline"
                >
                  {t("Configure")}
                  <ArrowRight size={14} aria-hidden="true" />
                </Link>
              </div>
            )}
          </article>
        ))}
      </div>

      <section className="card" aria-label={t("Observed outbound hosts")} data-testid="observed-external-hosts">
        <div className="card-head">
          <h2>{t("Observed outbound hosts")}</h2>
          <span className="meta">{t("live egress from this project and instance helpers")}</span>
        </div>
        {observed.length === 0 ? (
          <p className="text-sm text-fg-muted">{t("No external hosts observed yet. Send mail, place a call, or trigger a webhook to populate this list.")}</p>
        ) : (
          <ul className="flex flex-wrap gap-2">
            {observed.map((entry, index) => {
              const host = observedHostName(entry);
              const requests = observedHostRequests(entry);
              const key = `${typeof entry === "string" ? "host" : (entry.scope ?? "project")}:${host}:${index}`;
              return (
                <li key={key} className="inline-flex items-center gap-2 rounded-full border border-border bg-bg-sunken px-3 py-1 font-mono text-xs">
                  <span>{host}</span>
                  {requests !== null && <span className="tabular text-fg-subtle">{tn(requests, "{count} request")}</span>}
                </li>
              );
            })}
          </ul>
        )}
      </section>
    </div>
  );
}
