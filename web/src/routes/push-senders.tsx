import { Plus } from "lucide-react";
import { useState, type FormEvent } from "react";
import { toast } from "sonner";
import { useQueryClient } from "@tanstack/react-query";

import { Empty, ErrorState, Loading, PageHead } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { formatRelative } from "@/lib/format";
import { t, useLocale } from "@/lib/i18n";
import { createPushSender, deletePushSender, testPushSender, updatePushSender, type PushSender, type PushSenderKind } from "@/lib/push";
import { useProject } from "@/lib/project";
import { canWritePush, errorText, useProjectRole, usePushSenders } from "./push-shared";

function kindLabel(kind: string): string {
  if (kind === "fcm") return "Firebase (FCM)";
  if (kind === "apns") return "Apple (APNs)";
  return kind;
}

function configSummary(snd: PushSender): string {
  const c = snd.config ?? {};
  if (snd.kind === "fcm") return typeof c.project_id === "string" ? c.project_id : "—";
  const parts = [c.team_id, c.key_id, c.bundle_id].filter((v) => typeof v === "string" && v !== "");
  return parts.length ? parts.join(" · ") : "—";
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
        <div className="card card-flush overflow-hidden">
          <table className="table table-stack" aria-label={t("Push senders")} data-testid="push-senders-table">
            <thead>
              <tr>
                <th>{t("Name")}</th>
                <th>{t("Kind")}</th>
                <th>{t("Configuration")}</th>
                <th>{t("Credentials")}</th>
                <th>{t("Status")}</th>
                <th>{t("Created")}</th>
                <th aria-label={t("Actions")} />
              </tr>
            </thead>
            <tbody>
              {rows.map((snd) => (
                <tr key={snd.id} data-testid="push-sender-row">
                  <td>{snd.name}</td>
                  <td>{kindLabel(snd.kind)}</td>
                  <td className="font-mono text-sm">{configSummary(snd)}</td>
                  <td>{snd.credentials_set ? t("Stored") : "—"}</td>
                  <td>{snd.enabled ? t("Enabled") : t("Disabled")}</td>
                  <td title={snd.created_at}>{formatRelative(snd.created_at)}</td>
                  <td className="num">
                    <div className="flex justify-end gap-2">
                      <Button variant="secondary" size="sm" disabled={!canWrite || testing === snd.id} onClick={() => void test(snd)} data-testid={`push-sender-test-${snd.id}`}>
                        {testing === snd.id ? t("Testing…") : t("Test")}
                      </Button>
                      <Button variant="secondary" size="sm" disabled={!canWrite || toggling === snd.id} onClick={() => void toggle(snd)} data-testid={`push-sender-toggle-${snd.id}`}>
                        {snd.enabled ? t("Disable") : t("Enable")}
                      </Button>
                      <Button variant="danger" size="sm" disabled={!canWrite || deleting === snd.id} onClick={() => void remove(snd)} data-testid={`push-sender-delete-${snd.id}`}>
                        {t("Delete")}
                      </Button>
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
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
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const reset = () => {
    setName(""); setProjectId(""); setServiceEmail(""); setTeamId(""); setKeyId(""); setBundleId("");
    setProduction(false); setPrivateKey(""); setError(null);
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
          : { team_id: teamId.trim(), key_id: keyId.trim(), bundle_id: bundleId.trim(), production },
        credentials: {
          service_account_email: kind === "fcm" ? serviceEmail : undefined,
          private_key: privateKey,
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
            <select
              id="push-sender-kind"
              className="h-9 rounded-md border border-border bg-bg px-3 text-sm"
              value={kind}
              onChange={(e) => { const v = e.target.value; if (v === "fcm" || v === "apns") setKind(v); }}
              data-testid="push-sender-kind"
            >
              <option value="fcm">{t("Firebase (FCM)")}</option>
              <option value="apns">{t("Apple (APNs)")}</option>
            </select>
          </div>
          <div className="field">
            <Label htmlFor="push-sender-name">{t("Name")}</Label>
            <Input id="push-sender-name" required value={name} onChange={(e) => setName(e.target.value)} placeholder="Acme mobile app" data-testid="push-sender-name" />
          </div>
          {kind === "fcm" ? (
            <>
              <div className="field">
                <Label htmlFor="push-fcm-project">{t("Firebase project ID")}</Label>
                <Input id="push-fcm-project" required value={projectId} onChange={(e) => setProjectId(e.target.value)} placeholder="my-app" data-testid="push-fcm-project" />
              </div>
              <div className="field">
                <Label htmlFor="push-fcm-email">{t("Service account email")}</Label>
                <Input id="push-fcm-email" required value={serviceEmail} onChange={(e) => setServiceEmail(e.target.value)} placeholder="firebase-adminsdk@my-app.iam.gserviceaccount.com" data-testid="push-fcm-email" />
              </div>
            </>
          ) : (
            <>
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
              <label className="flex items-center gap-2 text-sm">
                <input type="checkbox" checked={production} onChange={(e) => setProduction(e.target.checked)} data-testid="push-apns-production" />
                {t("Production (uncheck for the Apple sandbox)")}
              </label>
            </>
          )}
          <div className="field">
            <Label htmlFor="push-sender-private-key">{t("Private key (PEM)")}</Label>
            <Textarea id="push-sender-private-key" required value={privateKey} onChange={(e) => setPrivateKey(e.target.value)} rows={5} className="font-mono text-xs" data-testid="push-sender-private-key" />
          </div>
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
