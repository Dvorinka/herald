import { useState, type FormEvent } from "react";
import { toast } from "sonner";

import type { Schemas } from "@/api/client";
import { useCampaignSettings, useUpdateCampaignSettings } from "@/api/queries/campaigns";
import { ErrorState, Loading, Seg, errorText } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { NumberField } from "@/components/ui/number-field";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { t, useLocale } from "@/lib/i18n";

type Settings = Schemas["CampaignSettings"];

/** Only the fields that changed, or null when nothing did. */
export function campaignBody(cur: Settings, next: Settings): Schemas["CampaignSettingsUpdate"] | null {
  const before = new Map(Object.entries(cur));
  const body = Object.fromEntries(Object.entries(next).filter(([k, v]) => before.get(k) !== v));
  return Object.keys(body).length > 0 ? body : null;
}

export function CampaignsTab() {
  useLocale();
  const q = useCampaignSettings();
  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  if (!q.data) return <Loading rows={3} />;
  return <CampaignForm key={JSON.stringify(q.data)} cur={q.data} />;
}

// The footer speaks the recipients' language, not the dashboard's.
const FOOTER = {
  en: { unsubscribe: "Unsubscribe", preferences: "Email preferences", privacy: "Privacy" },
  cs: { unsubscribe: "Odhlásit odběr", preferences: "Nastavení e-mailů", privacy: "Ochrana soukromí" },
} as const;

function CampaignForm({ cur }: { cur: Settings }) {
  const update = useUpdateCampaignSettings();
  const [f, setF] = useState(cur);
  const [error, setError] = useState<string | null>(null);
  const set = <K extends keyof Settings>(k: K, v: Settings[K]) => setF((x) => ({ ...x, [k]: v }));
  const body = campaignBody(cur, f);
  const words = FOOTER[f.locale];
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!body) return;
    setError(null);
    try {
      await update.mutateAsync(body);
      toast.success(t("Campaign settings saved"));
    } catch (err) {
      setError(errorText(err));
    }
  };
  const guards = [
    { key: "auto_footer", title: t("Automatic footer"), text: t("Adds your sender identity and an unsubscribe link whenever a template lacks one.") },
    { key: "reputation_guard", title: t("Reputation guard"), text: t("Automatically pauses a broadcast if bounces or complaints cross your alert thresholds.") },
    { key: "require_checks", title: t("Require passing checks"), text: t("Prevents launching a broadcast until every pre-send compliance check passes.") },
  ] as const;
  return (
    <form className="campaign-grid mt-6" onSubmit={(e) => void submit(e)} data-testid="campaign-settings">
      <div className="grid gap-10">
        <fieldset className="phase">
          <legend>{t("Sender identity")}</legend>
          <p className="field-help mb-4">{t("Anti-spam laws (CAN-SPAM, GDPR, CASL) require bulk mail to identify the sender with a physical postal address.")}</p>
          <div className="grid gap-4">
            <div className="field"><Label htmlFor="cs-name">{t("Legal name")}</Label><Input id="cs-name" maxLength={200} value={f.legal_name} onChange={(e) => set("legal_name", e.target.value)} data-testid="campaign-legal-name" /></div>
            <div className="field"><Label htmlFor="cs-address">{t("Postal address")}</Label><Textarea id="cs-address" rows={2} maxLength={500} value={f.postal_address} onChange={(e) => set("postal_address", e.target.value)} /></div>
            <div className="field"><Label htmlFor="cs-privacy">{t("Privacy notice URL")}</Label><Input id="cs-privacy" type="url" value={f.privacy_url} onChange={(e) => set("privacy_url", e.target.value)} placeholder="https://example.com/privacy" /></div>
            <div className="field"><span className="field-label">{t("Footer language")}</span><div><Seg label={t("Footer language")} value={f.locale} onChange={(v) => set("locale", v)} options={[{ value: "en", label: "English" }, { value: "cs", label: "Čeština" }]} /></div></div>
          </div>
        </fieldset>
        <fieldset className="phase">
          <legend>{t("Protection")}</legend>
          <div className="guards">
            {guards.map((g) => (
              <div key={g.key} className="guard" aria-label={g.title} data-on={f[g.key] || undefined}>
                <Checkbox id={`campaign-${g.key}`} checked={f[g.key]} onCheckedChange={(v) => set(g.key, v)} aria-label={g.title} data-testid={`campaign-${g.key}`} />
                <label htmlFor={`campaign-${g.key}`} className="cursor-pointer"><b>{g.title}</b><span>{g.text}</span></label>
              </div>
            ))}
          </div>
          <div className="field mt-6">
            <span className="field-label">{t("Frequency cap")}</span>
            <div className="flex flex-wrap items-center gap-2 text-sm text-fg-muted">
              {t("At most")}
              <NumberField aria-label={t("Broadcasts per contact")} min={0} max={1000} className="w-24" value={f.frequency_cap} onChange={(e) => set("frequency_cap", Number(e.target.value))} />
              {t("broadcasts per contact every")}
              <NumberField aria-label={t("Days")} min={1} max={365} className="w-24" value={f.frequency_days} onChange={(e) => set("frequency_days", Number(e.target.value))} />
              {t("days")}
            </div>
            <p className="field-help">{t("0 turns the cap off.")}</p>
          </div>
        </fieldset>
      </div>
      <aside className="ticket" aria-label={t("Footer preview")}>
        <p className="ticket-k">{t("Footer preview")}</p>
        {f.auto_footer ? (
          <div className="foot-proof" lang={f.locale}>
            <p>{f.legal_name || t("Your legal name")}</p>
            <p className="whitespace-pre-line">{f.postal_address || t("Your postal address")}</p>
            <p className="foot-links"><u>{words.unsubscribe}</u><u>{words.preferences}</u>{f.privacy_url && <u>{words.privacy}</u>}</p>
          </div>
        ) : <p className="text-sm text-fg-muted">{t("Off. Each template must carry its own unsubscribe link.")}</p>}
        {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        <Button type="submit" disabled={!body || update.isPending} data-testid="campaign-save">{t("Save campaign settings")}</Button>
      </aside>
    </form>
  );
}
