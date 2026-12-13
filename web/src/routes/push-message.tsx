import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Link, useParams } from "react-router";

import { ErrorState, Loading } from "@/components/common";
import { Button } from "@/components/ui/button";
import { formatRelative } from "@/lib/format";
import { t, useLocale } from "@/lib/i18n";
import { cancelPushMessage, getPushMessage } from "@/lib/push";
import { useProject } from "@/lib/project";
import { PushStatusWord, canSendPush, errorText, useProjectRole } from "./push-shared";

export default function PushMessageDetail() {
  useLocale();
  const project = useProject();
  const { id = "" } = useParams();
  const qc = useQueryClient();
  const role = useProjectRole();
  const canSend = canSendPush(role);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const query = useQuery({
    queryKey: ["push-message", project, id],
    queryFn: () => getPushMessage(project, id),
    enabled: id !== "",
  });
  const m = query.data;

  const cancel = async () => {
    setError(null);
    setBusy(true);
    try {
      await cancelPushMessage(project, id);
      void qc.invalidateQueries({ queryKey: ["push-message", project, id] });
      void qc.invalidateQueries({ queryKey: ["push-messages", project] });
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  if (query.isPending) return <Loading rows={4} />;
  if (query.isError || !m) return <ErrorState error={query.error} retry={() => void query.refetch()} />;

  return (
    <div className="grid gap-5">
      <div className="flex flex-wrap items-center gap-3">
        <Link className="link" to={`/p/${project}/push`} data-testid="push-back">{t("Push notifications")}</Link>
        <PushStatusWord status={m.status} />
        {canSend && m.status === "queued" && (
          <Button variant="danger" size="sm" disabled={busy} onClick={() => void cancel()} data-testid="push-cancel">
            {t("Cancel")}
          </Button>
        )}
      </div>
      {error && <p className="text-sm text-gules-text" role="alert" data-testid="push-cancel-error">{error}</p>}
      {m.last_error && <div className="notice t-gules" role="alert" data-testid="push-last-error">{m.last_error}</div>}
      <div className="card grid gap-2 p-5 text-sm" data-testid="push-detail">
        <h2 className="text-base font-semibold">{m.title}</h2>
        <p className="whitespace-pre-wrap" data-testid="push-body-text">{m.body}</p>
        {m.url && <p><span className="text-fg-subtle">{t("Link")}:</span> {m.url}</p>}
      </div>
      <dl className="card grid gap-2 p-5 text-sm" data-testid="push-facts">
        <div className="flex justify-between gap-4"><dt className="text-fg-subtle">{t("Subscription")}</dt><dd className="font-mono">{m.subscription_id ?? "—"}</dd></div>
        <div className="flex justify-between gap-4"><dt className="text-fg-subtle">{t("Sender")}</dt><dd className="font-mono">{m.sender_id ?? t("WebPush (instance)")}</dd></div>
        <div className="flex justify-between gap-4"><dt className="text-fg-subtle">{t("Attempts")}</dt><dd>{m.attempts}</dd></div>
        <div className="flex justify-between gap-4"><dt className="text-fg-subtle">{t("Created")}</dt><dd title={m.created_at}>{formatRelative(m.created_at)}</dd></div>
        {m.sent_at && <div className="flex justify-between gap-4"><dt className="text-fg-subtle">{t("Sent at")}</dt><dd title={m.sent_at}>{formatRelative(m.sent_at)}</dd></div>}
        {m.provider_message_id && <div className="flex justify-between gap-4"><dt className="text-fg-subtle">{t("Push service ID")}</dt><dd className="font-mono">{m.provider_message_id}</dd></div>}
      </dl>
    </div>
  );
}
