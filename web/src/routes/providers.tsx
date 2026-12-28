import { Pencil, PlugZap, Plus, Trash2 } from "lucide-react";
import { useState } from "react";
import { Link, useNavigate, useParams, useSearchParams } from "react-router";
import { toast } from "sonner";

import type { Schemas } from "@/api/client";
import { useDomains } from "@/api/queries/domains";
import { useProviderHealth, useProviders, useTestProviderConnection } from "@/api/queries/providers";
import { Mark } from "@/components/brand/marks";
import { Meter } from "@/components/brand/devices";
import { CurlButton, Empty, ErrorState, Loading, PageHead, Tabs } from "@/components/common";
import { Button } from "@/components/ui/button";
import { formatNumber, formatRelative } from "@/lib/format";
import { t, tn, useLocale } from "@/lib/i18n";
import { statusOf } from "@/lib/status";
import { useProject } from "@/lib/project";

import { InboundSourcesTab } from "./providers-inbound";
import { DeleteProviderDialog, ProviderDialog, routingSummary, type Provider } from "./providers-outbound";
import { errText } from "./providers-shared";
import { DirectWarmupSection } from "./providers-warmup";

export {
  createProviderBody,
  emptyProviderForm,
  formFromProvider,
  routingSummary,
  updateProviderBody,
  type ProviderForm,
  type ProviderSecurity,
} from "./providers-outbound";
export {
  createInboundSourceBody,
  emptyInboundSourceForm,
  formFromInboundSource,
  inboundSummary,
  updateInboundSourceBody,
  type InboundSourceForm,
} from "./providers-inbound";
export {
  emptyWarmupForm,
  warmupBody,
  warmupFormFrom,
  warmupFormValid,
  type WarmupForm,
} from "./providers-warmup";

type ProviderHealth = Schemas["ProviderHealth"];

/** Cooldown remainder as "45s left" or "4m left". */
export function cooldownLabel(seconds: number): string {
  return seconds < 60 ? t("{seconds}s left", { seconds: formatNumber(seconds) }) : t("{minutes}m left", { minutes: formatNumber(Math.ceil(seconds / 60)) });
}

function healthPill(h: ProviderHealth) {
  if (h.status === "cooldown") {
    const s = statusOf("delayed");
    return <span className={`pill t-${s.tincture}`} data-testid={`health-${h.provider_id}`}><Mark status="delayed" label="" />{t("Cooldown · {left}", { left: cooldownLabel(h.cooldown_remaining_seconds) })}</span>;
  }
  if (h.status === "degraded") {
    const s = statusOf("degraded");
    return <span className={`pill t-${s.tincture}`} data-testid={`health-${h.provider_id}`}><Mark status="degraded" label="" />{t("Degraded · {count} in a row", { count: formatNumber(h.consecutive_failures) })}</span>;
  }
  const s = statusOf("healthy");
  return <span className={`pill t-${s.tincture}`} data-testid={`health-${h.provider_id}`}><Mark status="healthy" label="" />{t("Healthy")}</span>;
}

function ProviderHealthSection() {
  useLocale();
  const health = useProviderHealth();
  if (health.isError) return <ErrorState error={health.error} retry={() => void health.refetch()} />;
  if (!health.data) return <Loading rows={2} />;
  const list = health.data.data;
  if (list.length === 0) return null;
  return (
    <section className="section" aria-labelledby="provider-health-heading">
      <div className="section-head">
        <h2 id="provider-health-heading">{t("Provider health")}</h2>
        <span className="meta">{t("last 24 h")}</span>
      </div>
      <table className="table table-stack" aria-label={t("Provider health")} data-testid="provider-health-table">
        <colgroup>
          <col />
          <col style={{ width: 230 }} />
          <col style={{ width: 220 }} />
          <col style={{ width: 170 }} />
          <col style={{ width: 170 }} />
        </colgroup>
        <thead>
          <tr>
            <th scope="col">{t("Provider")}</th>
            <th scope="col">{t("Status")}</th>
            <th scope="col" data-sm="hide">{t("Last 24 hours")}</th>
            <th scope="col" data-sm="hide">{t("Last success")}</th>
            <th scope="col" data-sm="hide">{t("Last failure")}</th>
          </tr>
        </thead>
        <tbody>
          {list.map((h) => (
            <tr key={h.provider_id} data-testid="provider-health-row">
              <td>
                <div className="two">
                  <span>{h.name}</span>
                  <span className="s mono" title={h.provider_id}>{h.provider_id}</span>
                </div>
              </td>
              <td>{healthPill(h)}</td>
              <td data-sm="hide">
                <div className="row-meter">
                  <Meter
                    label={t("{ok} accepted, {failed} failed", { ok: formatNumber(h.successes_24h), failed: formatNumber(h.failures_24h) })}
                    parts={[
                      { key: "ok", label: "Accepted", value: h.successes_24h, tincture: "vert" },
                      { key: "fail", label: "Failed", value: h.failures_24h, tincture: "gules" },
                    ]}
                  />
                  <span>{t("{ok} accepted, {failed} failed", { ok: formatNumber(h.successes_24h), failed: formatNumber(h.failures_24h) })}</span>
                </div>
              </td>
              <td className="subtle" data-sm="hide" title={h.last_success_at ?? undefined}>{h.last_success_at ? formatRelative(h.last_success_at) : t("Never")}</td>
              <td className="subtle" data-sm="hide" title={h.last_failure_at ?? undefined}>{h.last_failure_at ? formatRelative(h.last_failure_at) : t("Never")}</td>
            </tr>
          ))}
        </tbody>
      </table>
      <div className="list-foot">
        <span>{t("A provider that fails transiently three times in a row cools down for five minutes; failover chains skip it meanwhile.")}</span>
      </div>
    </section>
  );
}

export default function Providers() {
  useLocale();
  const project = useProject();
  const navigate = useNavigate();
  const { id } = useParams();
  const providers = useProviders();
  const domains = useDomains();
  const [searchParams, setSearchParams] = useSearchParams();
  const tab = searchParams.get("tab") === "inbound" ? "inbound" : "outbound";
  const [creatingInbound, setCreatingInbound] = useState(false);
  const [creating, setCreating] = useState(false);
  const [editing, setEditing] = useState<Provider | null>(null);
  const [deleting, setDeleting] = useState<Provider | null>(null);
  const [dismissedId, setDismissedId] = useState<string | null>(null);
  const testConnection = useTestProviderConnection();
  const [testingId, setTestingId] = useState<string | null>(null);

  const runTest = (p: Provider) => {
    setTestingId(p.id);
    testConnection.mutate(p.id, {
      onSuccess: (r) => {
        if (r.ok) toast.success(t("Connection succeeded"), { description: t("{name} - {latency} ms", { name: p.name, latency: formatNumber(r.latency_ms) }) });
        else toast.error(t("Connection failed"), { description: r.detail ?? t("{name} could not be reached.", { name: p.name }) });
      },
      onError: (err) => toast.error(t("Connection test failed"), { description: errText(err) }),
      onSettled: () => setTestingId(null),
    });
  };

  const list = providers.data?.data ?? [];
  const domainList = domains.data?.data ?? [];
  const usedBy = (pid: string) => domainList.filter((d) => d.provider_id === pid).map((d) => d.name);

  // A pv_ id from the palette lands here with its edit dialog open.
  const deepLinked = id && dismissedId !== id ? list.find((p) => p.id === id) : undefined;
  const activeEditing = editing ?? deepLinked ?? null;
  const closeEditing = () => {
    setEditing(null);
    if (id) {
      setDismissedId(id);
      void navigate(`/p/${project}/providers`, { replace: true });
    }
  };

  if (tab === "outbound" && providers.isError) return <ErrorState error={providers.error} retry={() => void providers.refetch()} />;
  if (tab === "outbound" && !providers.data) return <Loading rows={4} />;

  return (
    <>
      <PageHead
        title={t("Providers")}
        sub={tab === "inbound"
          ? t("Ways mail enters this project. Credentials are encrypted at rest and write-only; a push source's token is shown once.")
          : t("Outbound transports a domain can select. Credentials are encrypted at rest and write-only - herald never shows them again.")}
        actions={tab === "inbound" ? (
          <>
            <CurlButton path="/v1/inbound-sources" />
            <Button onClick={() => setCreatingInbound(true)} data-testid="open-create-inbound-source"><Plus />{t("Add inbound source")}</Button>
          </>
        ) : (
          <>
            <CurlButton path="/v1/providers" />
            <Button onClick={() => setCreating(true)} data-testid="open-create-provider"><Plus />{t("Add provider")}</Button>
          </>
        )}
      />
      <Tabs
        label={t("Provider direction")}
        idPrefix="provider-direction"
        value={tab}
        onChange={(next) => setSearchParams(next === "inbound" ? { tab: "inbound" } : {})}
        tabs={[
          { value: "outbound", label: t("Outbound") },
          { value: "inbound", label: t("Inbound") },
        ]}
      />
      <div role="tabpanel" id={`provider-direction-panel-${tab}`} aria-labelledby={`provider-direction-${tab}`}>
      {tab === "inbound" ? (
        <InboundSourcesTab domains={domainList} creating={creatingInbound} onCloseCreating={() => setCreatingInbound(false)} />
      ) : list.length === 0 ? (
        <Empty title={t("No providers yet")} action={<Button onClick={() => setCreating(true)}><Plus />{t("Add provider")}</Button>}>
          {t("Domains without a selection still send through the instance provider from the environment. Add a provider row to give a domain its own SES, SMTP, Postmark or SendGrid credentials.")}
        </Empty>
      ) : (
        <section className="section" aria-labelledby="providers-heading">
          <div className="section-head">
            <h2 id="providers-heading">{t("Providers")}</h2>
            <span className="meta">{tn(list.length, "{count} configured")}</span>
          </div>
          <table className="table table-stack" aria-label={t("Providers")} data-testid="providers-table">
            <colgroup>
              <col />
              <col style={{ width: 90 }} />
              <col style={{ width: 180 }} />
              <col style={{ width: 100 }} />
              <col style={{ width: 150 }} />
              <col style={{ width: 80 }} />
              <col style={{ width: 270 }} />
            </colgroup>
            <thead>
              <tr>
                <th scope="col">{t("Provider")}</th>
                <th scope="col">{t("Type")}</th>
                <th scope="col" data-sm="hide">{t("Routing")}</th>
                <th scope="col" data-sm="hide">{t("Credentials")}</th>
                <th scope="col" data-sm="hide">{t("Used by")}</th>
                <th scope="col" data-sm="hide">{t("Updated")}</th>
                <th scope="col" className="num" data-sm="end"><span className="sr-only">{t("Actions")}</span></th>
              </tr>
            </thead>
            <tbody>
              {list.map((p) => {
                const users = usedBy(p.id);
                return (
                  <tr key={p.id} data-testid="provider-row">
                    <td>
                      <div className="two">
                        <span>{p.name}</span>
                        <span className="s mono" title={p.id}>{p.id}</span>
                      </div>
                    </td>
                    <td><span className="tag">{p.type.toUpperCase()}</span></td>
                    <td className="mono subtle" data-sm="hide">{routingSummary(p)}</td>
                    <td data-sm="hide">{p.credentials_set ? <span className="tag">{t("Set")}</span> : <span className="subtle">{t("Not set")}</span>}</td>
                    <td data-sm="hide">{users.length > 0 ? users.join(", ") : <span className="subtle">{t("Not selected")}</span>}</td>
                    <td className="subtle" data-sm="hide" title={p.updated_at}>{formatRelative(p.updated_at)}</td>
                    <td className="num provider-actions" data-sm="end">
                      <span className="flex justify-end gap-2">
                        <Button variant="secondary" size="sm" onClick={() => runTest(p)} disabled={testingId === p.id} data-testid={`test-connection-${p.id}`}><PlugZap />{t("Test")}</Button>
                        <Button variant="ghost" size="icon-sm" aria-label={t("Edit")} title={t("Edit")} onClick={() => setEditing(p)} data-testid={`edit-${p.id}`}><Pencil /></Button>
                        <Button variant="ghost" size="icon-sm" className="act-danger" aria-label={t("Delete")} title={t("Delete")} onClick={() => setDeleting(p)} data-testid={`delete-${p.id}`}><Trash2 /></Button>
                      </span>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
          <div className="list-foot">
            <span>{t("A domain selects its provider on the ")}<Link className="link" to={`/p/${project}/domains`}>{t("Domains")}</Link>{t(" screen. Without a selection it uses the instance provider.")}</span>
          </div>
        </section>
      )}
      {tab === "outbound" && list.length > 0 && <ProviderHealthSection />}
      {tab === "outbound" && <DirectWarmupSection />}
      </div>
      {creating && <ProviderDialog key="new" provider={null} open={creating} onClose={() => setCreating(false)} />}
      {activeEditing && <ProviderDialog key={activeEditing.id} provider={activeEditing} open onClose={closeEditing} />}
      <DeleteProviderDialog provider={deleting} usedBy={deleting ? usedBy(deleting.id) : []} onClose={() => setDeleting(null)} />
    </>
  );
}
