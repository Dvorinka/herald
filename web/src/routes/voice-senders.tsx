import { Pencil, Plus, Trash2, Webhook } from "lucide-react";
import { useState, type FormEvent } from "react";
import { toast } from "sonner";

import { useCreateVoiceSender, useDeleteVoiceSender, useUpdateVoiceSender, useVoiceSenders } from "@/api/queries/voice";
import { CopyButton } from "@/components/brand/copy-button";
import { CurlButton, Empty, ErrorState, Loading, PageHead, Seg } from "@/components/common";
import { Status } from "@/components/brand/marks";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { formatRelative } from "@/lib/format";
import { t, tText, useLocale } from "@/lib/i18n";
import {
  VOICE_SENDER_KINDS,
  normalizeE164,
  voiceSenderBody,
  voiceSenderFormError,
  voiceWebhookUrls,
  type VoiceSender,
  type VoiceSenderForm,
  type VoiceSenderKind,
} from "@/lib/voice";
import { VoiceKindChip, canAdminVoice, useVoiceRole, voiceErrorText } from "./voice-shared";

type CredForm = {
  accountSid: string;
  authToken: string;
  apiKey: string;
  authId: string;
  connectionId: string;
  publicKey: string;
  callbackSecret: string;
  username: string;
  password: string;
};

function copyText(value: string) {
  void navigator.clipboard.writeText(value).then(() => toast.success(t("URL copied")));
}

const emptyCreds: CredForm = {
  accountSid: "",
  authToken: "",
  apiKey: "",
  authId: "",
  connectionId: "",
  publicKey: "",
  callbackSecret: "",
  username: "",
  password: "",
};

function SenderDialog({
  open,
  onOpenChange,
  sender,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  sender: VoiceSender | null;
}) {
  useLocale();
  const creating = useCreateVoiceSender();
  const updating = useUpdateVoiceSender();
  const editing = sender !== null;
  const [kind, setKind] = useState<VoiceSenderKind>(sender?.kind ?? "twilio");
  const [name, setName] = useState(sender?.name ?? "");
  const [fromNumber, setFromNumber] = useState(sender?.from_number ?? "");
  const [enabled, setEnabled] = useState(sender?.enabled ?? true);
  const [creds, setCreds] = useState<CredForm>(emptyCreds);
  const [endpoint, setEndpoint] = useState(sender?.config?.endpoint ?? "");
  const [authStyle, setAuthStyle] = useState<"bearer" | "basic" | "none">(sender?.config?.auth_style ?? "bearer");
  const [baseUrl, setBaseUrl] = useState(sender?.config?.base_url ?? "");
  const [answerUrl, setAnswerUrl] = useState(sender?.config?.answer_url ?? "");
  const [error, setError] = useState<string | null>(null);

  const updateCreds = (key: keyof CredForm, value: string) => setCreds((c) => ({ ...c, [key]: value }));

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    const credentials: NonNullable<VoiceSenderForm["credentials"]> = {};
    const put = (value: string, key: keyof NonNullable<VoiceSenderForm["credentials"]>) => {
      if (value.trim() !== "") credentials[key] = value.trim();
    };
    put(creds.accountSid, "account_sid");
    put(creds.authToken, "auth_token");
    put(creds.apiKey, "api_key");
    put(creds.authId, "auth_id");
    put(creds.connectionId, "connection_id");
    put(creds.publicKey, "public_key");
    put(creds.callbackSecret, "callback_secret");
    put(creds.username, "username");
    put(creds.password, "password");
    const config: VoiceSenderForm["config"] = {};
    if (endpoint.trim() !== "") config.endpoint = endpoint.trim();
    if (baseUrl.trim() !== "") config.base_url = baseUrl.trim();
    if (answerUrl.trim() !== "") config.answer_url = answerUrl.trim();
    if (kind === "http") config.auth_style = authStyle;
    const form: VoiceSenderForm = { kind, name, from_number: fromNumber, enabled, credentials, config };
    const validation = voiceSenderFormError(form, editing);
    if (validation) {
      setError(tText(validation));
      return;
    }
    const body = voiceSenderBody(form, { forUpdate: editing });
    try {
      if (editing) {
        await updating.mutateAsync({ id: sender.id, body });
        toast.success(t("Voice sender updated"), { description: name.trim() });
      } else {
        const created = await creating.mutateAsync(body);
        toast.success(t("Voice sender added"), { description: created.name });
      }
      onOpenChange(false);
    } catch (err) {
      setError(voiceErrorText(err));
    }
  };

  const busy = creating.isPending || updating.isPending;
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[calc(100dvh-2rem)] gap-5 overflow-y-auto rounded-[20px] p-6 sm:max-w-lg" data-testid="voice-sender-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{editing ? t("Edit voice sender") : t("Add voice sender")}</DialogTitle>
          <DialogDescription>
            {t("Credentials are encrypted at rest and never shown again. Webhook callbacks must verify a signature.")}
          </DialogDescription>
        </DialogHeader>
        <form className="grid gap-4" onSubmit={(e) => void submit(e)}>
          {!editing && (
            <div className="field">
              <Label>{t("Kind")}</Label>
              <Seg
                label={t("Voice sender kind")}
                wrap
                value={kind}
                onChange={setKind}
                options={VOICE_SENDER_KINDS.map((k) => ({ value: k.value, label: tText(k.label) }))}
              />
              <p className="field-help">{tText(VOICE_SENDER_KINDS.find((k) => k.value === kind)?.hint ?? "")}</p>
            </div>
          )}
          {editing && (
            <div className="field">
              <span className="field-label">{t("Kind")}</span>
              <div><VoiceKindChip kind={sender.kind} /></div>
            </div>
          )}
          <div className="field">
            <Label htmlFor="voice-sender-name">{t("Name")}</Label>
            <Input id="voice-sender-name" required value={name} onChange={(e) => setName(e.target.value)} placeholder="Twilio Voice (US)" maxLength={120} data-testid="voice-sender-name" />
          </div>
          <div className="field">
            <Label htmlFor="voice-sender-from">{t("From number (E.164)")}</Label>
            <Input id="voice-sender-from" required value={fromNumber} onChange={(e) => setFromNumber(e.target.value)} placeholder="+14155550100" inputMode="tel" data-testid="voice-sender-from" />
            {normalizeE164(fromNumber) && <p className="field-help font-mono">{normalizeE164(fromNumber)}</p>}
          </div>

          {kind === "twilio" && (
            <div className="grid gap-4 sm:grid-cols-2">
              <div className="field">
                <Label htmlFor="voice-account-sid">{t("Account SID")}</Label>
                <Input id="voice-account-sid" value={creds.accountSid} onChange={(e) => updateCreds("accountSid", e.target.value)} placeholder={editing ? t("Leave blank to keep existing") : "AC..."} data-testid="voice-account-sid" />
              </div>
              <div className="field">
                <Label htmlFor="voice-auth-token">{t("Auth token")}</Label>
                <Input id="voice-auth-token" type="password" value={creds.authToken} onChange={(e) => updateCreds("authToken", e.target.value)} placeholder={editing ? t("Leave blank to keep existing") : ""} data-testid="voice-auth-token" />
              </div>
            </div>
          )}
          {kind === "telnyx" && (
            <>
              <div className="grid gap-4 sm:grid-cols-2">
                <div className="field">
                  <Label htmlFor="voice-telnyx-key">{t("API key")}</Label>
                  <Input id="voice-telnyx-key" type="password" value={creds.apiKey} onChange={(e) => updateCreds("apiKey", e.target.value)} placeholder={editing ? t("Leave blank to keep existing") : ""} data-testid="voice-telnyx-key" />
                </div>
                <div className="field">
                  <Label htmlFor="voice-telnyx-connection">{t("Connection ID")}</Label>
                  <Input id="voice-telnyx-connection" value={creds.connectionId} onChange={(e) => updateCreds("connectionId", e.target.value)} placeholder={editing ? t("Leave blank to keep existing") : ""} data-testid="voice-telnyx-connection" />
                </div>
                <div className="field">
                  <Label htmlFor="voice-telnyx-public-key">{t("Webhook Ed25519 public key (optional)")}</Label>
                  <Input id="voice-telnyx-public-key" value={creds.publicKey} onChange={(e) => updateCreds("publicKey", e.target.value)} data-testid="voice-telnyx-public-key" />
                </div>
                <div className="field">
                  <Label htmlFor="voice-telnyx-callback-secret">{t("Callback secret (optional)")}</Label>
                  <Input id="voice-telnyx-callback-secret" type="password" value={creds.callbackSecret} onChange={(e) => updateCreds("callbackSecret", e.target.value)} placeholder={editing ? t("Leave blank to keep existing") : ""} data-testid="voice-telnyx-callback-secret" />
                </div>
              </div>
              <p className="field-help">{t("Provide the Telnyx public key or a callback secret so callbacks are authenticated.")}</p>
            </>
          )}
          {kind === "plivo" && (
            <div className="grid gap-4 sm:grid-cols-2">
              <div className="field">
                <Label htmlFor="voice-plivo-auth-id">{t("Auth ID")}</Label>
                <Input id="voice-plivo-auth-id" value={creds.authId} onChange={(e) => updateCreds("authId", e.target.value)} placeholder={editing ? t("Leave blank to keep existing") : "MA..."} data-testid="voice-plivo-auth-id" />
              </div>
              <div className="field">
                <Label htmlFor="voice-plivo-token">{t("Auth token")}</Label>
                <Input id="voice-plivo-token" type="password" value={creds.authToken} onChange={(e) => updateCreds("authToken", e.target.value)} placeholder={editing ? t("Leave blank to keep existing") : ""} data-testid="voice-plivo-token" />
              </div>
            </div>
          )}
          {kind === "http" && (
            <>
              <div className="field">
                <Label htmlFor="voice-http-endpoint">{t("Bridge endpoint URL")}</Label>
                <Input id="voice-http-endpoint" type="url" value={endpoint} onChange={(e) => setEndpoint(e.target.value)} placeholder="https://voice-bridge.example.com/dial" data-testid="voice-http-endpoint" />
                <p className="field-help">{t("Validated by the egress guard. Private LAN bridges require HERALD_WEBHOOK_PRIVATE_ALLOWLIST.")}</p>
              </div>
              <div className="field">
                <Label>{t("Auth style")}</Label>
                <Seg
                  label={t("Auth style")}
                  value={authStyle}
                  onChange={setAuthStyle}
                  options={[
                    { value: "bearer", label: t("Bearer") },
                    { value: "basic", label: t("Basic") },
                    { value: "none", label: t("None") },
                  ]}
                />
              </div>
              {authStyle === "bearer" && (
                <div className="field">
                  <Label htmlFor="voice-http-api-key">{t("API key")}</Label>
                  <Input id="voice-http-api-key" type="password" value={creds.apiKey} onChange={(e) => updateCreds("apiKey", e.target.value)} placeholder={editing ? t("Leave blank to keep existing") : ""} data-testid="voice-http-api-key" />
                </div>
              )}
              {authStyle === "basic" && (
                <div className="grid gap-4 sm:grid-cols-2">
                  <div className="field">
                    <Label htmlFor="voice-http-user">{t("Username")}</Label>
                    <Input id="voice-http-user" value={creds.username} onChange={(e) => updateCreds("username", e.target.value)} placeholder={editing ? t("Leave blank to keep existing") : ""} data-testid="voice-http-user" />
                  </div>
                  <div className="field">
                    <Label htmlFor="voice-http-pass">{t("Password")}</Label>
                    <Input id="voice-http-pass" type="password" value={creds.password} onChange={(e) => updateCreds("password", e.target.value)} placeholder={editing ? t("Leave blank to keep existing") : ""} data-testid="voice-http-pass" />
                  </div>
                </div>
              )}
              <div className="field">
                <Label htmlFor="voice-http-callback-secret">{t("Callback secret")}</Label>
                <Input id="voice-http-callback-secret" type="password" value={creds.callbackSecret} onChange={(e) => updateCreds("callbackSecret", e.target.value)} placeholder={editing ? t("Leave blank to keep existing") : ""} data-testid="voice-http-callback-secret" />
                <p className="field-help">{t("Required. The bridge signs callbacks with HMAC-SHA256 in X-Herald-Signature.")}</p>
              </div>
            </>
          )}
          <details className="rounded-md border border-border p-3">
            <summary className="cursor-pointer text-sm text-fg-muted">{t("Advanced endpoints (optional)")}</summary>
            <div className="mt-3 grid gap-3">
              <div className="field">
                <Label htmlFor="voice-base-url">{t("Base URL (optional)")}</Label>
                <Input id="voice-base-url" value={baseUrl} onChange={(e) => setBaseUrl(e.target.value)} placeholder={kind === "http" ? t("Not used for HTTP bridges") : "https://api.example.com"} data-testid="voice-base-url" />
              </div>
              {kind === "plivo" && (
                <div className="field">
                  <Label htmlFor="voice-answer-url">{t("Answer URL (optional)")}</Label>
                  <Input id="voice-answer-url" value={answerUrl} onChange={(e) => setAnswerUrl(e.target.value)} placeholder="https://voice-bridge.example.com/answer" data-testid="voice-answer-url" />
                </div>
              )}
            </div>
          </details>
          <label className="flex items-center gap-2 text-sm">
            <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} data-testid="voice-sender-enabled" />
            {t("Enabled")}
          </label>
          {error && <p className="text-sm text-gules-text" role="alert" data-testid="voice-sender-error">{error}</p>}
          <DialogFooter>
            <Button type="button" variant="secondary" onClick={() => onOpenChange(false)}>{t("Cancel")}</Button>
            <Button type="submit" disabled={busy} data-testid="voice-sender-submit">
              {busy ? t("Saving…") : editing ? t("Save changes") : t("Add voice sender")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function WebhooksDialog({ sender, onOpenChange }: { sender: VoiceSender | null; onOpenChange: (open: boolean) => void }) {
  useLocale();
  const origin = typeof window !== "undefined" ? window.location.origin : "https://herald.example.com";
  if (!sender) return null;
  const urls = voiceWebhookUrls(origin, sender);
  return (
    <Dialog open onOpenChange={onOpenChange}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-lg" data-testid="voice-webhooks-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Webhook URL for {name}", { name: sender.name })}</DialogTitle>
          <DialogDescription>{urls.note}</DialogDescription>
        </DialogHeader>
        <div className="grid gap-4">
          <div className="field">
            <span className="field-label">{t("Voice call status and inbound webhook")}</span>
            <div className="flex items-center gap-2">
              <code className="min-w-0 flex-1 overflow-x-auto rounded-md bg-bg-sunken px-3 py-2 font-mono text-xs" data-testid="voice-webhook-url">{urls.feedbackUrl}</code>
              <Button type="button" variant="secondary" size="sm" onClick={() => copyText(urls.feedbackUrl)}>{t("Copy")}</Button>
            </div>
          </div>
          <div className="field">
            <span className="field-label">{t("Sender ID")}</span>
            <div className="flex items-center gap-2">
              <code className="min-w-0 flex-1 overflow-x-auto rounded-md bg-bg-sunken px-3 py-2 font-mono text-xs">{sender.id}</code>
              <CopyButton value={sender.id} label={t("Copy")} />
            </div>
          </div>
          <p className="text-xs text-fg-subtle">
            {t("Point your provider's Voice webhook (or SIP bridge callback) at this URL. Send it from a public HTTPS origin so signature URLs match.")}
          </p>
        </div>
        <DialogFooter>
          <Button onClick={() => onOpenChange(false)}>{t("Done")}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export default function VoiceSenders() {
  useLocale();
  const role = useVoiceRole();
  const canAdmin = canAdminVoice(role);
  const senders = useVoiceSenders();
  const remove = useDeleteVoiceSender();
  const [dialogOpen, setDialogOpen] = useState(false);
  const [editing, setEditing] = useState<VoiceSender | null>(null);
  const [deleting, setDeleting] = useState<VoiceSender | null>(null);
  const [deleteError, setDeleteError] = useState<string | null>(null);
  const [webhooks, setWebhooks] = useState<VoiceSender | null>(null);
  const rows = senders.data?.data ?? [];

  const openCreate = () => {
    setEditing(null);
    setDialogOpen(true);
  };
  const openEdit = (sender: VoiceSender) => {
    setEditing(sender);
    setDialogOpen(true);
  };
  const runDelete = async () => {
    if (!deleting) return;
    setDeleteError(null);
    try {
      await remove.mutateAsync(deleting.id);
      toast.success(t("Voice sender deleted"), { description: deleting.name });
      setDeleting(null);
    } catch (err) {
      setDeleteError(voiceErrorText(err));
    }
  };

  return (
    <div className="grid gap-5">
      <PageHead
        title={t("Voice senders")}
        sub={t("Providers and self-hosted HTTP bridges that place herald's programmable calls.")}
        actions={
          <>
            <CurlButton method="POST" path="/v1/voice/senders" body={{ kind: "http", name: "Office SIP bridge", from_number: "+14155550101" }} />
            <Button disabled={!canAdmin} onClick={openCreate} data-testid="open-create-voice-sender">
              <Plus className="size-4" /> {t("Add sender")}
            </Button>
          </>
        }
      />
      {!canAdmin && (
        <p className="text-sm text-fg-subtle" data-testid="voice-admin-scope-note">
          {t("Managing voice senders needs the voice:admin scope (admins and owners).")}
        </p>
      )}
      {senders.isError ? (
        <ErrorState error={senders.error} retry={() => void senders.refetch()} />
      ) : senders.isPending ? (
        <Loading rows={4} />
      ) : rows.length === 0 ? (
        <Empty
          title={t("No voice senders yet")}
          action={canAdmin ? <Button onClick={openCreate}><Plus className="size-4" /> {t("Add sender")}</Button> : undefined}
        >
          {t("Add Twilio, Telnyx, Plivo, or point herald at your own HTTP SIP/Asterisk/FreeSWITCH bridge.")}
        </Empty>
      ) : (
        <div className="card card-flush overflow-hidden">
          <table className="table table-stack" aria-label={t("Voice senders")} data-testid="voice-senders-table">
            <thead>
              <tr>
                <th scope="col">{t("Name")}</th>
                <th scope="col">{t("Kind")}</th>
                <th scope="col">{t("From")}</th>
                <th scope="col">{t("State")}</th>
                <th scope="col">{t("Updated")}</th>
                <th scope="col">{t("Actions")}</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((s) => (
                <tr key={s.id} data-testid="voice-sender-row">
                  <td>
                    <span className="two">
                      <span>{s.name}</span>
                      <span className="s font-mono">{s.id}</span>
                    </span>
                  </td>
                  <td><VoiceKindChip kind={s.kind} /></td>
                  <td className="font-mono text-sm" data-sm="hide">{s.from_number}</td>
                  <td>
                    <Status status={s.enabled ? "enabled" : "disabled"}>{s.enabled ? t("Enabled") : t("Disabled")}</Status>
                    {s.credentials_set && <span className="s ms-2 text-fg-subtle">{t("Credentials set")}</span>}
                  </td>
                  <td className="subtle" data-sm="hide" title={s.updated_at}>{formatRelative(s.updated_at)}</td>
                  <td className="provider-actions">
                    <div className="flex flex-wrap gap-1">
                      <Button variant="ghost" size="sm" onClick={() => setWebhooks(s)} data-testid={`voice-webhooks-${s.id}`}>
                        <Webhook className="size-3.5" /> {t("Webhooks")}
                      </Button>
                      {canAdmin && (
                        <>
                          <Button variant="ghost" size="sm" onClick={() => openEdit(s)} data-testid={`voice-edit-${s.id}`}>
                            <Pencil className="size-3.5" /> {t("Edit")}
                          </Button>
                          <Button variant="ghost" size="sm" onClick={() => { setDeleteError(null); setDeleting(s); }} data-testid={`voice-delete-${s.id}`}>
                            <Trash2 className="size-3.5" /> {t("Delete")}
                          </Button>
                        </>
                      )}
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {dialogOpen && (
        <SenderDialog
          key={editing?.id ?? "new"}
          open={dialogOpen}
          onOpenChange={setDialogOpen}
          sender={editing}
        />
      )}
      <WebhooksDialog sender={webhooks} onOpenChange={(open) => { if (!open) setWebhooks(null); }} />
      <Dialog open={deleting !== null} onOpenChange={(open) => { if (!open) setDeleting(null); }}>
        <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="voice-delete-dialog">
          <DialogHeader>
            <DialogTitle className="text-lg font-semibold">{t("Delete {name}?", { name: deleting?.name ?? t("voice sender") })}</DialogTitle>
            <DialogDescription>{t("Existing calls keep their history with no sender linked. New calls will need another sender.")}</DialogDescription>
          </DialogHeader>
          {deleteError && <p className="text-sm text-gules-text" role="alert">{deleteError}</p>}
          <DialogFooter>
            <Button variant="secondary" onClick={() => setDeleting(null)}>{t("Keep it")}</Button>
            <Button variant="danger" disabled={remove.isPending} onClick={() => void runDelete()} data-testid="voice-delete-confirm">
              {remove.isPending ? t("Deleting…") : t("Delete sender")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
