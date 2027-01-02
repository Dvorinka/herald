import { Select } from "@/components/ui/select";
import { Bell, PlugZap, Plus, Trash2 } from "lucide-react";
import { useState, type FormEvent } from "react";
import { toast } from "sonner";
import { useQueryClient } from "@tanstack/react-query";

import { Empty, ErrorState, Loading, PageHead } from "@/components/common";
import { CredentialFileDrop, parseAppleP8File, parseFirebaseServiceAccount } from "@/components/smart-connect";
import { UnitCard } from "@/components/unit-card";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { SwitchButton } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { formatRelative } from "@/lib/format";
import { t, useLocale } from "@/lib/i18n";
import { createPushSender, deletePushSender, testPushSender, updatePushSender, type PushSender, type PushSenderKind } from "@/lib/push";
import { useProject } from "@/lib/project";
import { canWritePush, errorText, useProjectRole, usePushSenders } from "./push-shared";

function kindLabel(kind: string): string {
  if (kind === "fcm") return "Firebase (FCM)";
  if (kind === "apns") return "Apple (APNs)";
  if (kind === "ntfy") return "ntfy";
  if (kind === "gotify") return "Gotify";
  return kind;
}

function configSummary(snd: PushSender): string {
  const c = snd.config ?? {};
  if (snd.kind === "fcm") return typeof c.project_id === "string" ? c.project_id : "-";
  if (snd.kind === "ntfy" || snd.kind === "gotify") return typeof c.server_url === "string" ? c.server_url : "-";
  const parts = [c.team_id, c.key_id, c.bundle_id].filter((v) => typeof v === "string" && v !== "");
  return parts.length ? parts.join(" · ") : "-";
}

export default function PushSenders() {
  useLocale();
  const project = useProject();
  const qc = useQueryClient();
  const role = useProjectRole();
  const canWrite = canWritePush(role);
  const [createOpen, setCreateOpen] = useState(false);
  const [testing, setTesting] = useState("");
  const [toggling, setToggling] = useState("");
  const [deleting, setDeleting] = useState("");
  const [error, setError] = useState<string | null>(null);
  const senders = usePushSenders();
  const rows = senders.data?.data ?? [];

  const invalidate = () => void qc.invalidateQueries({ queryKey: ["push-senders", project] });

  const test = async (snd: PushSender) => {
    setTesting(snd.id);
    setError(null);
    try {
      await testPushSender(project, snd.id);
      toast.success(t("Push sender probe passed"), { description: `${kindLabel(snd.kind)} · ${snd.name}` });
    } catch (err) {
      setError(errorText(err));
    } finally {
      setTesting("");
    }
  };

  const toggle = async (snd: PushSender) => {
    setToggling(snd.id);
    setError(null);
    try {
      await updatePushSender(project, snd.id, { enabled: !snd.enabled });
      invalidate();
    } catch (err) {
      setError(errorText(err));
    } finally {
      setToggling("");
    }
  };

  const remove = async (snd: PushSender) => {
    setDeleting(snd.id);
    setError(null);
    try {
      await deletePushSender(project, snd.id);
      invalidate();
      toast.success(t("Push sender deleted"), { description: snd.name });
    } catch (err) {
      setError(errorText(err));
    } finally {
      setDeleting("");
    }
  };

  return (
    <div className="grid gap-5">
      <PageHead
        title={t("Push senders")}
        sub={t("Firebase and Apple senders herald delivers device notifications through.")}
        actions={
          <Button disabled={!canWrite} onClick={() => setCreateOpen(true)} data-testid="open-create-push-sender">
            <Plus className="size-4" /> {t("Add push sender")}
          </Button>
        }
      />
      {!canWrite && (
        <p className="text-sm text-fg-subtle" data-testid="push-sender-write-scope-note">
          {t("Managing push senders needs the push:write scope (or a non-viewer project role).")}
        </p>
      )}
      {error && <p className="text-sm text-gules-text" role="alert" data-testid="push-sender-error">{error}</p>}

      {senders.isError ? (
        <ErrorState error={senders.error} retry={() => void senders.refetch()} />
      ) : senders.isPending ? (
        <Loading rows={5} />
      ) : rows.length === 0 ? (
        <Empty
          title={t("No push senders yet")}
          action={canWrite ? <Button onClick={() => setCreateOpen(true)} data-testid="open-create-push-sender-empty"><Plus className="size-4" /> {t("Add push sender")}</Button> : undefined}
        >
          {t("Add a Firebase or Apple sender, then register device subscriptions bound to it.")}
        </Empty>
      ) : (
        <ul className="units" aria-label={t("Push senders")} data-testid="push-senders-table">
          {rows.map((snd) => (
            <UnitCard
              key={snd.id} testId="push-sender-row" icon={<Bell />} name={snd.name} kind={kindLabel(snd.kind)} figure={configSummary(snd)} id={snd.id} off={!snd.enabled}
              state={<SwitchButton checked={snd.enabled} disabled={!canWrite || toggling === snd.id} onToggle={() => void toggle(snd)} label={snd.enabled ? t("Disable {name}", { name: snd.name }) : t("Enable {name}", { name: snd.name })} testId={`push-sender-toggle-${snd.id}`} />}
              facts={[{ k: t("Credentials"), v: snd.credentials_set ? t("Stored") : "-" }, { k: t("Created"), v: formatRelative(snd.created_at), title: snd.created_at }]}
              acts={
                    <div className="acts">
                      <Button variant="ghost" size="icon-sm" aria-label={t("Test connection")} disabled={!canWrite || testing === snd.id} onClick={() => void test(snd)} data-testid={`push-sender-test-${snd.id}`}><PlugZap /></Button>
                      <Button variant="ghost" size="icon-sm" className="act-danger" aria-label={t("Delete")} disabled={!canWrite || deleting === snd.id} onClick={() => void remove(snd)} data-testid={`push-sender-delete-${snd.id}`}><Trash2 /></Button>
                    </div>
              }
            />
          ))}
        </ul>
      )}

      <CreatePushSenderDialog open={createOpen} onOpenChange={setCreateOpen} />
    </div>
  );
}

function CreatePushSenderDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  useLocale();
  const project = useProject();
  const qc = useQueryClient();
  const [kind, setKind] = useState<PushSenderKind>("fcm");
  const [name, setName] = useState("");
  const [projectId, setProjectId] = useState("");
  const [serviceEmail, setServiceEmail] = useState("");
  const [teamId, setTeamId] = useState("");
  const [keyId, setKeyId] = useState("");
  const [bundleId, setBundleId] = useState("");
  const [production, setProduction] = useState(false);
  const [privateKey, setPrivateKey] = useState("");
  const [serverUrl, setServerUrl] = useState("");
  const [topic, setTopic] = useState("");
  const [token, setToken] = useState("");
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const reset = () => {
    setName(""); setProjectId(""); setServiceEmail(""); setTeamId(""); setKeyId(""); setBundleId("");
    setProduction(false); setPrivateKey(""); setServerUrl(""); setTopic(""); setToken(""); setUsername(""); setPassword(""); setError(null);
  };
  const close = (next: boolean) => { onOpenChange(next); if (!next) reset(); };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    setBusy(true);
    try {
      await createPushSender(project, {
        name,
        kind,
        config: kind === "fcm"
          ? { project_id: projectId.trim() }
          : kind === "ntfy"
            ? { server_url: serverUrl.trim(), ...(topic.trim() !== "" ? { topic: topic.trim() } : {}) }
            : kind === "gotify"
              ? { server_url: serverUrl.trim() }
              : { team_id: teamId.trim(), key_id: keyId.trim(), bundle_id: bundleId.trim(), production },
        credentials: {
          service_account_email: kind === "fcm" ? serviceEmail : undefined,
          private_key: kind === "fcm" || kind === "apns" ? privateKey : undefined,
          token: kind === "ntfy" || kind === "gotify" ? (token || undefined) : undefined,
          username: kind === "ntfy" ? (username || undefined) : undefined,
          password: kind === "ntfy" ? (password || undefined) : undefined,
        },
      });
      void qc.invalidateQueries({ queryKey: ["push-senders", project] });
      toast.success(t("Push sender added"), { description: name.trim() });
      close(false);
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={close}>
      <DialogContent className="max-h-[calc(100dvh-2rem)] gap-5 overflow-y-auto rounded-[20px] p-6 sm:max-w-lg" data-testid="create-push-sender-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Add push sender")}</DialogTitle>
          <DialogDescription>{t("Credentials are sealed at rest and never shown again.")}</DialogDescription>
        </DialogHeader>
        <form className="grid gap-4" onSubmit={(e) => void submit(e)}>
          <div className="field">
            <Label htmlFor="push-sender-kind">{t("Kind")}</Label>
            <Select
              id="push-sender-kind"
              className="h-9 rounded-md border border-border bg-bg px-3 text-sm"
              value={kind}
              onChange={(e) => { const v = e.target.value; if (v === "fcm" || v === "apns" || v === "ntfy" || v === "gotify") setKind(v); }}
              data-testid="push-sender-kind"
            >
              <option value="fcm">{t("Firebase (FCM)")}</option>
              <option value="apns">{t("Apple (APNs)")}</option>
              <option value="ntfy">{t("ntfy")}</option>
              <option value="gotify">{t("Gotify")}</option>
            </Select>
          </div>
          <div className="field">
            <Label htmlFor="push-sender-name">{t("Name")}</Label>
            <Input id="push-sender-name" required value={name} onChange={(e) => setName(e.target.value)} placeholder="Acme mobile app" data-testid="push-sender-name" />
          </div>
          {kind === "fcm" ? (
            <>
              <CredentialFileDrop
                accept=".json,application/json"
                label={t("Drop or pick Firebase service-account JSON")}
                testId="push-fcm-json-drop"
                onFile={(_name, content) => {
                  const parsed = parseFirebaseServiceAccount(content);
                  if (!parsed) {
                    toast.error(t("Could not parse Firebase service-account JSON."));
                    return;
                  }
                  setProjectId(parsed.projectId);
                  setServiceEmail(parsed.clientEmail);
                  setPrivateKey(parsed.privateKey);
                  toast.success(t("Loaded Firebase service account"));
                }}
              />
              <div className="field">
                <Label htmlFor="push-fcm-project">{t("Firebase project ID")}</Label>
                <Input id="push-fcm-project" required value={projectId} onChange={(e) => setProjectId(e.target.value)} placeholder="my-app" data-testid="push-fcm-project" />
              </div>
              <div className="field">
                <Label htmlFor="push-fcm-email">{t("Service account email")}</Label>
                <Input id="push-fcm-email" required value={serviceEmail} onChange={(e) => setServiceEmail(e.target.value)} placeholder="firebase-adminsdk@my-app.iam.gserviceaccount.com" data-testid="push-fcm-email" />
              </div>
            </>
          ) : kind === "ntfy" || kind === "gotify" ? (
            <>
              <div className="field">
                <Label htmlFor="push-sender-server-url">{t("Server URL")}</Label>
                <Input id="push-sender-server-url" required value={serverUrl} onChange={(e) => setServerUrl(e.target.value)} placeholder={kind === "ntfy" ? "https://ntfy.sh" : "https://gotify.example.com"} data-testid="push-sender-server-url" />
              </div>
              {kind === "ntfy" && (
                <>
                  <div className="field">
                    <Label htmlFor="push-sender-topic">{t("Topic (optional)")}</Label>
                    <Input id="push-sender-topic" value={topic} onChange={(e) => setTopic(e.target.value)} placeholder={t("Subscription endpoint is the topic when blank")} data-testid="push-sender-topic" />
                  </div>
                  <div className="field">
                    <Label htmlFor="push-sender-token">{t("Access token (optional)")}</Label>
                    <Input id="push-sender-token" type="password" autoComplete="new-password" value={token} onChange={(e) => setToken(e.target.value)} data-testid="push-sender-token" />
                  </div>
                  <div className="grid grid-cols-2 gap-3">
                    <div className="field">
                      <Label htmlFor="push-sender-username">{t("Username (optional)")}</Label>
                      <Input id="push-sender-username" autoComplete="off" value={username} onChange={(e) => setUsername(e.target.value)} data-testid="push-sender-username" />
                    </div>
                    <div className="field">
                      <Label htmlFor="push-sender-password">{t("Password (optional)")}</Label>
                      <Input id="push-sender-password" type="password" autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} data-testid="push-sender-password" />
                    </div>
                  </div>
                </>
              )}
              {kind === "gotify" && (
                <div className="field">
                  <Label htmlFor="push-sender-token">{t("Application token")}</Label>
                  <Input id="push-sender-token" type="password" required autoComplete="new-password" value={token} onChange={(e) => setToken(e.target.value)} data-testid="push-sender-token" />
                </div>
              )}
            </>
          ) : (
            <>
              <CredentialFileDrop
                accept=".p8,text/plain"
                label={t("Drop or pick Apple AuthKey .p8 file")}
                testId="push-apns-p8-drop"
                onFile={(filename, content) => {
                  const parsed = parseAppleP8File(filename, content);
                  if (!parsed) {
                    toast.error(t("Could not parse Apple .p8 private key."));
                    return;
                  }
                  if (parsed.keyId) setKeyId(parsed.keyId);
                  setPrivateKey(parsed.privateKey);
                  toast.success(t("Loaded Apple .p8 signing key"));
                }}
              />
              <div className="field">
                <Label htmlFor="push-apns-team">{t("Team ID")}</Label>
                <Input id="push-apns-team" required value={teamId} onChange={(e) => setTeamId(e.target.value)} data-testid="push-apns-team" />
              </div>
              <div className="field">
                <Label htmlFor="push-apns-key">{t("Key ID")}</Label>
                <Input id="push-apns-key" required value={keyId} onChange={(e) => setKeyId(e.target.value)} data-testid="push-apns-key" />
              </div>
              <div className="field">
                <Label htmlFor="push-apns-bundle">{t("Bundle ID")}</Label>
                <Input id="push-apns-bundle" required value={bundleId} onChange={(e) => setBundleId(e.target.value)} placeholder="com.example.app" data-testid="push-apns-bundle" />
              </div>
              <div className="flex items-center gap-2 text-sm">
                <Checkbox id="push-apns-production" checked={production} onCheckedChange={setProduction} data-testid="push-apns-production" />
                <label htmlFor="push-apns-production">{t("Production (uncheck for the Apple sandbox)")}</label>
              </div>
            </>
          )}
          {(kind === "fcm" || kind === "apns") && (
            <div className="field">
              <Label htmlFor="push-sender-private-key">{t("Private key (PEM)")}</Label>
              <Textarea id="push-sender-private-key" required value={privateKey} onChange={(e) => setPrivateKey(e.target.value)} rows={5} className="font-mono text-xs" data-testid="push-sender-private-key" />
            </div>
          )}
          {error && <p className="text-sm text-gules-text" role="alert" data-testid="create-push-sender-error">{error}</p>}
          <DialogFooter>
            <Button type="button" variant="secondary" onClick={() => close(false)}>{t("Cancel")}</Button>
            <Button type="submit" disabled={busy} data-testid="create-push-sender-submit">
              {busy ? t("Adding…") : t("Add push sender")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
