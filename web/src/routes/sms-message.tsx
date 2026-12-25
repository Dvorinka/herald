import { useQuery, useQueryClient } from "@tanstack/react-query";
import { RotateCw } from "lucide-react";
import { useState } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { toast } from "sonner";

import { ErrorState, Loading } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { formatDateTime, formatRelative } from "@/lib/format";
import { t, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";
import { cancelSmsMessage, getSmsMessage, resendSmsMessage } from "@/lib/sms";
import { SmsStatusWord, canSendSms, errorText, senderName, useProjectRole, useSmsSenders } from "./sms-shared";

export default function SmsMessageDetail() {
  useLocale();
  const project = useProject();
  const { id = "" } = useParams();
  const qc = useQueryClient();
  const navigate = useNavigate();
  const role = useProjectRole();
  const senders = useSmsSenders();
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
  if (msg.isPending) return <div className="p-2"><Loading rows={4} /></div>;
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
  const timeline: { label: string; at: string | null; done: boolean }[] = [
    { label: t("Queued"), at: m.created_at, done: true },
    { label: t("Sending"), at: m.attempts > 0 ? m.updated_at : null, done: m.attempts > 0 },
    { label: t("Sent"), at: m.sent_at, done: m.sent_at != null },
    { label: t("Delivered"), at: m.delivered_at ?? null, done: m.status === "delivered" },
  ];
  return (
    <div className="grid gap-5">
      <nav className="text-sm text-fg-subtle">
        <Link className="link" to={`/p/${project}/sms`} data-testid="sms-back">{t("SMS")}</Link>
        {" / "}
        <span className="font-mono">{m.id}</span>
      </nav>
      <div className="flex flex-wrap items-center gap-3">
        <h1 className="text-2xl font-semibold">{m.to}</h1>
        <SmsStatusWord status={m.status} />
        {cancellable && canSendSms(role) && (
          <Button variant="danger" size="sm" onClick={() => setConfirmCancel(true)} data-testid="sms-cancel">
            {t("Cancel")}
          </Button>
        )}
        {resendable && canSendSms(role) && (
          <Button variant="secondary" size="sm" onClick={() => setConfirmResend(true)} data-testid="sms-resend" title={t("Creates a new SMS with the same content")}>
            <RotateCw />
            {t("Send again")}
          </Button>
        )}
      </div>

      {m.last_error && (
        <div className="notice t-gules" role="alert" data-testid="sms-last-error">
          <div className="title">{t("Sending failed")}</div>
          <div className="text">{m.last_error}</div>
          <div className="text">{t("{count} attempt(s) so far.", { count: m.attempts })}</div>
        </div>
      )}

      <div className="card grid gap-4">
        <h2 className="text-base font-semibold">{t("Message")}</h2>
        <p className="whitespace-pre-wrap" data-testid="sms-body-text">{m.body}</p>
        {m.media_urls && m.media_urls.length > 0 && (
          <div className="grid gap-1" data-testid="sms-media-links">
            <span className="text-sm text-fg-subtle">{t("Attachments")}</span>
            {m.media_urls.map((u) => (
              <a key={u} className="link font-mono text-sm break-all" href={u} target="_blank" rel="noreferrer">{u}</a>
            ))}
          </div>
        )}
      </div>

      <div className="card grid gap-4">
        <h2 className="text-base font-semibold">{t("Timeline")}</h2>
        <ol className="grid gap-3" data-testid="sms-timeline">
          {timeline.map((step) => (
            <li key={step.label} className="flex items-baseline gap-3">
              <span aria-hidden>{step.done ? "●" : "○"}</span>
              <span className={step.done ? "" : "text-fg-subtle"}>{step.label}</span>
              {step.at && <span className="text-sm text-fg-subtle">{formatRelative(step.at)} · {formatDateTime(step.at)}</span>}
            </li>
          ))}
          {m.status === "failed" && (
            <li className="flex items-baseline gap-3">
              <span aria-hidden>●</span>
              <span>{t("Failed")}</span>
              <span className="text-sm text-fg-subtle">{m.last_error ?? ""}</span>
            </li>
          )}
          {m.status === "canceled" && (
            <li className="flex items-baseline gap-3">
              <span aria-hidden>●</span>
              <span>{t("Cancelled")}</span>
              <span className="text-sm text-fg-subtle">{formatRelative(m.updated_at)}</span>
            </li>
          )}
        </ol>
      </div>

      <div className="card grid gap-2 text-sm" data-testid="sms-facts">
        <div className="flex justify-between gap-4"><span className="text-fg-subtle">{t("Sender")}</span><span>{senderName(senders.data?.data ?? [], m.sender_id)}</span></div>
        <div className="flex justify-between gap-4"><span className="text-fg-subtle">{t("Attempts")}</span><span>{m.attempts}</span></div>
        <div className="flex justify-between gap-4"><span className="text-fg-subtle">{t("Provider message id")}</span><span className="font-mono">{m.provider_message_id ?? "—"}</span></div>
        <div className="flex justify-between gap-4"><span className="text-fg-subtle">{t("Created")}</span><span>{formatDateTime(m.created_at)}</span></div>
        <div className="flex justify-between gap-4"><span className="text-fg-subtle">{t("Sent at")}</span><span>{m.sent_at ? formatDateTime(m.sent_at) : "—"}</span></div>
        <div className="flex justify-between gap-4"><span className="text-fg-subtle">{t("Delivered at")}</span><span>{m.delivered_at ? formatDateTime(m.delivered_at) : "—"}</span></div>
        <div className="flex justify-between gap-4"><span className="text-fg-subtle">{t("Updated")}</span><span>{formatDateTime(m.updated_at)}</span></div>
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
