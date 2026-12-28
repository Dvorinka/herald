import { Select } from "@/components/ui/select";
import { Plus } from "lucide-react";
import { useState, type FormEvent } from "react";
import { toast } from "sonner";

import { useQueryClient } from "@tanstack/react-query";

import { CurlButton, Empty, ErrorState, Loading, PageHead, Seg } from "@/components/common";
import { Status } from "@/components/brand/marks";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { formatRelative } from "@/lib/format";
import { t, tText, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";
import {
  createSmsSender,
  deleteSmsSender,
  rotateSmsSenderToken,
  testSmsSender,
  updateSmsSender,
  smsBattery,
  smsDeviceOnline,
  smsSignal,
  smsWebhookUrls,
  type CreateSmsSenderForm,
  type SmsSender,
  type SmsSenderKind,
} from "@/lib/sms";
import { SmsTokenDialog, canAdminSms, errorText, useProjectRole, useSmsSenders } from "./sms-shared";

const KINDS: { value: SmsSenderKind; label: string }[] = [
  { value: "twilio", label: "Twilio" },
  { value: "vonage", label: "Vonage" },
  { value: "plivo", label: "Plivo" },
  { value: "telnyx", label: "Telnyx" },
  { value: "sns", label: "AWS SNS" },
  { value: "http", label: "HTTP gateway" },
  { value: "android", label: "Android device" },
];

function KindBadge({ kind }: { kind: SmsSenderKind }) {
  useLocale();
  const label = KINDS.find((k) => k.value === kind)?.label ?? kind;
  return <span className="chip" aria-hidden="false" data-kind={kind}>{tText(label)}</span>;
}

function CreateSenderDialog({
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
              options={KINDS.map((k) => ({ value: k.value, label: tText(k.label) }))}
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
                <p className="field-help">{t("E.164 number, or an alphanumeric Sender ID of 1–11 characters (letters, digits and spaces, e.g. ACME). An alphanumeric Sender ID cannot receive replies.")}</p>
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
                <p className="field-help">{t("E.164 number, or an alphanumeric Sender ID of 1–11 characters (letters, digits and spaces, e.g. ACME). An alphanumeric Sender ID cannot receive replies.")}</p>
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
                <p className="field-help">{t("E.164 origination number (e.g. +15551234567, sent as AWS.MM.SMS.OriginationNumber) or alphanumeric Sender ID of 1-11 chars starting with a letter (sent as AWS.SNS.SMS.SenderID; cannot receive replies). IAM needs sns:Publish (plus sns:ListTopics for connection test).")}</p>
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
              <Input id="sms-min-interval" type="number" min={0} value={minIntervalSeconds} onChange={(e) => setMinIntervalSeconds(e.target.value)} placeholder={kind === "android" ? "6" : "0"} data-testid="sms-min-interval" />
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

function EditSenderDialog({
  sender,
  onOpenChange,
  onSaved,
}: {
  sender: SmsSender | null;
  onOpenChange: (open: boolean) => void;
  onSaved: () => void;
}) {
  useLocale();
  const project = useProject();
  const [name, setName] = useState(sender?.name ?? "");
  const [fromNumber, setFromNumber] = useState(sender?.from_number ?? "");
  const [callbackSecret, setCallbackSecret] = useState("");
  const [webhookPublicKey, setWebhookPublicKey] = useState(typeof sender?.config?.webhook_public_key === "string" ? sender.config.webhook_public_key : "");
  const [minIntervalSeconds, setMinIntervalSeconds] = useState(typeof sender?.config?.min_interval_seconds === "number" ? String(sender.config.min_interval_seconds) : "");
  const [quietHoursStart, setQuietHoursStart] = useState(typeof sender?.config?.quiet_hours_start === "string" ? sender.config.quiet_hours_start : "");
  const [quietHoursEnd, setQuietHoursEnd] = useState(typeof sender?.config?.quiet_hours_end === "string" ? sender.config.quiet_hours_end : "");
  const [quietHoursTimezone, setQuietHoursTimezone] = useState(typeof sender?.config?.quiet_hours_timezone === "string" ? sender.config.quiet_hours_timezone : "");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  if (!sender) return null;
  const supportsCallbackSecret = sender.kind === "vonage" || sender.kind === "telnyx" || sender.kind === "http";
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    setBusy(true);
    try {
      const config: Record<string, string | number | null> = {};
      if (callbackSecret.trim() !== "") config.callback_secret = callbackSecret.trim();
      if (sender.kind === "telnyx" && webhookPublicKey.trim() !== "") config.webhook_public_key = webhookPublicKey.trim();
      config.min_interval_seconds = minIntervalSeconds.trim() === "" ? null : Number(minIntervalSeconds);
      config.quiet_hours_start = quietHoursStart.trim() || null;
      config.quiet_hours_end = quietHoursEnd.trim() || null;
      config.quiet_hours_timezone = quietHoursTimezone.trim() || null;
      await updateSmsSender(project, sender.id, {
        name: name.trim(),
        from_number: fromNumber.trim() || null,
        config,
      });
      toast.success(t("SMS sender updated"), { description: name.trim() });
      onSaved();
      onOpenChange(false);
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog open onOpenChange={onOpenChange}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-lg" data-testid="edit-sms-sender-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Edit SMS sender")}</DialogTitle>
          <DialogDescription>{t("Update sender details or webhook verification settings.")}</DialogDescription>
        </DialogHeader>
        <form className="grid gap-4" onSubmit={(e) => void submit(e)}>
          <div className="field">
            <Label htmlFor="sms-edit-name">{t("Name")}</Label>
            <Input id="sms-edit-name" required value={name} onChange={(e) => setName(e.target.value)} data-testid="sms-edit-name" />
          </div>
          <div className="field">
            <Label htmlFor="sms-edit-from">{t("From number")}</Label>
            <Input id="sms-edit-from" value={fromNumber} onChange={(e) => setFromNumber(e.target.value)} data-testid="sms-edit-from" />
          </div>
          {sender.kind === "telnyx" && (
            <div className="field">
              <Label htmlFor="sms-edit-webhook-key">{t("Webhook Ed25519 public key (optional)")}</Label>
              <Input id="sms-edit-webhook-key" value={webhookPublicKey} onChange={(e) => setWebhookPublicKey(e.target.value)} data-testid="sms-edit-webhook-key" />
            </div>
          )}
          {supportsCallbackSecret && (
            <div className="field">
              <Label htmlFor="sms-edit-callback-secret">{t("Delivery callback secret (optional)")}</Label>
              <Input id="sms-edit-callback-secret" type="password" value={callbackSecret} onChange={(e) => setCallbackSecret(e.target.value)} placeholder={t("Leave blank to keep existing")} data-testid="sms-edit-callback-secret" />
            </div>
          )}
          <div className="grid gap-4 sm:grid-cols-2">
            <div className="field">
              <Label htmlFor="sms-edit-min-interval">{t("Throughput pacing (min seconds between sends)")}</Label>
              <Input id="sms-edit-min-interval" type="number" min={0} value={minIntervalSeconds} onChange={(e) => setMinIntervalSeconds(e.target.value)} data-testid="sms-edit-min-interval" />
            </div>
            <div className="field">
              <Label htmlFor="sms-edit-quiet-tz">{t("Quiet hours timezone (IANA)")}</Label>
              <Input id="sms-edit-quiet-tz" value={quietHoursTimezone} onChange={(e) => setQuietHoursTimezone(e.target.value)} placeholder="UTC" data-testid="sms-edit-quiet-tz" />
            </div>
            <div className="field">
              <Label htmlFor="sms-edit-quiet-start">{t("Quiet hours start (HH:MM)")}</Label>
              <Input id="sms-edit-quiet-start" value={quietHoursStart} onChange={(e) => setQuietHoursStart(e.target.value)} placeholder="22:00" data-testid="sms-edit-quiet-start" />
            </div>
            <div className="field">
              <Label htmlFor="sms-edit-quiet-end">{t("Quiet hours end (HH:MM)")}</Label>
              <Input id="sms-edit-quiet-end" value={quietHoursEnd} onChange={(e) => setQuietHoursEnd(e.target.value)} placeholder="06:00" data-testid="sms-edit-quiet-end" />
            </div>
          </div>
          {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
          <DialogFooter>
            <Button type="button" variant="secondary" onClick={() => onOpenChange(false)}>{t("Cancel")}</Button>
            <Button type="submit" disabled={busy} data-testid="sms-edit-submit">{busy ? t("Saving…") : t("Save changes")}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

const copyWebhookUrl = (value: string) => {
  void navigator.clipboard.writeText(value).then(() => toast.success(t("URL copied")));
};

function WebhooksDialog({ sender, onOpenChange }: { sender: SmsSender | null; onOpenChange: (open: boolean) => void }) {
  useLocale();
  const origin = typeof window !== "undefined" ? window.location.origin : "https://herald.example.com";
  const urls = sender ? smsWebhookUrls(origin, sender) : null;
  if (!sender || !urls) return null;
  const copy = copyWebhookUrl;
  return (
    <Dialog open onOpenChange={onOpenChange}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-lg" data-testid="sms-webhooks-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Webhook URLs for {name}", { name: sender.name })}</DialogTitle>
          <DialogDescription>{urls.note}</DialogDescription>
        </DialogHeader>
        <div className="grid gap-4">
          <div className="field">
            <span className="field-label">{t("Inbound SMS webhook URL")}</span>
            <div className="flex items-center gap-2">
              <code className="min-w-0 flex-1 overflow-x-auto rounded-md bg-bg-sunken px-3 py-2 font-mono text-xs" data-testid="sms-inbound-webhook-url">{urls.inboundUrl}</code>
              <Button type="button" variant="secondary" size="sm" onClick={() => copy(urls.inboundUrl)}>{t("Copy")}</Button>
            </div>
          </div>
          <div className="field">
            <span className="field-label">{t("Delivery receipt URL")}</span>
            <div className="flex items-center gap-2">
              <code className="min-w-0 flex-1 overflow-x-auto rounded-md bg-bg-sunken px-3 py-2 font-mono text-xs" data-testid="sms-status-webhook-url">{urls.statusUrl}</code>
              <Button type="button" variant="secondary" size="sm" onClick={() => copy(urls.statusUrl)}>{t("Copy")}</Button>
            </div>
          </div>
        </div>
        <DialogFooter>
          <Button onClick={() => onOpenChange(false)}>{t("Done")}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export default function SmsSenders() {
  useLocale();
  const project = useProject();
  const qc = useQueryClient();
  const role = useProjectRole();
  const canAdmin = canAdminSms(role);
  const senders = useSmsSenders();
  const [createOpen, setCreateOpen] = useState(false);
  const [editing, setEditing] = useState<SmsSender | null>(null);
  const [webhooksFor, setWebhooksFor] = useState<SmsSender | null>(null);
  const [tokenDialog, setTokenDialog] = useState<{ token: string; name: string } | null>(null);
  const [deleting, setDeleting] = useState<SmsSender | null>(null);
  const [deleteError, setDeleteError] = useState<string | null>(null);
  const [busyId, setBusyId] = useState("");
  const rows = senders.data?.data ?? [];

  const invalidate = () => void qc.invalidateQueries({ queryKey: ["sms-senders", project] });
  const act = async (id: string, label: string, fn: () => Promise<void>) => {
    setBusyId(id);
    try {
      await fn();
      invalidate();
    } catch (err) {
      toast.error(label, { description: errorText(err) });
    } finally {
      setBusyId("");
    }
  };
  const onCreated = (s: SmsSender) => {
    if (s.kind === "android" && s.token) setTokenDialog({ token: s.token, name: s.name });
  };
  const runDelete = async () => {
    if (!deleting) return;
    setBusyId(deleting.id);
    setDeleteError(null);
    try {
      await deleteSmsSender(project, deleting.id);
      invalidate();
      toast.success(t("SMS sender deleted"), { description: deleting.name });
      setDeleting(null);
    } catch (err) {
      // The server refuses some deletes (e.g. queued messages still ride this sender); say so in place.
      setDeleteError(errorText(err));
    } finally {
      setBusyId("");
    }
  };

  return (
    <div className="grid gap-5">
      <PageHead
        title={t("SMS senders")}
        sub={t("Providers and Android devices that carry herald's text messages.")}
        actions={
          <>
            <CurlButton method="POST" path="/v1/sms/senders" body={{ kind: "android", name: "Pixel 8" }} />
            <Button disabled={!canAdmin} onClick={() => setCreateOpen(true)} data-testid="open-create-sms-sender">
              <Plus className="size-4" /> {t("Add sender")}
            </Button>
          </>
        }
      />
      {!canAdmin && (
        <p className="text-sm text-fg-subtle" data-testid="sms-admin-scope-note">
          {t("Managing SMS senders needs the sms:admin scope (admins and owners).")}
        </p>
      )}

      {senders.isError ? (
        <ErrorState error={senders.error} retry={() => void senders.refetch()} />
      ) : senders.isPending ? (
        <Loading rows={4} />
      ) : rows.length === 0 ? (
        <Empty title={t("No SMS senders yet")} action={canAdmin ? <Button onClick={() => setCreateOpen(true)} data-testid="open-create-sms-sender-empty"><Plus className="size-4" /> {t("Add sender")}</Button> : undefined}>
          {t("Add a Twilio account, a Vonage account, an AWS SNS sender, an HTTP gateway, or an Android phone to send text messages.")}
        </Empty>
      ) : (
        <div className="card card-flush overflow-x-auto">
          <table className="table table-stack sender-table" aria-label={t("SMS senders")} data-testid="sms-senders-table">
            <colgroup>
              <col style={{ width: 170 }} />
              <col style={{ width: 96 }} />
              <col style={{ width: 140 }} />
              <col style={{ width: 140 }} />
              <col style={{ width: 180 }} />
              <col style={{ width: 270 }} />
            </colgroup>
            <thead>
              <tr>
                <th scope="col">{t("Name")}</th>
                <th scope="col">{t("Kind")}</th>
                <th scope="col" data-sm="hide">{t("From")}</th>
                <th scope="col" data-sm="hide">{t("State")}</th>
                <th scope="col" data-sm="hide">{t("Device")}</th>
                <th scope="col" className="num" data-sm="end">{t("Actions")}</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((s) => {
                const battery = smsBattery(s);
                const signal = smsSignal(s);
                return (
                  <tr key={s.id} data-testid="sms-sender-row">
                    <td>
                      <span className="two">
                        <span>{s.name}</span>
                        <span className="s font-mono">{s.id}</span>
                      </span>
                    </td>
                    <td><KindBadge kind={s.kind} /></td>
                    <td className="font-mono text-sm" data-sm="hide">{s.from_number ?? "—"}</td>
                    <td data-sm="hide">
                      <span className="two">
                        <Status status={s.enabled ? "enabled" : "disabled"}>{s.enabled ? t("Enabled") : t("Disabled")}</Status>
                        {s.credentials_set && <span className="s text-fg-subtle">{t("Credentials set")}</span>}
                      </span>
                    </td>
                    <td data-sm="hide">
                      {s.kind === "android" ? (
                        <span className="two">
                          <span>{smsDeviceOnline(s) ? t("Online") : t("Offline")}</span>
                          <span className="s">
                            {s.last_seen_at ? t("last seen {when}", { when: formatRelative(s.last_seen_at) }) : t("never seen")}
                            {battery !== null ? ` · ${t("battery {percent}%", { percent: battery })}` : ""}
                            {signal !== null ? ` · ${signal} dBm` : ""}
                          </span>
                        </span>
                      ) : (
                        <span className="text-fg-subtle">—</span>
                      )}
                    </td>
                    <td className="num provider-actions" data-sm="end">
                      <div className="flex flex-wrap justify-start gap-1 md:justify-end">
                        {(s.kind === "twilio" || s.kind === "http" || s.kind === "sns" || s.kind === "vonage" || s.kind === "plivo" || s.kind === "telnyx") && (
                          <Button
                            variant="ghost" size="sm" disabled={!canAdmin || busyId === s.id}
                            data-testid={`sms-test-${s.id}`}
                            onClick={() => void act(s.id, t("Connection test failed"), async () => {
                              const res = await testSmsSender(project, s.id);
                              if (res.ok) toast.success(t("Connection succeeded"), { description: s.name });
                              else toast.error(t("Connection failed"), { description: res.detail ?? s.name });
                            })}
                          >
                            {t("Test")}
                          </Button>
                        )}
                        {(s.kind === "twilio" || s.kind === "vonage" || s.kind === "plivo" || s.kind === "telnyx" || s.kind === "http") && (
                          <Button
                            variant="ghost" size="sm"
                            data-testid={`sms-webhooks-${s.id}`}
                            onClick={() => setWebhooksFor(s)}
                          >
                            {t("Webhooks")}
                          </Button>
                        )}
                        <Button
                          variant="ghost" size="sm" disabled={!canAdmin || busyId === s.id}
                          data-testid={`sms-edit-${s.id}`}
                          onClick={() => setEditing(s)}
                        >
                          {t("Edit")}
                        </Button>
                        {s.kind === "android" && (
                          <Button
                            variant="ghost" size="sm" disabled={!canAdmin || busyId === s.id}
                            data-testid={`sms-rotate-${s.id}`}
                            onClick={() => void act(s.id, t("Token rotation failed"), async () => {
                              const rotated = await rotateSmsSenderToken(project, s.id);
                              if (rotated.token) setTokenDialog({ token: rotated.token, name: rotated.name });
                            })}
                          >
                            {t("Rotate token")}
                          </Button>
                        )}
                        <Button
                          variant="ghost" size="sm" disabled={!canAdmin || busyId === s.id}
                          data-testid={`sms-toggle-${s.id}`}
                          onClick={() => void act(s.id, t("Could not change the sender"), async () => {
                            await updateSmsSender(project, s.id, { enabled: !s.enabled });
                            toast.success(s.enabled ? t("Sender disabled") : t("Sender enabled"), { description: s.name });
                          })}
                        >
                          {s.enabled ? t("Disable") : t("Enable")}
                        </Button>
                        <Button
                          variant="ghost" size="sm" disabled={!canAdmin || busyId === s.id}
                          data-testid={`sms-delete-${s.id}`}
                          onClick={() => { setDeleteError(null); setDeleting(s); }}
                        >
                          {t("Delete")}
                        </Button>
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}

      <CreateSenderDialog open={createOpen} onOpenChange={setCreateOpen} onCreated={onCreated} />
      <EditSenderDialog key={editing?.id ?? "none"} sender={editing} onOpenChange={(next) => { if (!next) setEditing(null); }} onSaved={invalidate} />
      <WebhooksDialog sender={webhooksFor} onOpenChange={(next) => { if (!next) setWebhooksFor(null); }} />
      <SmsTokenDialog
        open={tokenDialog !== null}
        onOpenChange={(next) => { if (!next) setTokenDialog(null); }}
        token={tokenDialog?.token ?? ""}
        senderNameLabel={tokenDialog?.name ?? ""}
      />
      <Dialog open={deleting !== null} onOpenChange={(next) => { if (!next) setDeleting(null); }}>
        <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="sms-delete-sender-dialog">
          <DialogHeader>
            <DialogTitle className="text-lg font-semibold">{t("Delete this sender?")}</DialogTitle>
            <DialogDescription>
              {t("{name} will be removed. herald refuses while queued messages still ride this sender.", { name: deleting?.name ?? "" })}
            </DialogDescription>
          </DialogHeader>
          {deleteError && (
            <p className="text-sm text-gules-text" role="alert" data-testid="sms-delete-error">{deleteError}</p>
          )}
          <DialogFooter>
            <Button variant="secondary" onClick={() => setDeleting(null)}>{t("Cancel")}</Button>
            <Button variant="danger" disabled={busyId !== ""} onClick={() => void runDelete()} data-testid="sms-delete-confirm">
              {t("Delete sender")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
