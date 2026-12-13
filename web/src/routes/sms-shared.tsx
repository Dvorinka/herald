import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState, type FormEvent } from "react";
import { toast } from "sonner";

import { useMe } from "@/api/queries";
import { Status } from "@/components/brand/marks";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { ApiError } from "@/api/client";
import { t, tText, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";
import {
  createSmsMessage,
  listSmsInbound,
  listSmsMessages,
  listSmsSenders,
  smsRoleAllows,
  type SmsInboundAction,
  type SmsMessage,
  type SmsMessageStatus,
  type SmsSender,
} from "@/lib/sms";

export function useSmsSenders() {
  const project = useProject();
  return useQuery({
    queryKey: ["sms-senders", project],
    queryFn: () => listSmsSenders(project),
    staleTime: 10_000,
  });
}

export function useSmsMessages(filters: { status?: string; senderId?: string; to?: string }) {
  const project = useProject();
  return useQuery({
    queryKey: ["sms-messages", project, filters.status ?? "", filters.senderId ?? "", filters.to ?? ""],
    queryFn: () => listSmsMessages(project, { status: filters.status, sender_id: filters.senderId, to: filters.to, limit: 50 }),
    staleTime: 5_000,
  });
}

export function useSmsInbound(filters: { senderId?: string; fromNumber?: string; action?: string }) {
  const project = useProject();
  return useQuery({
    queryKey: ["sms-inbound", project, filters.senderId ?? "", filters.fromNumber ?? "", filters.action ?? ""],
    queryFn: () => listSmsInbound(project, { sender_id: filters.senderId, from_number: filters.fromNumber, action: filters.action, limit: 50 }),
    staleTime: 5_000,
  });
}

export const SMS_INBOUND_ACTIONS: { value: SmsInboundAction; label: string; status: string }[] = [
  { value: "opt_out", label: "Opted out", status: "suppressed" },
  { value: "opt_in", label: "Opted in", status: "ok" },
  { value: "ignored", label: "Ignored", status: "received" },
];

export function SmsInboundActionWord({ action }: { action: string }) {
  useLocale();
  const found = SMS_INBOUND_ACTIONS.find((a) => a.value === action);
  return <Status status={found?.status ?? "received"}>{found ? tText(found.label) : action}</Status>;
}

/** The signed-in user's role in this project (session auth knows roles, not key scopes). */
export function useProjectRole(): string | undefined {
  const project = useProject();
  const me = useMe();
  return me.data?.projects.find((p) => p.slug === project)?.role;
}

export function canSendSms(role: string | undefined): boolean {
  return smsRoleAllows(role, "send");
}

export function canAdminSms(role: string | undefined): boolean {
  return smsRoleAllows(role, "admin");
}

export const SMS_STATUSES: { value: SmsMessageStatus; label: string }[] = [
  { value: "queued", label: "Queued" },
  { value: "sending", label: "Sending" },
  { value: "sent", label: "Sent" },
  { value: "delivered", label: "Delivered" },
  { value: "failed", label: "Failed" },
  { value: "suppressed", label: "Suppressed" },
  { value: "canceled", label: "Cancelled" },
];

export function SmsStatusWord({ status }: { status: string }) {
  useLocale();
  const label = SMS_STATUSES.find((s) => s.value === status)?.label ?? status;
  return <Status status={status === "canceled" ? "canceled" : status}>{tText(label)}</Status>;
}

export function senderName(senders: SmsSender[], id: string | null): string {
  if (!id) return t("Automatic");
  return senders.find((s) => s.id === id)?.name ?? id;
}

export function errorText(err: unknown): string {
  return err instanceof ApiError ? `${err.message} (${err.code})` : t("The request failed.");
}

/** Send an SMS: number, body, and which sender carries it. */
export function SendSmsDialog({
  open,
  onOpenChange,
  senders,
  onSent,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  senders: SmsSender[];
  onSent?: (m: SmsMessage) => void;
}) {
  useLocale();
  const project = useProject();
  const qc = useQueryClient();
  const enabled = senders.filter((s) => s.enabled);
  const [to, setTo] = useState("");
  const [body, setBody] = useState("");
  const [senderId, setSenderId] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const reset = () => {
    setTo("");
    setBody("");
    setSenderId("");
    setError(null);
  };
  const close = (next: boolean) => {
    onOpenChange(next);
    if (!next) reset();
  };
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    setBusy(true);
    try {
      const created = await createSmsMessage(project, {
        to: to.trim(),
        body,
        ...(senderId ? { senderId } : {}),
      });
      void qc.invalidateQueries({ queryKey: ["sms-messages", project] });
      toast.success(t("SMS queued"), { description: `${created.to} · ${created.status}` });
      onSent?.(created);
      close(false);
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog open={open} onOpenChange={close}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-lg" data-testid="send-sms-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Send SMS")}</DialogTitle>
          <DialogDescription>{t("herald hands the message to the chosen sender. Android devices send it from the phone's own number.")}</DialogDescription>
        </DialogHeader>
        <form className="grid gap-4" onSubmit={(e) => void submit(e)}>
          <div className="field">
            <Label htmlFor="sms-to">{t("To (phone number)")}</Label>
            <Input
              id="sms-to"
              required
              value={to}
              onChange={(e) => setTo(e.target.value)}
              placeholder="+420 777 000 111"
              data-testid="sms-to"
            />
          </div>
          <div className="field">
            <Label htmlFor="sms-body">{t("Message")}</Label>
            <Textarea
              id="sms-body"
              required
              value={body}
              onChange={(e) => setBody(e.target.value)}
              rows={4}
              data-testid="sms-body"
            />
          </div>
          <div className="field">
            <Label htmlFor="sms-sender">{t("Sender")}</Label>
            <select
              id="sms-sender"
              className="h-9 rounded-md border border-border bg-bg px-3 text-sm"
              value={senderId}
              onChange={(e) => setSenderId(e.target.value)}
              data-testid="sms-sender-select"
            >
              <option value="">{t("Automatic (first enabled sender)")}</option>
              {enabled.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.name} ({s.kind}
                  {s.from_number ? ` · ${s.from_number}` : ""})
                </option>
              ))}
            </select>
            {enabled.length === 0 && (
              <p className="field-help">{t("No enabled SMS sender yet. Add one under SMS → Senders.")}</p>
            )}
          </div>
          {error && (
            <p className="text-sm text-gules-text" role="alert" data-testid="send-sms-error">{error}</p>
          )}
          <DialogFooter>
            <Button type="button" variant="secondary" onClick={() => close(false)}>{t("Cancel")}</Button>
            <Button type="submit" disabled={busy || enabled.length === 0} data-testid="send-sms-submit">
              {busy ? t("Sending…") : t("Send SMS")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

/** The android enrollment token, shown once (ui.md §2.6): copy + stored checkbox. */
export function SmsTokenDialog({
  open,
  onOpenChange,
  token,
  senderNameLabel,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  token: string;
  senderNameLabel: string;
}) {
  useLocale();
  const [stored, setStored] = useState(false);
  const [copied, setCopied] = useState(false);
  const origin = typeof window !== "undefined" ? window.location.origin : "";
  const snippet = [
    `${t("Server URL")}: ${origin}`,
    `${t("Device token")}: ${token}`,
    t("1. Install the herald SMS agent app on the phone."),
    t("2. Paste the server URL and this token, then press Start polling."),
    t("3. Grant the SMS and notification permissions."),
  ].join("\n");
  const copy = () => {
    void navigator.clipboard.writeText(token).then(() => {
      setCopied(true);
      toast.success(t("Device token copied"));
    });
  };
  const close = (next: boolean) => {
    if (!next && !stored) return;
    onOpenChange(next);
    if (!next) {
      setStored(false);
      setCopied(false);
    }
  };
  return (
    <Dialog open={open} onOpenChange={close}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-lg" data-testid="sms-token-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Device token for {name}", { name: senderNameLabel })}</DialogTitle>
          <DialogDescription>
            {t("This token is shown once. Paste it into the herald SMS agent app on the device; herald will not show it again. Rotating the token is the way back if it is lost.")}
          </DialogDescription>
        </DialogHeader>
        <div className="grid gap-3">
          <div className="flex items-center gap-2">
            <code className="min-w-0 flex-1 truncate rounded-md bg-bg-sunken px-3 py-2 font-mono text-sm" data-testid="sms-token-value">
              {token}
            </code>
            <Button type="button" variant="secondary" size="sm" onClick={copy} data-testid="sms-token-copy">
              {copied ? t("Copied") : t("Copy")}
            </Button>
          </div>
          <pre className="overflow-x-auto whitespace-pre-wrap rounded-md bg-bg-sunken p-3 font-mono text-xs" data-testid="sms-enrollment-snippet">
            {snippet}
          </pre>
          <label className="flex items-center gap-2 text-sm">
            <input
              type="checkbox"
              className="size-4 accent-current"
              checked={stored}
              onChange={(e) => setStored(e.target.checked)}
              data-testid="sms-token-stored"
            />
            {t("I have stored this token")}
          </label>
        </div>
        <DialogFooter>
          <Button disabled={!stored} onClick={() => close(false)} data-testid="sms-token-done">
            {t("Done")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
