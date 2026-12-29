import { Pencil, PlugZap, Plus, Server, Trash2 } from "lucide-react";
import { useState } from "react";
import { Link, useNavigate, useParams, useSearchParams } from "react-router";
import { toast } from "sonner";

import type { Schemas } from "@/api/client";
import { useDomains } from "@/api/queries/domains";
import { useProviderHealth, useProviders, useTestProviderConnection } from "@/api/queries/providers";
import { Mark } from "@/components/brand/marks";
import { Meter } from "@/components/brand/devices";
import { DispatchMap, type MapLink, type MapNode } from "@/components/brand/dispatch-map";
import { CurlButton, Empty, ErrorState, Loading, PageHead, Tabs } from "@/components/common";
import { UnitCard } from "@/components/unit-card";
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

/** What the last day looked like for one provider. */
function HealthMeter({ h }: { h: ProviderHealth }) {
  const label = t("{ok} accepted, {failed} failed", { ok: formatNumber(h.successes_24h), failed: formatNumber(h.failures_24h) });
  return (
    <div className="unit-meter">
      <Meter label={label} parts={[{ key: "ok", label: "Accepted", value: h.successes_24h, tincture: "vert" }, { key: "fail", label: "Failed", value: h.failures_24h, tincture: "gules" }]} />
      <span>{label}</span>
    </div>
  );
}

const INSTANCE = "instance";

/** Every domain's first choice, then its fallbacks. */
function sendingLinks(domains: Schemas["Domain"][]): MapLink[] {
  return domains.flatMap((d) => {
    const chain = d.provider_chain?.length ? d.provider_chain : [d.provider_id ?? INSTANCE];
    return chain.map((to, i) => ({ from: d.id, to, fallback: i > 0 }));
  });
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
  const health = useProviderHealth();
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
  const healthOf = (pid: string) => health.data?.data.find((h) => h.provider_id === pid);
  const senders = domainList.filter((d) => d.sending);
  const links = sendingLinks(senders);
  const targets: MapNode[] = [
    ...list.map((p) => {
      const h = healthOf(p.id);
      return { id: p.id, name: p.name, note: p.type.toUpperCase(), status: !h ? "neutral" : h.status === "cooldown" ? "delayed" : h.status };
    }),
    ...(links.some((l) => l.to === INSTANCE) ? [{ id: INSTANCE, name: t("Instance provider"), note: t("from the environment"), status: "neutral" }] : []),
  ];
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
        <>
        {senders.length > 0 && <DispatchMap from={senders.map((d) => ({ id: d.id, name: d.name, note: d.status === "verified" ? t("Verified") : t("Not verified yet"), status: d.status }))} to={targets} links={links} busy={testingId} />}
        <section className="section" aria-labelledby="providers-heading">
          <div className="section-head">
            <h2 id="providers-heading">{t("Providers")}</h2>
            <span className="meta">{tn(list.length, "{count} configured")}</span>
          </div>
          <ul className="units" aria-label={t("Providers")} data-testid="providers-table">
            {list.map((p) => {
              const users = usedBy(p.id);
              const h = healthOf(p.id);
              return (
                <UnitCard
                  key={p.id} testId="provider-row" icon={<Server />} name={p.name} kind={p.type.toUpperCase()} figure={routingSummary(p)} id={p.id}
                  state={h && healthPill(h)}
                  facts={[
                    { k: t("Used by"), v: users.length > 0 ? users.join(", ") : t("Not selected") },
                    { k: t("Credentials"), v: p.credentials_set ? t("Set") : t("Not set") },
                    { k: t("Last success"), v: h?.last_success_at ? formatRelative(h.last_success_at) : t("Never"), title: h?.last_success_at ?? undefined },
                    { k: t("Last failure"), v: h?.last_failure_at ? formatRelative(h.last_failure_at) : t("Never"), title: h?.last_failure_at ?? undefined },
                  ]}
                  acts={
                    <>
                      <Button variant="secondary" size="sm" onClick={() => runTest(p)} disabled={testingId === p.id} data-testid={`test-connection-${p.id}`}><PlugZap />{t("Test")}</Button>
                      <span className="acts">
                        <Button variant="ghost" size="icon-sm" aria-label={t("Edit")} onClick={() => setEditing(p)} data-testid={`edit-${p.id}`}><Pencil /></Button>
                        <Button variant="ghost" size="icon-sm" className="act-danger" aria-label={t("Delete")} onClick={() => setDeleting(p)} data-testid={`delete-${p.id}`}><Trash2 /></Button>
                      </span>
                    </>
                  }
                >
                  {h && <HealthMeter h={h} />}
                </UnitCard>
              );
            })}
          </ul>
          <div className="list-foot">
            <span>{t("A domain selects its provider on the ")}<Link className="link" to={`/p/${project}/domains`}>{t("Domains")}</Link>{t(" screen. Without a selection it uses the instance provider.")} {t("A provider that fails transiently three times in a row cools down for five minutes; failover chains skip it meanwhile.")}</span>
          </div>
        </section>
        </>
      )}
      {tab === "outbound" && <DirectWarmupSection />}
      </div>
      {creating && <ProviderDialog key="new" provider={null} open={creating} onClose={() => setCreating(false)} />}
      {activeEditing && <ProviderDialog key={activeEditing.id} provider={activeEditing} open onClose={closeEditing} />}
      <DeleteProviderDialog provider={deleting} usedBy={deleting ? usedBy(deleting.id) : []} onClose={() => setDeleting(null)} />
    </>
  );
}
