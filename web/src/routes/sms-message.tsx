import { useQuery, useQueryClient } from "@tanstack/react-query";
import { RotateCw } from "lucide-react";
import { useState } from "react";
import { useNavigate, useParams } from "react-router";
import { toast } from "sonner";

import { CopyButton } from "@/components/brand/copy-button";
import { Journey, Notice, type JourneyStep } from "@/components/brand/devices";
import { Mark } from "@/components/brand/marks";
import { CurlButton, ErrorState, Loading, PageHead } from "@/components/common";
import { Crumb } from "@/components/detail";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { formatDateTime, formatRelative, formatTime } from "@/lib/format";
import { t, tn, useLocale } from "@/lib/i18n";
import { done, end, pend } from "@/lib/journey";
import { useFirstTime } from "@/lib/motion";
import { useProject } from "@/lib/project";
import { cancelSmsMessage, getSmsMessage, resendSmsMessage, type SmsMessage } from "@/lib/sms";
import { statusOf } from "@/lib/status";
import { canSendSms, errorText, senderName, useProjectRole, useSmsSenders } from "./sms-shared";

/** The journey of one text: handed over, sent, then the phone's receipt or the reason it stopped. */
function smsJourney(m: SmsMessage): JourneyStep[] {
  const first = m.status === "scheduled" ? done("q", t("Scheduled"), "scheduled") : done("q", t("Queued"), "ok", formatTime(m.created_at));
  const sending = m.attempts > 0 ? done("s", t("Sending"), "sending", tn(m.attempts, "{count} attempt")) : pend("s", t("Sending"));
  const sent = m.sent_at ? done("t", t("Sent"), "sent", formatTime(m.sent_at)) : pend("t", t("Sent"));
  switch (m.status) {
    case "delivered":
      return [first, sending, sent, done("d", t("Delivered"), "delivered", m.delivered_at ? formatTime(m.delivered_at) : undefined)];
    case "failed":
      return [first, sending, ...(m.sent_at ? [sent] : []), end("d", t("Failed"), "failed", "gules", formatTime(m.updated_at))];
    case "canceled":
      return [first, end("d", t("Cancelled"), "canceled", "argent", formatTime(m.updated_at))];
    case "suppressed":
      return [first, end("d", t("Suppressed"), "suppressed", "argent", formatTime(m.updated_at))];
    default:
      return [first, sending, sent, pend("d", t("Delivered"))];
  }
}

export default function SmsMessageDetail() {
  useLocale();
  const project = useProject();
  const { id = "" } = useParams();
  const qc = useQueryClient();
  const navigate = useNavigate();
  const role = useProjectRole();
  const senders = useSmsSenders();
  const play = useFirstTime(`sms-${id}`);
  const [confirmCancel, setConfirmCancel] = useState(false);
  const [confirmResend, setConfirmResend] = useState(false);
  const [busy, setBusy] = useState(false);
  const [cancelError, setCancelError] = useState<string | null>(null);
  const [resendError, setResendError] = useState<string | null>(null);
  const msg = useQuery({
    queryKey: ["sms-message", project, id],
    queryFn: () => getSmsMessage(project, id),
    enabled: id !== "",
  });
  if (msg.isPending) return <Loading rows={4} />;
  if (msg.isError) return <ErrorState error={msg.error} retry={() => void msg.refetch()} />;
  const m = msg.data;
  const cancellable = m.status === "queued" || m.status === "scheduled";
  const resendable = m.status === "sent" || m.status === "delivered" || m.status === "failed";
  const runResend = async () => {
    setBusy(true);
    setResendError(null);
    try {
      const fresh = await resendSmsMessage(project, m.id);
      void qc.invalidateQueries({ queryKey: ["sms-messages", project] });
      toast.success(t("Sent again"), { description: fresh.id });
      setConfirmResend(false);
      void navigate(`/p/${project}/sms/${fresh.id}`);
    } catch (err) {
      setResendError(errorText(err));
    } finally {
      setBusy(false);
    }
  };
  const runCancel = async () => {
    setBusy(true);
    setCancelError(null);
    try {
      await cancelSmsMessage(project, m.id);
      void qc.invalidateQueries({ queryKey: ["sms-message", project, id] });
      void qc.invalidateQueries({ queryKey: ["sms-messages", project] });
      toast.success(t("SMS cancelled"));
      setConfirmCancel(false);
    } catch (err) {
      setCancelError(errorText(err));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="grid gap-5">
      <PageHead
        title={m.to}
        eyebrow={
          <>
            <Crumb to={`/p/${project}/sms`} label={t("SMS")} id={m.id} testId="sms-back" />
            <span className={`pill t-${statusOf(m.status).tincture}`}>{statusOf(m.status).label}</span>
          </>
        }
        sub={
          <div className="head-meta">
            <span>{t("Sender")} <b>{senderName(senders.data?.data ?? [], m.sender_id)}</b></span>
            <span>{t("Created")} <b>{formatDateTime(m.created_at)}</b></span>
          </div>
        }
        actions={
          <>
            <CurlButton path={`/v1/sms/messages/${m.id}`} />
            {resendable && canSendSms(role) && (
              <Button variant="secondary" onClick={() => setConfirmResend(true)} data-testid="sms-resend">
                <RotateCw />
                {t("Send again")}
              </Button>
            )}
            {cancellable && canSendSms(role) && (
              <Button variant="danger" onClick={() => setConfirmCancel(true)} data-testid="sms-cancel">
                {t("Cancel")}
              </Button>
            )}
          </>
        }
      />
      <div data-testid="sms-timeline"><Journey steps={smsJourney(m)} play={play} /></div>

      {m.last_error && (
        <div role="alert" data-testid="sms-last-error">
          <Notice tincture="gules" status="failed" title={t("Sending failed")}>
            {m.last_error} {t("{count} attempt(s) so far.", { count: m.attempts })}
          </Notice>
        </div>
      )}

      <div className="grid-2">
        <section className="card" aria-label={t("Message")}>
          <div className="card-head">
            <h2>{t("Message")}</h2>
            <span className="meta">{tn([...m.body].length, "{count} character")}</span>
          </div>
          <div className="sheet-of-dots">
            <div className={`msg out ${m.status === "failed" ? "fail" : m.status === "canceled" || m.status === "suppressed" ? "dead" : ""}`}>
              <p className="say" data-testid="sms-body-text">{m.body}</p>
              {m.media_urls && m.media_urls.length > 0 && (
                <div className="under" data-testid="sms-media-links">
                  <span>{t("Attachments")}</span>
                  {m.media_urls.map((u) => (
                    <a key={u} className="font-mono break-all" href={u} target="_blank" rel="noreferrer">{u}</a>
                  ))}
                </div>
              )}
              <span className="under"><Mark status={m.status} label="" />{statusOf(m.status).label} · {formatRelative(m.delivered_at ?? m.sent_at ?? m.updated_at)}</span>
            </div>
          </div>
        </section>
        <aside className="card card-sunken" aria-label={t("Details")} data-testid="sms-facts">
          <div className="card-head"><h2>{t("Details")}</h2></div>
          <dl className="dl">
            <dt>{t("Attempts")}</dt>
            <dd className="tabular">{m.attempts}</dd>
            <dt>{t("Sent at")}</dt>
            <dd>{m.sent_at ? formatDateTime(m.sent_at) : "-"}</dd>
            <dt>{t("Delivered at")}</dt>
            <dd>{m.delivered_at ? formatDateTime(m.delivered_at) : "-"}</dd>
            <dt>{t("Updated")}</dt>
            <dd>{formatDateTime(m.updated_at)}</dd>
            <dt>{t("Provider message id")}</dt>
            <dd>{m.provider_message_id ? <><span className="mono trunc">{m.provider_message_id}</span><CopyButton value={m.provider_message_id} label={t("Copy id")} /></> : "-"}</dd>
          </dl>
        </aside>
      </div>

      <Dialog open={confirmCancel} onOpenChange={setConfirmCancel}>
        <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="sms-cancel-dialog">
          <DialogHeader>
            <DialogTitle className="text-lg font-semibold">{t("Cancel this SMS?")}</DialogTitle>
            <DialogDescription>{t("A queued or scheduled message that has not been handed to a sender yet will not be sent.")}</DialogDescription>
          </DialogHeader>
          {cancelError && <p className="text-sm text-gules-text" role="alert" data-testid="sms-cancel-error">{cancelError}</p>}
          <DialogFooter>
            <Button variant="secondary" onClick={() => setConfirmCancel(false)}>{t("Keep it")}</Button>
            <Button variant="danger" disabled={busy} onClick={() => void runCancel()} data-testid="sms-cancel-confirm">
              {t("Cancel SMS")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog open={confirmResend} onOpenChange={setConfirmResend}>
        <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="sms-resend-dialog">
          <DialogHeader>
            <DialogTitle className="text-lg font-semibold">{t("Send this SMS again?")}</DialogTitle>
            <DialogDescription>{t("herald creates a new SMS to {to} with the same content. Suppressed numbers are still skipped.", { to: m.to })}</DialogDescription>
          </DialogHeader>
          {resendError && <p className="text-sm text-gules-text" role="alert" data-testid="sms-resend-error">{resendError}</p>}
          <DialogFooter>
            <Button variant="secondary" onClick={() => setConfirmResend(false)}>{t("Cancel")}</Button>
            <Button disabled={busy} onClick={() => void runResend()} data-testid="sms-resend-confirm">
              {busy ? t("Sending") : t("Send again")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
