import { useState, type FormEvent } from "react";
import { toast } from "sonner";

import type { Schemas } from "@/api/client";
import { useAuditCheckpoint, useSecuritySettings, useUpdateSecuritySettings } from "@/api/queries/settings";
import { ErrorState, Loading, errorText } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { SwitchButton } from "@/components/ui/switch";
import { t, useLocale } from "@/lib/i18n";

export function SecuritySettingsTab() {
  useLocale();
  const q = useSecuritySettings();
  const checkpoint = useAuditCheckpoint();
  const [cp, setCp] = useState<Schemas["AuditCheckpoint"] | null>(null);

  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  if (!q.data) return <Loading rows={4} />;

  return (
    <div className="stack" data-testid="security-settings-tab">
      <SecuritySettingsForm key={JSON.stringify(q.data)} cur={q.data} />
      <section className="card p-5 space-y-3" data-testid="audit-checkpoint-card">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h3 className="text-base font-semibold">{t("Audit checkpoint")}</h3>
            <p className="text-xs text-fg-muted">
              {t("Export the current audit chain head and verify its ML-DSA-65 signature offline with herald audit verify-checkpoint.")}
            </p>
          </div>
          <Button
            variant="secondary"
            size="sm"
            disabled={checkpoint.isPending}
            onClick={() => void checkpoint.mutateAsync().then(setCp).catch((err) => toast.error(errorText(err)))}
          >
            {t("Fetch checkpoint")}
          </Button>
        </div>
        {cp && (
          <pre className="mono overflow-x-auto rounded-md border border-border bg-bg-subtle p-3 text-xs">
            {JSON.stringify(cp, null, 2)}
          </pre>
        )}
      </section>
    </div>
  );
}

function SecuritySettingsForm({ cur }: { cur: Schemas["SecuritySettings"] }) {
  useLocale();
  const update = useUpdateSecuritySettings();
  const [requireTotp, setRequireTotp] = useState(cur.require_totp);
  const [encryptBodies, setEncryptBodies] = useState(cur.encrypt_bodies_at_rest);
  const [siemEnabled, setSiemEnabled] = useState(cur.siem_enabled);
  const [siemUrl, setSiemUrl] = useState("");
  const [error, setError] = useState<string | null>(null);

  const dirty =
    requireTotp !== cur.require_totp ||
    encryptBodies !== cur.encrypt_bodies_at_rest ||
    siemEnabled !== cur.siem_enabled ||
    siemUrl.trim() !== "";

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!dirty) return;
    setError(null);
    const body: Schemas["SecuritySettingsUpdate"] = {};
    if (requireTotp !== cur.require_totp) body.require_totp = requireTotp;
    if (encryptBodies !== cur.encrypt_bodies_at_rest) body.encrypt_bodies_at_rest = encryptBodies;
    if (siemEnabled !== cur.siem_enabled) body.siem_enabled = siemEnabled;
    if (siemUrl.trim() !== "") body.siem_webhook_url = siemUrl.trim();
    try {
      await update.mutateAsync(body);
      setSiemUrl("");
      toast.success(t("Security policy saved"));
    } catch (err) {
      setError(errorText(err));
    }
  };

  return (
    <form className="card p-5 space-y-5" onSubmit={(e) => void submit(e)} data-testid="security-settings-form">
      <div className="space-y-4">
        <div className="flex items-start justify-between gap-4 text-sm">
          <span>
            <span className="font-medium block">{t("Require authenticator 2FA for dashboard sessions")}</span>
            <span className="text-xs text-fg-muted">{t("Blocks project routes until a member enables TOTP; account enrollment stays reachable.")}</span>
          </span>
          <SwitchButton
            checked={requireTotp}
            onToggle={() => setRequireTotp((v) => !v)}
            label={t("Require authenticator 2FA for dashboard sessions")}
            testId="security-require-totp"
          />
        </div>

        <div className="flex items-start justify-between gap-4 text-sm">
          <span>
            <span className="font-medium block">{t("Encrypt new message bodies at rest (hbenc1)")}</span>
            <span className="text-xs text-fg-muted">
              {cur.instance_encrypt_bodies_at_rest
                ? t("Instance default encryption is already enabled globally.")
                : t("Applies HKDF-scoped encryption to new inbound raw MIME and outbound email bodies in this project.")}
            </span>
          </span>
          <SwitchButton
            checked={encryptBodies}
            onToggle={() => setEncryptBodies((v) => !v)}
            label={t("Encrypt new message bodies at rest (hbenc1)")}
            testId="security-encrypt-bodies"
          />
        </div>

        <div className="flex items-start justify-between gap-4 text-sm">
          <span>
            <span className="font-medium block">{t("Forward durable audit records to SIEM")}</span>
            <span className="text-xs text-fg-muted">
              {t("Streams signed audit batches over netguard; last forwarded seq: {seq}.", { seq: String(cur.siem_last_seq) })}
            </span>
          </span>
          <SwitchButton
            checked={siemEnabled}
            onToggle={() => setSiemEnabled((v) => !v)}
            label={t("Forward durable audit records to SIEM")}
            testId="security-siem-enabled"
          />
        </div>

        <div className="field max-w-xl">
          <Label htmlFor="siem-webhook-url">{t("SIEM webhook URL (write-only)")}</Label>
          <Input
            id="siem-webhook-url"
            type="url"
            placeholder={cur.siem_webhook_set ? t("Configured (enter URL to replace)") : "https://siem.example.com/ingest"}
            value={siemUrl}
            onChange={(e) => setSiemUrl(e.target.value)}
          />
          <p className="field-help">
            {cur.siem_webhook_set ? t("A SIEM destination URL is sealed at rest.") : t("No SIEM destination URL configured yet.")}
          </p>
        </div>
      </div>

      {error && <p className="text-sm text-gules" role="alert">{error}</p>}

      <div className="actions">
        <Button type="submit" disabled={!dirty || update.isPending}>{t("Save security policy")}</Button>
        {cur.siem_webhook_set && (
          <Button
            type="button"
            variant="ghost"
            disabled={update.isPending}
            onClick={() => void update.mutateAsync({ siem_webhook_url: "" }).then(() => toast.success(t("SIEM URL cleared"))).catch((err) => setError(errorText(err)))}
          >
            {t("Clear SIEM URL")}
          </Button>
        )}
      </div>
    </form>
  );
}
