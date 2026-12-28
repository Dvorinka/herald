import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Bell } from "lucide-react";
import { useState } from "react";
import { useParams } from "react-router";

import { CopyButton } from "@/components/brand/copy-button";
import { Journey, Notice, type JourneyStep } from "@/components/brand/devices";
import { CurlButton, ErrorState, Loading, PageHead } from "@/components/common";
import { Crumb } from "@/components/detail";
import { Button } from "@/components/ui/button";
import { formatRelative, formatTime } from "@/lib/format";
import { t, tn, useLocale } from "@/lib/i18n";
import { done, end, pend } from "@/lib/journey";
import { useFirstTime } from "@/lib/motion";
import { cancelPushMessage, getPushMessage } from "@/lib/push";
import { useProject } from "@/lib/project";
import { statusOf } from "@/lib/status";
import { canSendPush, errorText, useProjectRole, type PushMessage } from "./push-shared";

function pushJourney(m: PushMessage): JourneyStep[] {
  const queued = done("q", t("Queued"), "ok", formatTime(m.created_at));
  const sending = m.attempts > 0 ? done("s", t("Sending"), "sending", tn(m.attempts, "{count} attempt")) : pend("s", t("Sending"));
  if (m.status === "failed") return [queued, sending, end("e", t("Failed"), "failed", "gules", formatTime(m.updated_at))];
  if (m.status === "canceled") return [queued, end("e", t("Cancelled"), "canceled", "argent", formatTime(m.updated_at))];
  return [queued, sending, m.sent_at ? done("e", t("Sent"), "delivered", formatTime(m.sent_at)) : pend("e", t("Sent"))];
}

export default function PushMessageDetail() {
  useLocale();
  const project = useProject();
  const { id = "" } = useParams();
  const qc = useQueryClient();
  const role = useProjectRole();
  const canSend = canSendPush(role);
  const play = useFirstTime(`push-${id}`);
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
      <PageHead
        title={m.title}
        eyebrow={
          <>
            <Crumb to={`/p/${project}/push`} label={t("Push notifications")} id={m.id} testId="push-back" />
            <span className={`pill t-${statusOf(m.status).tincture}`}>{statusOf(m.status).label}</span>
          </>
        }
        sub={<div className="head-meta"><span>{t("Created")} <b title={m.created_at}>{formatRelative(m.created_at)}</b></span></div>}
        actions={
          <>
            <CurlButton path={`/v1/push/messages/${m.id}`} />
            {canSend && m.status === "queued" && (
              <Button variant="danger" disabled={busy} onClick={() => void cancel()} data-testid="push-cancel">
                {t("Cancel")}
              </Button>
            )}
          </>
        }
      />
      <Journey steps={pushJourney(m)} play={play} />
      {error && <p className="text-sm text-gules-text" role="alert" data-testid="push-cancel-error">{error}</p>}
      {m.last_error && (
        <div role="alert" data-testid="push-last-error">
          <Notice tincture="gules" status="failed" title={t("Sending failed")}>{m.last_error}</Notice>
        </div>
      )}
      <div className="grid-2">
        <section className="card" aria-label={t("Message")} data-testid="push-detail">
          <div className="card-head"><h2>{t("Message")}</h2><span className="meta">{t("As it appears on the device")}</span></div>
          <div className="sheet-of-dots">
            <div className="push-card">
              <span className="push-app" aria-hidden="true"><Bell /></span>
              <div className="min-w-0">
                <div className="push-t"><b>{m.title}</b><time title={m.created_at}>{formatRelative(m.sent_at ?? m.created_at)}</time></div>
                <p data-testid="push-body-text">{m.body}</p>
                {m.url && <a className="link break-all" href={m.url} target="_blank" rel="noreferrer">{m.url}</a>}
              </div>
            </div>
          </div>
        </section>
        <aside className="card card-sunken" aria-label={t("Details")} data-testid="push-facts">
          <div className="card-head"><h2>{t("Details")}</h2></div>
          <dl className="dl">
            <dt>{t("Subscription")}</dt>
            <dd><span className="mono trunc">{m.subscription_id ?? "-"}</span>{m.subscription_id && <CopyButton value={m.subscription_id} label={t("Copy id")} />}</dd>
            <dt>{t("Sender")}</dt>
            <dd><span className={m.sender_id ? "mono trunc" : "trunc"}>{m.sender_id ?? t("WebPush (instance)")}</span></dd>
            <dt>{t("Attempts")}</dt>
            <dd className="tabular">{m.attempts}</dd>
            {m.sent_at && <><dt>{t("Sent at")}</dt><dd title={m.sent_at}>{formatRelative(m.sent_at)}</dd></>}
            {m.provider_message_id && <><dt>{t("Push service ID")}</dt><dd><span className="mono trunc">{m.provider_message_id}</span><CopyButton value={m.provider_message_id} label={t("Copy id")} /></dd></>}
          </dl>
        </aside>
      </div>
    </div>
  );
}
