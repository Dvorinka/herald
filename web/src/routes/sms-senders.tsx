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
  type CreateSmsSenderForm,
  type SmsSender,
  type SmsSenderKind,
} from "@/lib/sms";
import { SmsTokenDialog, canAdminSms, errorText, useProjectRole, useSmsSenders } from "./sms-shared";

const KINDS: { value: SmsSenderKind; label: string }[] = [
  { value: "twilio", label: "Twilio" },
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
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const reset = () => {
    setKind("twilio");
    setName(""); setFromNumber(""); setAccountSid(""); setAuthToken("");
    setEndpoint(""); setAuthStyle("bearer"); setUsername(""); setPassword(""); setApiKey("");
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
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-lg" data-testid="create-sms-sender-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Add SMS sender")}</DialogTitle>
          <DialogDescription>{t("Credentials are stored by herald and never shown again.")}</DialogDescription>
        </DialogHeader>
        <form className="grid gap-4" onSubmit={(e) => void submit(e)}>
          <div className="field">
            <span className="field-label">{t("Kind")}</span>
            <Seg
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
              </div>
              <div className="field">
                <Label htmlFor="sms-http-auth-style">{t("Auth style")}</Label>
                <select id="sms-http-auth-style" className="h-9 rounded-md border border-border bg-bg px-3 text-sm" value={authStyle} onChange={(e) => setAuthStyle(e.target.value)} data-testid="sms-http-auth-style">
                  <option value="bearer">{t("Bearer token")}</option>
                  <option value="basic">{t("Basic auth")}</option>
                  <option value="api_key">{t("API key")}</option>
                  <option value="none">{t("None")}</option>
                </select>
              </div>
              {authStyle === "bearer" && (
                <div className="field">
                  <Label htmlFor="sms-http-token">{t("Bearer token")}</Label>
                  <Input id="sms-http-token" type="password" value={authToken} onChange={(e) => setAuthToken(e.target.value)} data-testid="sms-http-token" />
                </div>
              )}
              {authStyle === "basic" && (
                <>
                  <div className="field">
                    <Label htmlFor="sms-http-username">{t("Username")}</Label>
                    <Input id="sms-http-username" value={username} onChange={(e) => setUsername(e.target.value)} data-testid="sms-http-username" />
                  </div>
                  <div className="field">
                    <Label htmlFor="sms-http-password">{t("Password")}</Label>
                    <Input id="sms-http-password" type="password" value={password} onChange={(e) => setPassword(e.target.value)} data-testid="sms-http-password" />
                  </div>
                </>
              )}
              {authStyle === "api_key" && (
                <div className="field">
                  <Label htmlFor="sms-http-api-key">{t("API key")}</Label>
                  <Input id="sms-http-api-key" type="password" value={apiKey} onChange={(e) => setApiKey(e.target.value)} data-testid="sms-http-api-key" />
                </div>
              )}
            </>
          )}
          {kind === "android" && (
            <p className="field-help">
              {t("herald creates a device token. Install the herald SMS agent app on the phone and paste the token there; the phone's own number becomes the sender.")}
            </p>
          )}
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

export default function SmsSenders() {
  useLocale();
  const project = useProject();
  const qc = useQueryClient();
  const role = useProjectRole();
  const canAdmin = canAdminSms(role);
  const senders = useSmsSenders();
  const [createOpen, setCreateOpen] = useState(false);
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
          {t("Add a Twilio account, an HTTP gateway, or an Android phone to send text messages.")}
        </Empty>
      ) : (
        <div className="card card-flush overflow-hidden">
          <table className="table table-stack" aria-label={t("SMS senders")} data-testid="sms-senders-table">
            <thead>
              <tr>
                <th>{t("Name")}</th>
                <th>{t("Kind")}</th>
                <th>{t("From")}</th>
                <th>{t("State")}</th>
                <th>{t("Device")}</th>
                <th>{t("Actions")}</th>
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
                    <td className="font-mono text-sm">{s.from_number ?? "—"}</td>
                    <td>
                      <Status status={s.enabled ? "enabled" : "disabled"}>{s.enabled ? t("Enabled") : t("Disabled")}</Status>
                      {s.credentials_set && <span className="s ms-2 text-fg-subtle">{t("Credentials set")}</span>}
                    </td>
                    <td>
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
                    <td>
                      <div className="flex flex-wrap gap-1">
                        {(s.kind === "twilio" || s.kind === "http") && (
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
