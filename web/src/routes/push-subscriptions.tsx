import { BellPlus, Trash2 } from "lucide-react";
import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";

import { Status } from "@/components/brand/marks";
import { Empty, ErrorState, Loading, PageHead } from "@/components/common";
import { Button } from "@/components/ui/button";
import { formatRelative } from "@/lib/format";
import { t, useLocale } from "@/lib/i18n";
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
        sub={t("Browser and device subscriptions herald can notify through their push service.")}
        actions={
          <Button disabled={!canWrite || busy} onClick={() => void enableHere()} data-testid="enable-push-here">
            <BellPlus className="size-4" /> {t("Enable notifications on this browser")}
          </Button>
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
        <div className="card card-flush overflow-hidden">
          <table className="table table-stack" aria-label={t("Push subscriptions")} data-testid="push-subscriptions-table">
            <colgroup>
              <col style={{ width: 230 }} />
              <col style={{ width: 170 }} />
              <col />
              <col style={{ width: 110 }} />
              <col style={{ width: 120 }} />
              <col style={{ width: 120 }} />
              <col style={{ width: 64 }} />
            </colgroup>
            <thead>
              <tr>
                <th>{t("Push service")}</th>
                <th>{t("Sender")}</th>
                <th>{t("Browser")}</th>
                <th>{t("Status")}</th>
                <th>{t("Created")}</th>
                <th>{t("Last used")}</th>
                <th aria-label={t("Actions")} />
              </tr>
            </thead>
            <tbody>
              {rows.map((s) => (
                <tr key={s.id} data-testid="push-subscription-row">
                  <td className="truncate font-medium" title={endpointHost(s.endpoint)}>{endpointHost(s.endpoint)}</td>
                  <td>{senderKindLabel(s, senderRows)}</td>
                  <td className="truncate" title={s.user_agent ?? undefined}>{s.user_agent ?? "-"}</td>
                  <td><Status status={s.status === "gone" ? "expired" : "ok"}>{s.status === "gone" ? t("Gone") : t("Active")}</Status></td>
                  <td title={s.created_at}>{formatRelative(s.created_at)}</td>
                  <td title={s.last_used_at ?? ""}>{s.last_used_at ? formatRelative(s.last_used_at) : "-"}</td>
                  <td className="num">
                    <Button variant="ghost" size="icon-sm" className="act-danger" aria-label={t("Delete")} disabled={!canWrite || deleting === s.id} onClick={() => void remove(s.id)} data-testid={`push-delete-${s.id}`}><Trash2 /></Button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}
