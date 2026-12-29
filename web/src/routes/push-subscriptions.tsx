import { BellPlus, Globe, Smartphone, Trash2 } from "lucide-react";
import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";

import { CopyButton } from "@/components/brand/copy-button";
import { Status } from "@/components/brand/marks";
import { Mix } from "@/components/brand/mix";
import { CurlButton, Empty, ErrorState, Loading, PageHead } from "@/components/common";
import { UnitCard } from "@/components/unit-card";
import { Button } from "@/components/ui/button";
import { formatRelative } from "@/lib/format";
import { t, tn, useLocale } from "@/lib/i18n";
import { deletePushSubscription, endpointHost, senderKindLabel, subscribeThisBrowser } from "@/lib/push";
import { useProject } from "@/lib/project";
import { canWritePush, errorText, useProjectRole, usePushSenders, usePushSubscriptions } from "./push-shared";

export default function PushSubscriptions() {
  useLocale();
  const project = useProject();
  const qc = useQueryClient();
  const role = useProjectRole();
  const canWrite = canWritePush(role);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [deleting, setDeleting] = useState("");
  const subs = usePushSubscriptions();
  const rows = subs.data?.data ?? [];
  const senders = usePushSenders();
  const senderRows = senders.data?.data ?? [];

  const activeCount = rows.filter((s) => s.status !== "gone").length;
  const goneCount = rows.length - activeCount;
  const byKind = new Map<string, number>();
  for (const s of rows) {
    const kind = senderKindLabel(s, senderRows);
    byKind.set(kind, (byKind.get(kind) ?? 0) + 1);
  }

  const enableHere = async () => {
    setError(null);
    setBusy(true);
    try {
      const created = await subscribeThisBrowser(project);
      void qc.invalidateQueries({ queryKey: ["push-subscriptions", project] });
      toast.success(t("Notifications enabled on this browser"), { description: endpointHost(created.endpoint) });
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  const remove = async (id: string) => {
    setDeleting(id);
    try {
      await deletePushSubscription(project, id);
      void qc.invalidateQueries({ queryKey: ["push-subscriptions", project] });
    } catch (err) {
      setError(errorText(err));
    } finally {
      setDeleting("");
    }
  };

  return (
    <div className="grid gap-5">
      <PageHead
        title={t("Push subscriptions")}
        sub={t("Browser and mobile tokens herald can reach. Gone endpoints stop receiving sends until the device re-registers.")}
        actions={
          <>
            <CurlButton path="/v1/push/subscriptions" />
            <Button disabled={!canWrite || busy} onClick={() => void enableHere()} data-testid="enable-push-here">
              <BellPlus className="size-4" /> {t("Enable notifications on this browser")}
            </Button>
          </>
        }
      />
      {!canWrite && (
        <p className="text-sm text-fg-subtle" data-testid="push-write-scope-note">
          {t("Managing push subscriptions needs the push:write scope (or a non-viewer project role).")}
        </p>
      )}
      {error && <p className="text-sm text-gules-text" role="alert" data-testid="push-subscription-error">{error}</p>}

      {subs.isError ? (
        <ErrorState error={subs.error} retry={() => void subs.refetch()} />
      ) : subs.isPending ? (
        <Loading rows={5} />
      ) : rows.length === 0 ? (
        <Empty
          title={t("No push subscriptions yet")}
          action={canWrite ? <Button onClick={() => void enableHere()} disabled={busy} data-testid="enable-push-here-empty"><BellPlus className="size-4" /> {t("Enable notifications on this browser")}</Button> : undefined}
        >
          {t("Enable notifications on a browser, or register a subscription with POST /v1/push/subscriptions.")}
        </Empty>
      ) : (
        <>
          <div className="mixes">
            <Mix
              title={t("Subscription health")}
              parts={[
                { label: t("Active"), value: activeCount, tincture: "vert" },
                { label: t("Gone"), value: goneCount, tincture: "argent" },
              ]}
            />
            <Mix
              title={t("By push transport")}
              parts={[...byKind.entries()].map(([label, value]) => ({ label, value }))}
            />
          </div>
          <section className="section" aria-labelledby="push-subs-heading">
            <div className="section-head">
              <h2 id="push-subs-heading">{t("Registered devices")}</h2>
              <span className="meta">{tn(rows.length, "{count} shown")}</span>
            </div>
            <ul className="units" aria-label={t("Push subscriptions")} data-testid="push-subscriptions-table">
              {rows.map((s) => {
                const kind = senderKindLabel(s, senderRows);
                const mobile = kind === "FCM" || kind === "APNs";
                const gone = s.status === "gone";
                return (
                  <UnitCard
                    key={s.id}
                    testId="push-subscription-row"
                    icon={mobile ? <Smartphone /> : <Globe />}
                    name={s.user_agent ?? endpointHost(s.endpoint)}
                    kind={kind}
                    figure={endpointHost(s.endpoint)}
                    id={s.endpoint}
                    off={gone}
                    state={<Status status={gone ? "expired" : "ok"}>{gone ? t("Gone") : t("Active")}</Status>}
                    facts={[
                      { k: t("Created"), v: formatRelative(s.created_at), title: s.created_at },
                      { k: t("Last used"), v: s.last_used_at ? formatRelative(s.last_used_at) : t("Never used"), title: s.last_used_at ?? undefined },
                    ]}
                    acts={
                      <span className="acts">
                        <CopyButton value={s.endpoint} label={t("Copy endpoint")} />
                        <Button variant="ghost" size="icon-sm" className="act-danger" aria-label={t("Delete")} disabled={!canWrite || deleting === s.id} onClick={() => void remove(s.id)} data-testid={`push-delete-${s.id}`}><Trash2 /></Button>
                      </span>
                    }
                  />
                );
              })}
            </ul>
          </section>
        </>
      )}
    </div>
  );
}
