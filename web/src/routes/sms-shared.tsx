import { DateTimeField } from "@/components/ui/date-time-field";
import { Select } from "@/components/ui/select";
import { useInfiniteQuery, useQueryClient } from "@tanstack/react-query";
import { useState, type FormEvent } from "react";
import { toast } from "sonner";

import { useMe } from "@/api/queries/auth";
import { CapCells } from "@/components/brand/devices";
import { Status } from "@/components/brand/marks";
import { Seg } from "@/components/common";
import { AndroidPairingQr } from "@/components/smart-connect";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { NumberField } from "@/components/ui/number-field";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { ApiError } from "@/api/client";
import { t, tText, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";
import {
  createSmsMessage,
  createSmsSender,
  listSmsInbound,
  listSmsMessages,
  measureSmsBody,
  smsRoleAllows,
  type CreateSmsSenderForm,
  type SmsInboundAction,
  type SmsMessage,
  type SmsMessageStatus,
  type SmsSender,
  type SmsSenderKind,
} from "@/lib/sms";

export const SMS_SENDER_KINDS: { value: SmsSenderKind; label: string }[] = [
  { value: "twilio", label: "Twilio" },
  { value: "vonage", label: "Vonage" },
  { value: "plivo", label: "Plivo" },
  { value: "telnyx", label: "Telnyx" },
  { value: "sns", label: "AWS SNS" },
  { value: "http", label: "HTTP gateway" },
  { value: "android", label: "Android device" },
];

export { useSmsSenders } from "@/api/queries/sms";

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
          <AndroidPairingQr url={typeof window !== "undefined" ? window.location.origin : "https://mail.example.com"} token={token} />
          <div className="flex items-center gap-2 text-sm">
            <Checkbox
              id="sms-token-stored"
              checked={stored}
              onCheckedChange={setStored}
              data-testid="sms-token-stored"
            />
            <label htmlFor="sms-token-stored" className="cursor-pointer">{t("I have stored this token")}</label>
          </div>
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

/** Shared dialog to add a new SMS provider or Android gateway sender. */
export function CreateSenderDialog({
  open,
  onOpenChange,
  onCreated,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onCreated: (s: SmsSender) => void;
}) {
  useLocale();
  const project = useProject();
  const qc = useQueryClient();
  const [kind, setKind] = useState<SmsSenderKind>("twilio");
  const [name, setName] = useState("");
  const [fromNumber, setFromNumber] = useState("");
  const [accountSid, setAccountSid] = useState("");
  const [authToken, setAuthToken] = useState("");
  const [endpoint, setEndpoint] = useState("");
  const [authStyle, setAuthStyle] = useState("bearer");
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [apiKey, setApiKey] = useState("");
  const [region, setRegion] = useState("");
  const [accessKeyId, setAccessKeyId] = useState("");
  const [secretAccessKey, setSecretAccessKey] = useState("");
  const [sessionToken, setSessionToken] = useState("");
  const [smsType, setSmsType] = useState("transactional");
  const [maxPrice, setMaxPrice] = useState("");
  const [apiSecret, setApiSecret] = useState("");
  const [callbackSecret, setCallbackSecret] = useState("");
  const [webhookPublicKey, setWebhookPublicKey] = useState("");
  const [minIntervalSeconds, setMinIntervalSeconds] = useState("");
  const [quietHoursStart, setQuietHoursStart] = useState("");
  const [quietHoursEnd, setQuietHoursEnd] = useState("");
  const [quietHoursTimezone, setQuietHoursTimezone] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const reset = () => {
    setKind("twilio");
    setName(""); setFromNumber(""); setAccountSid(""); setAuthToken("");
    setEndpoint(""); setAuthStyle("bearer"); setUsername(""); setPassword(""); setApiKey("");
    setRegion(""); setAccessKeyId(""); setSecretAccessKey(""); setSessionToken(""); setSmsType("transactional"); setMaxPrice("");
    setApiSecret(""); setCallbackSecret(""); setWebhookPublicKey("");
    setMinIntervalSeconds(""); setQuietHoursStart(""); setQuietHoursEnd(""); setQuietHoursTimezone("");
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
    const form: CreateSmsSenderForm = {
      kind, name, fromNumber, accountSid, authToken, endpoint, authStyle, username, password, apiKey,
      region, accessKeyId, secretAccessKey, sessionToken, smsType, maxPrice, apiSecret, callbackSecret, webhookPublicKey,
      minIntervalSeconds, quietHoursStart, quietHoursEnd, quietHoursTimezone,
    };
    try {
      const created = await createSmsSender(project, form);
      void qc.invalidateQueries({ queryKey: ["sms-senders", project] });
      toast.success(t("SMS sender added"), { description: created.name });
      close(false);
      onCreated(created);
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog open={open} onOpenChange={close}>
      <DialogContent className="max-h-[calc(100dvh-2rem)] gap-5 overflow-y-auto rounded-[20px] p-6 sm:max-w-lg" data-testid="create-sms-sender-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Add SMS sender")}</DialogTitle>
          <DialogDescription>{t("Credentials are stored by herald and never shown again.")}</DialogDescription>
        </DialogHeader>
        <form className="grid gap-4" onSubmit={(e) => void submit(e)}>
          <div className="field">
            <span className="field-label">{t("Kind")}</span>
            <Seg
              wrap
              label={t("Sender kind")}
              value={kind}
              onChange={setKind}
              options={SMS_SENDER_KINDS.map((k) => ({ value: k.value, label: tText(k.label) }))}
            />
          </div>
          <div className="field">
            <Label htmlFor="sms-sender-name">{t("Name")}</Label>
            <Input id="sms-sender-name" required value={name} onChange={(e) => setName(e.target.value)} placeholder={kind === "android" ? "Pixel 8 (office)" : "Acme SMS"} data-testid="sms-sender-name" />
          </div>
          {kind === "twilio" && (
            <>
              <div className="field">
                <Label htmlFor="sms-twilio-sid">{t("Account SID")}</Label>
                <Input id="sms-twilio-sid" required value={accountSid} onChange={(e) => setAccountSid(e.target.value)} data-testid="sms-twilio-sid" />
              </div>
              <div className="field">
                <Label htmlFor="sms-twilio-token">{t("Auth token")}</Label>
                <Input id="sms-twilio-token" type="password" required value={authToken} onChange={(e) => setAuthToken(e.target.value)} data-testid="sms-twilio-token" />
              </div>
              <div className="field">
                <Label htmlFor="sms-twilio-from">{t("From number")}</Label>
                <Input id="sms-twilio-from" required value={fromNumber} onChange={(e) => setFromNumber(e.target.value)} placeholder="+15551234567" data-testid="sms-twilio-from" />
                <p className="field-help">{t("E.164 number, or an alphanumeric Sender ID of 1-11 characters (letters, digits and spaces, e.g. ACME). An alphanumeric Sender ID cannot receive replies.")}</p>
              </div>
            </>
          )}
          {kind === "vonage" && (
            <>
              <div className="field">
                <Label htmlFor="sms-vonage-api-key">{t("API key")}</Label>
                <Input id="sms-vonage-api-key" required value={apiKey} onChange={(e) => setApiKey(e.target.value)} data-testid="sms-vonage-api-key" />
              </div>
              <div className="field">
                <Label htmlFor="sms-vonage-api-secret">{t("API secret")}</Label>
                <Input id="sms-vonage-api-secret" type="password" required value={apiSecret} onChange={(e) => setApiSecret(e.target.value)} data-testid="sms-vonage-api-secret" />
              </div>
              <div className="field">
                <Label htmlFor="sms-vonage-from">{t("From number")}</Label>
                <Input id="sms-vonage-from" required value={fromNumber} onChange={(e) => setFromNumber(e.target.value)} placeholder="ACME" data-testid="sms-vonage-from" />
                <p className="field-help">{t("E.164 number, or an alphanumeric Sender ID of 1-11 characters (letters, digits and spaces, e.g. ACME). An alphanumeric Sender ID cannot receive replies.")}</p>
              </div>
              <div className="field">
                <Label htmlFor="sms-vonage-callback-secret">{t("Delivery callback secret (optional)")}</Label>
                <Input id="sms-vonage-callback-secret" type="password" value={callbackSecret} onChange={(e) => setCallbackSecret(e.target.value)} data-testid="sms-vonage-callback-secret" />
                <p className="field-help">{t("Vonage delivery receipts are unsigned by default. Set a secret and append ?secret=… to the callback URL in Vonage; without one, the unguessable sender id in the path is the only credential.")}</p>
              </div>
            </>
          )}
          {kind === "plivo" && (
            <>
              <div className="field">
                <Label htmlFor="sms-plivo-auth-id">{t("Auth ID")}</Label>
                <Input id="sms-plivo-auth-id" required value={accountSid} onChange={(e) => setAccountSid(e.target.value)} data-testid="sms-plivo-auth-id" />
              </div>
              <div className="field">
                <Label htmlFor="sms-plivo-token">{t("Auth token")}</Label>
                <Input id="sms-plivo-token" type="password" required value={authToken} onChange={(e) => setAuthToken(e.target.value)} data-testid="sms-plivo-token" />
              </div>
              <div className="field">
                <Label htmlFor="sms-plivo-from">{t("From number")}</Label>
                <Input id="sms-plivo-from" required value={fromNumber} onChange={(e) => setFromNumber(e.target.value)} placeholder="+15551234567" data-testid="sms-plivo-from" />
                <p className="field-help">{t("An E.164 number provisioned in Plivo. Plivo cannot send from an alphanumeric Sender ID.")}</p>
              </div>
            </>
          )}
          {kind === "telnyx" && (
            <>
              <div className="field">
                <Label htmlFor="sms-telnyx-api-key">{t("API key")}</Label>
                <Input id="sms-telnyx-api-key" type="password" required value={apiKey} onChange={(e) => setApiKey(e.target.value)} data-testid="sms-telnyx-api-key" />
              </div>
              <div className="field">
                <Label htmlFor="sms-telnyx-from">{t("From number")}</Label>
                <Input id="sms-telnyx-from" required value={fromNumber} onChange={(e) => setFromNumber(e.target.value)} placeholder="+15551234567" data-testid="sms-telnyx-from" />
                <p className="field-help">{t("An E.164 number provisioned in Telnyx. Telnyx cannot send from an alphanumeric Sender ID.")}</p>
              </div>
              <div className="field">
                <Label htmlFor="sms-telnyx-webhook-key">{t("Webhook Ed25519 public key (optional)")}</Label>
                <Input id="sms-telnyx-webhook-key" value={webhookPublicKey} onChange={(e) => setWebhookPublicKey(e.target.value)} data-testid="sms-telnyx-webhook-key" />
                <p className="field-help">{t("Base64 public key from Telnyx to verify Telnyx-Signature-Ed25519 on inbound and delivery callbacks.")}</p>
              </div>
              <div className="field">
                <Label htmlFor="sms-telnyx-callback-secret">{t("Delivery callback secret (optional)")}</Label>
                <Input id="sms-telnyx-callback-secret" type="password" value={callbackSecret} onChange={(e) => setCallbackSecret(e.target.value)} data-testid="sms-telnyx-callback-secret" />
              </div>
            </>
          )}
          {kind === "sns" && (
            <>
              <div className="field">
                <Label htmlFor="sms-sns-region">{t("Region")}</Label>
                <Input id="sms-sns-region" required value={region} onChange={(e) => setRegion(e.target.value)} placeholder="eu-west-1" data-testid="sms-sns-region" />
              </div>
              <div className="field">
                <Label htmlFor="sms-sns-access-key">{t("Access key ID")}</Label>
                <Input id="sms-sns-access-key" required value={accessKeyId} onChange={(e) => setAccessKeyId(e.target.value)} data-testid="sms-sns-access-key" />
              </div>
              <div className="field">
                <Label htmlFor="sms-sns-secret-key">{t("Secret access key")}</Label>
                <Input id="sms-sns-secret-key" type="password" required value={secretAccessKey} onChange={(e) => setSecretAccessKey(e.target.value)} data-testid="sms-sns-secret-key" />
              </div>
              <div className="field">
                <Label htmlFor="sms-sns-session-token">{t("Session token (optional)")}</Label>
                <Input id="sms-sns-session-token" type="password" value={sessionToken} onChange={(e) => setSessionToken(e.target.value)} data-testid="sms-sns-session-token" />
              </div>
              <div className="field">
                <Label htmlFor="sms-sns-from">{t("From number or Sender ID")}</Label>
                <Input id="sms-sns-from" required value={fromNumber} onChange={(e) => setFromNumber(e.target.value)} placeholder="ACME" data-testid="sms-sns-from" />
                <p className="field-help">{t("E.164 origination number (e.g. +15551234567, sent as AWS.MM.SMS.OriginationNumber) or alphanumeric Sender ID of 1-11 chars starting with a letter (sent as AWS.SNS.SMS.SenderID; cannot receive replies). IAM needs sns:Publish; connection tests validate configuration locally without AWS API calls.")}</p>
              </div>
              <div className="field">
                <Label htmlFor="sms-sns-sms-type">{t("SMS type")}</Label>
                <Select id="sms-sns-sms-type" className="h-9 rounded-md border border-border bg-bg px-3 text-sm" value={smsType} onChange={(e) => setSmsType(e.target.value)} data-testid="sms-sns-sms-type">
                  <option value="transactional">{t("Transactional")}</option>
                  <option value="promotional">{t("Promotional")}</option>
                </Select>
              </div>
              <div className="field">
                <Label htmlFor="sms-sns-max-price">{t("Max price (optional)")}</Label>
                <Input id="sms-sns-max-price" value={maxPrice} onChange={(e) => setMaxPrice(e.target.value)} placeholder="0.25" data-testid="sms-sns-max-price" />
              </div>
            </>
          )}
          {kind === "http" && (
            <>
              <div className="field">
                <Label htmlFor="sms-http-endpoint">{t("Endpoint URL")}</Label>
                <Input id="sms-http-endpoint" required value={endpoint} onChange={(e) => setEndpoint(e.target.value)} placeholder="https://gateway.example/sms" data-testid="sms-http-endpoint" />
              </div>
              <div className="field">
                <Label htmlFor="sms-http-from">{t("From number")}</Label>
                <Input id="sms-http-from" required value={fromNumber} onChange={(e) => setFromNumber(e.target.value)} placeholder="+15551234567" data-testid="sms-http-from" />
                <p className="field-help">{t("E.164 number or a short sender-id string (up to 32 characters); the gateway decides which values it accepts.")}</p>
              </div>
              <div className="field">
                <Label htmlFor="sms-http-auth-style">{t("Auth style")}</Label>
                <Select id="sms-http-auth-style" className="h-9 rounded-md border border-border bg-bg px-3 text-sm" value={authStyle} onChange={(e) => setAuthStyle(e.target.value)} data-testid="sms-http-auth-style">
                  <option value="bearer">{t("Bearer token")}</option>
                  <option value="basic">{t("Basic auth")}</option>
                </Select>
              </div>
              {authStyle === "bearer" && (
                <div className="field">
                  <Label htmlFor="sms-http-token">{t("Bearer token")}</Label>
                  <Input id="sms-http-token" type="password" required value={apiKey} onChange={(e) => setApiKey(e.target.value)} data-testid="sms-http-token" />
                </div>
              )}
              {authStyle === "basic" && (
                <>
                  <div className="field">
                    <Label htmlFor="sms-http-username">{t("Username")}</Label>
                    <Input id="sms-http-username" required value={username} onChange={(e) => setUsername(e.target.value)} data-testid="sms-http-username" />
                  </div>
                  <div className="field">
                    <Label htmlFor="sms-http-password">{t("Password")}</Label>
                    <Input id="sms-http-password" type="password" required value={password} onChange={(e) => setPassword(e.target.value)} data-testid="sms-http-password" />
                  </div>
                </>
              )}
              <div className="field">
                <Label htmlFor="sms-http-callback-secret">{t("Delivery callback secret (optional)")}</Label>
                <Input id="sms-http-callback-secret" type="password" value={callbackSecret} onChange={(e) => setCallbackSecret(e.target.value)} data-testid="sms-http-callback-secret" />
              </div>
            </>
          )}
          {kind === "android" && (
            <p className="field-help">
              {t("herald creates a device token. Install the herald SMS agent app on the phone and paste the token there; the phone's own number becomes the sender.")}
            </p>
          )}
          <div className="grid gap-4 sm:grid-cols-2">
            <div className="field">
              <Label htmlFor="sms-min-interval">{t("Throughput pacing (min seconds between sends)")}</Label>
              <NumberField id="sms-min-interval" min={0} value={minIntervalSeconds} onChange={(e) => setMinIntervalSeconds(e.target.value)} placeholder={kind === "android" ? "6" : "0"} data-testid="sms-min-interval" />
            </div>
            <div className="field">
              <Label htmlFor="sms-quiet-tz">{t("Quiet hours timezone (IANA)")}</Label>
              <Input id="sms-quiet-tz" value={quietHoursTimezone} onChange={(e) => setQuietHoursTimezone(e.target.value)} placeholder="UTC" data-testid="sms-quiet-tz" />
            </div>
            <div className="field">
              <Label htmlFor="sms-quiet-start">{t("Quiet hours start (HH:MM)")}</Label>
              <Input id="sms-quiet-start" value={quietHoursStart} onChange={(e) => setQuietHoursStart(e.target.value)} placeholder="22:00" data-testid="sms-quiet-start" />
            </div>
            <div className="field">
              <Label htmlFor="sms-quiet-end">{t("Quiet hours end (HH:MM)")}</Label>
              <Input id="sms-quiet-end" value={quietHoursEnd} onChange={(e) => setQuietHoursEnd(e.target.value)} placeholder="06:00" data-testid="sms-quiet-end" />
            </div>
          </div>
          {error && <p className="text-sm text-gules-text" role="alert" data-testid="create-sms-sender-error">{error}</p>}
          <DialogFooter>
            <Button type="button" variant="secondary" onClick={() => close(false)}>{t("Cancel")}</Button>
            <Button type="submit" disabled={busy} data-testid="create-sms-sender-submit">
              {busy ? t("Adding…") : t("Add sender")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
