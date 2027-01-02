import { MessageSquare, Pencil, PlugZap, Plus, RotateCw, Smartphone, Trash2, Webhook } from "lucide-react";
import { useState, type FormEvent } from "react";
import { toast } from "sonner";

import { useQueryClient } from "@tanstack/react-query";

import { CapCells } from "@/components/brand/devices";
import { Status } from "@/components/brand/marks";
import { CurlButton, Empty, ErrorState, Loading, PageHead } from "@/components/common";
import { UnitCard } from "@/components/unit-card";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { NumberField } from "@/components/ui/number-field";
import { Label } from "@/components/ui/label";
import { SwitchButton } from "@/components/ui/switch";
import { formatRelative } from "@/lib/format";
import { t, tText, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";
import {
  deleteSmsSender,
  rotateSmsSenderToken,
  testSmsSender,
  updateSmsSender,
  smsBattery,
  smsDeviceOnline,
  smsSignal,
  smsWebhookUrls,
  type SmsSender,
} from "@/lib/sms";
import { CreateSenderDialog, SMS_SENDER_KINDS, SmsTokenDialog, canAdminSms, errorText, useProjectRole, useSmsSenders } from "./sms-shared";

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
              <NumberField id="sms-edit-min-interval" min={0} value={minIntervalSeconds} onChange={(e) => setMinIntervalSeconds(e.target.value)} data-testid="sms-edit-min-interval" />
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
        <ul className="units" aria-label={t("SMS senders")} data-testid="sms-senders-table">
          {rows.map((s) => {
            const battery = smsBattery(s);
            const signal = smsSignal(s);
            const phone = s.kind === "android";
            return (
              <UnitCard
                key={s.id} testId="sms-sender-row" icon={phone ? <Smartphone /> : <MessageSquare />} name={s.name} kind={tText(SMS_SENDER_KINDS.find((k) => k.value === s.kind)?.label ?? s.kind)} figure={s.from_number ?? (phone ? t("Uses its own SIM") : t("No fixed number"))} id={s.id} off={!s.enabled}
                state={
                  <SwitchButton
                    checked={s.enabled} disabled={!canAdmin || busyId === s.id}
                    label={s.enabled ? t("Disable {name}", { name: s.name }) : t("Enable {name}", { name: s.name })}
                    testId={`sms-toggle-${s.id}`}
                    onToggle={() => void act(s.id, t("Could not change the sender"), async () => {
                      await updateSmsSender(project, s.id, { enabled: !s.enabled });
                      toast.success(s.enabled ? t("Sender disabled") : t("Sender enabled"), { description: s.name });
                    })}
                  />
                }
                facts={phone ? [
                  { k: t("Device"), v: <Status status={smsDeviceOnline(s) ? "ok" : "disabled"}>{smsDeviceOnline(s) ? t("Online") : t("Offline")}</Status>, title: s.last_seen_at ? t("last seen {when}", { when: formatRelative(s.last_seen_at) }) : t("never seen") },
                  ...(signal === null ? [] : [{ k: t("Signal"), v: `${signal} dBm` }]),
                ] : [{ k: t("Credentials"), v: s.credentials_set ? t("Set") : t("Not set") }]}
                acts={
                      <div className="acts">
                        {(s.kind === "twilio" || s.kind === "http" || s.kind === "sns" || s.kind === "vonage" || s.kind === "plivo" || s.kind === "telnyx") && (
                          <Button
                            variant="ghost" size="icon-sm" aria-label={t("Test connection")} disabled={!canAdmin || busyId === s.id}
                            data-testid={`sms-test-${s.id}`}
                            onClick={() => void act(s.id, t("Connection test failed"), async () => {
                              const res = await testSmsSender(project, s.id);
                              if (res.ok) toast.success(t("Connection succeeded"), { description: s.name });
                              else toast.error(t("Connection failed"), { description: res.detail ?? s.name });
                            })}
                          >
                            <PlugZap />
                          </Button>
                        )}
                        {(s.kind === "twilio" || s.kind === "vonage" || s.kind === "plivo" || s.kind === "telnyx" || s.kind === "http") && (
                          <Button variant="ghost" size="icon-sm" aria-label={t("Webhooks")} data-testid={`sms-webhooks-${s.id}`} onClick={() => setWebhooksFor(s)}>
                            <Webhook />
                          </Button>
                        )}
                        {s.kind === "android" && (
                          <Button
                            variant="ghost" size="icon-sm" aria-label={t("Rotate token")} disabled={!canAdmin || busyId === s.id}
                            data-testid={`sms-rotate-${s.id}`}
                            onClick={() => void act(s.id, t("Token rotation failed"), async () => {
                              const rotated = await rotateSmsSenderToken(project, s.id);
                              if (rotated.token) setTokenDialog({ token: rotated.token, name: rotated.name });
                            })}
                          >
                            <RotateCw />
                          </Button>
                        )}
                        <Button variant="ghost" size="icon-sm" aria-label={t("Edit")} disabled={!canAdmin || busyId === s.id} data-testid={`sms-edit-${s.id}`} onClick={() => setEditing(s)}>
                          <Pencil />
                        </Button>
                        <Button
                          variant="ghost" size="icon-sm" className="act-danger" aria-label={t("Delete")} disabled={!canAdmin || busyId === s.id}
                          data-testid={`sms-delete-${s.id}`}
                          onClick={() => { setDeleteError(null); setDeleting(s); }}
                        >
                          <Trash2 />
                        </Button>
                      </div>
                }
              >
                {battery !== null && <div className="unit-meter"><CapCells used={battery} cap={100} n={20} level /><span>{t("battery {percent}%", { percent: battery })}</span></div>}
              </UnitCard>
            );
          })}
        </ul>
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
