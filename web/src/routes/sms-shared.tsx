import { DateTimeField } from "@/components/ui/date-time-field";
import { Select } from "@/components/ui/select";
import { useInfiniteQuery, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState, type FormEvent } from "react";
import { toast } from "sonner";

import { useMe } from "@/api/queries/auth";
import { CapCells } from "@/components/brand/devices";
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
  measureSmsBody,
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

/** Paged list of outbound SMS messages; `rows` flattens every loaded page. */
export function useSmsMessages(filters: { status?: string; senderId?: string; q?: string }) {
  const project = useProject();
  const query = useInfiniteQuery({
    queryKey: ["sms-messages", project, filters.status ?? "", filters.senderId ?? "", filters.q ?? ""],
    queryFn: ({ pageParam }) => listSmsMessages(project, { status: filters.status, sender_id: filters.senderId, q: filters.q, cursor: pageParam, limit: 50 }),
    // SAFETY: widens the literal undefined to the optional cursor type; the first page has no cursor.
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    staleTime: 5_000,
  });
  return { ...query, rows: query.data?.pages.flatMap((p) => p.data) ?? [] };
}

/** Paged list of inbound SMS messages; `rows` flattens every loaded page. */
export function useSmsInbound(filters: { senderId?: string; q?: string; action?: string }) {
  const project = useProject();
  const query = useInfiniteQuery({
    queryKey: ["sms-inbound", project, filters.senderId ?? "", filters.q ?? "", filters.action ?? ""],
    queryFn: ({ pageParam }) => listSmsInbound(project, { sender_id: filters.senderId, q: filters.q, action: filters.action, cursor: pageParam, limit: 50 }),
    // SAFETY: widens the literal undefined to the optional cursor type; the first page has no cursor.
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    staleTime: 5_000,
  });
  return { ...query, rows: query.data?.pages.flatMap((p) => p.data) ?? [] };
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
  { value: "scheduled", label: "Scheduled" },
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

/** Shared SMS length, encoding, and segment meter with a Unicode capacity notice. */
export function SmsMeter({ body }: { body: string }) {
  useLocale();
  const stats = measureSmsBody(body);
  const segCap = Math.max(stats.perSegment, stats.units);
  const showCap = stats.segments > 1 ? stats.segments * stats.perSegment : stats.perSegment;
  return (
    <div className="sms-meter" data-testid="sms-segment-meter">
      <div className="sms-meter-top">
        <span className="pill">{stats.encoding === "UCS-2" ? t("Unicode (UCS-2)") : "GSM-7"}</span>
        <span className={stats.overLimit ? "text-gules-text" : undefined}>
          {t("{chars} chars · {segments} segment(s)", { chars: stats.chars, segments: stats.segments })}
          {stats.units > 0 && !stats.overLimit ? ` (${stats.remaining} ${t("left")})` : ""}
        </span>
      </div>
      <CapCells used={Math.min(stats.units, segCap)} cap={showCap} n={24} />
      {stats.encoding === "UCS-2" && (
        <span className="text-xs text-fg-muted">{t("Accents or symbols switch SMS to Unicode, cutting each segment from 160 to 70 characters.")}</span>
      )}
      {stats.overLimit && (
        <span className="text-xs text-gules-text">{t("Max 1,600 characters")}</span>
      )}
    </div>
  );
}

export function senderName(senders: SmsSender[], id: string | null): string {
  if (!id) return t("Automatic");
  return senders.find((s) => s.id === id)?.name ?? id;
}

export function errorText(err: unknown): string {
  return err instanceof ApiError ? `${err.message} (${err.code})` : t("The request failed.");
}

/** Send an SMS: number, body, and which sender carries it. With `replyTo`
 *  set, recipient and sender are locked to the inbound conversation and
 *  the send carries in_reply_to so the server applies the same defaults. */
export function SendSmsDialog({
  open,
  onOpenChange,
  senders,
  onSent,
  replyTo,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  senders: SmsSender[];
  onSent?: (m: SmsMessage) => void;
  replyTo?: { id: string; from_number: string; sender_id: string | null } | null;
}) {
  useLocale();
  const project = useProject();
  const qc = useQueryClient();
  const enabled = senders.filter((s) => s.enabled);
  // Reply prefill is initial state: the caller remounts this dialog
  // (key change) for each reply, so the locked fields start correct.
  const [to, setTo] = useState(replyTo?.from_number ?? "");
  const [body, setBody] = useState("");
  const [senderId, setSenderId] = useState(replyTo?.sender_id ?? "");
  const [mediaUrls, setMediaUrls] = useState("");
  const [scheduledAt, setScheduledAt] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const smsStats = measureSmsBody(body);
  const replySender = replyTo?.sender_id ? senders.find((s) => s.id === replyTo.sender_id) : undefined;
  const reset = () => {
    setTo("");
    setBody("");
    setSenderId("");
    setMediaUrls("");
    setScheduledAt("");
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
      const urls = mediaUrls.split("\n").map((u) => u.trim()).filter((u) => u !== "");
      const created = await createSmsMessage(project, {
        to: to.trim(),
        body,
        ...(senderId ? { senderId } : {}),
        ...(replyTo ? { inReplyTo: replyTo.id } : {}),
        ...(urls.length > 0 ? { mediaUrls: urls } : {}),
        ...(scheduledAt ? { scheduledAt: new Date(scheduledAt).toISOString() } : {}),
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
          <DialogTitle className="text-lg font-semibold">{replyTo ? t("Reply to SMS") : t("Send SMS")}</DialogTitle>
          <DialogDescription>
            {replyTo
              ? t("Replying to {from} from {sender}. The recipient and sender are locked to this conversation.", { from: replyTo.from_number, sender: replySender?.name ?? replyTo.sender_id ?? "-" })
              : t("herald hands the message to the chosen sender. Android devices send it from the phone's own number.")}
          </DialogDescription>
        </DialogHeader>
        <form className="grid gap-4" onSubmit={(e) => void submit(e)}>
          <div className="field">
            <Label htmlFor="sms-to">{t("To (phone number)")}</Label>
            <Input
              id="sms-to"
              required
              value={to}
              readOnly={!!replyTo}
              onChange={(e) => setTo(e.target.value)}
              placeholder="+420 777 000 111"
              data-testid="sms-to"
            />
            {replyTo && (
              <p className="field-help" data-testid="sms-reply-to-locked">{t("Locked to the inbound sender.")}</p>
            )}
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
            <p className={`field-help tabular-nums ${smsStats.overLimit ? "text-gules-text" : ""}`} data-testid="sms-segment-meter">
              {t("{encoding} · {chars} chars · {segments} segment(s)", {
                encoding: smsStats.encoding,
                chars: smsStats.chars,
                segments: smsStats.segments,
              })}
              {smsStats.units > 0 && !smsStats.overLimit ? ` (${smsStats.remaining} ${t("left")})` : ""}
              {smsStats.overLimit ? ` · ${t("Max 1,600 characters")}` : ""}
            </p>
          </div>
                    <div className="field">
            <Label htmlFor="sms-schedule">{t("Schedule (optional)")}</Label>
            <DateTimeField id="sms-schedule" value={scheduledAt} onChange={(e) => setScheduledAt(e.target.value)} data-testid="sms-schedule" />
          </div>
          <div className="field">
            <Label htmlFor="sms-media-urls">{t("Media URLs (MMS, one per line, Twilio, Plivo, Telnyx or HTTP senders)")}</Label>
            <Textarea
              id="sms-media-urls"
              value={mediaUrls}
              onChange={(e) => setMediaUrls(e.target.value)}
              rows={2}
              placeholder="https://example.com/photo.jpg"
              data-testid="sms-media-urls"
            />
          </div>
          <div className="field">
            <Label htmlFor="sms-sender">{t("Sender")}</Label>
            <Select
              id="sms-sender"
              className="h-9 rounded-md border border-border bg-bg px-3 text-sm"
              value={senderId}
              disabled={!!replyTo}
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
            </Select>
            {enabled.length === 0 && (
              <p className="field-help">{t("No enabled SMS sender yet. Add one under SMS → Senders.")}</p>
            )}
          </div>
          {error && (
            <p className="text-sm text-gules-text" role="alert" data-testid="send-sms-error">{error}</p>
          )}
          <DialogFooter>
            <Button type="button" variant="secondary" onClick={() => close(false)}>{t("Cancel")}</Button>
            <Button type="submit" disabled={busy || enabled.length === 0 || smsStats.overLimit} data-testid="send-sms-submit">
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
