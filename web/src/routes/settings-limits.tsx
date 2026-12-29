import { useState, type FormEvent } from "react";
import { toast } from "sonner";

import type { Schemas } from "@/api/client";
import { useUpdateUsageLimits, useUsageLimits } from "@/api/queries/settings";
import { ErrorState, Loading, errorText } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { t, useLocale } from "@/lib/i18n";

type Limits = Schemas["UsageLimits"];

/** Only the fields that changed, or null when nothing did. */
export function usageLimitsBody(cur: Limits, next: Limits): Schemas["UsageLimitsUpdate"] | null {
  const body: Schemas["UsageLimitsUpdate"] = {};
  for (const key of ["monthly_message_limit", "sms_daily_limit", "voice_daily_limit", "usage_alert_percent"] as const) {
    if (cur[key] !== next[key]) body[key] = next[key];
  }
  return Object.keys(body).length > 0 ? body : null;
}

export function UsageLimitsTab() {
  useLocale();
  const q = useUsageLimits();
  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  if (!q.data) return <Loading rows={3} />;
  return <UsageLimitsForm key={JSON.stringify(q.data)} cur={q.data} />;
}

function UsageLimitsForm({ cur }: { cur: Limits }) {
  const update = useUpdateUsageLimits();
  const [f, setF] = useState(cur);
  const [error, setError] = useState<string | null>(null);
  const set = (key: keyof Limits, raw: string) => {
    const n = raw.trim() === "" ? 0 : Number(raw);
    setF((x) => ({ ...x, [key]: Number.isFinite(n) ? Math.trunc(n) : 0 }));
  };
  const body = usageLimitsBody(cur, f);
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!body) return;
    setError(null);
    try {
      await update.mutateAsync(body);
      toast.success(t("Usage limits saved"));
    } catch (err) {
      setError(errorText(err));
    }
  };
  return (
    <form className="twin" onSubmit={(e) => void submit(e)} data-testid="usage-limits-form">
      <fieldset className="twin-main justify-items-start [&>.field]:w-full" disabled={update.isPending}>
        <div className="field">
          <Label htmlFor="limits-monthly">{t("Monthly message limit")}</Label>
          <Input
            id="limits-monthly"
            type="number"
            min={0}
            max={100000000}
            step={1}
            value={f.monthly_message_limit}
            onChange={(e) => set("monthly_message_limit", e.target.value)}
            data-testid="limits-monthly"
          />
          <p className="field-help">{t("Maximum live emails this project may send each UTC month. 0 turns the project cap off; organization and instance limits still apply.")}</p>
        </div>
        <div className="field">
          <Label htmlFor="limits-sms">{t("SMS daily limit")}</Label>
          <Input
            id="limits-sms"
            type="number"
            min={0}
            max={100000}
            step={1}
            value={f.sms_daily_limit}
            onChange={(e) => set("sms_daily_limit", e.target.value)}
            data-testid="limits-sms"
          />
          <p className="field-help">{t("Leave 0 to use the instance cap. A lower project value always wins.")}</p>
        </div>
        <div className="field">
          <Label htmlFor="limits-voice">{t("Voice daily limit")}</Label>
          <Input
            id="limits-voice"
            type="number"
            min={0}
            max={100000}
            step={1}
            value={f.voice_daily_limit}
            onChange={(e) => set("voice_daily_limit", e.target.value)}
            data-testid="limits-voice"
          />
          <p className="field-help">{t("Leave 0 to use the instance cap. A lower project value always wins.")}</p>
        </div>
        <div className="field">
          <Label htmlFor="limits-alert">{t("Usage alert (%)")}</Label>
          <Input
            id="limits-alert"
            type="number"
            min={0}
            max={100}
            step={1}
            value={f.usage_alert_percent}
            onChange={(e) => set("usage_alert_percent", e.target.value)}
            data-testid="limits-alert"
          />
          <p className="field-help">{t("Alert when monthly email usage reaches this share of the monthly limit. Uses the recipients and webhook from the Alerts tab. 0 disables it.")}</p>
        </div>
        {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        <Button type="submit" disabled={!body || update.isPending} data-testid="limits-save">
          {update.isPending ? t("Saving…") : t("Save usage limits")}
        </Button>
      </fieldset>
      <aside className="ticket" aria-label={t("Usage limits summary")}>
        <p className="ticket-k">{t("Guardrails in force")}</p>
        <dl>
          <div><dt>{t("Monthly cap")}</dt><dd>{f.monthly_message_limit > 0 ? `${f.monthly_message_limit} ${t("live emails")}` : t("No project cap")}</dd></div>
          <div><dt>{t("SMS per day")}</dt><dd>{f.sms_daily_limit > 0 ? f.sms_daily_limit : t("Instance cap")}</dd></div>
          <div><dt>{t("Voice calls per day")}</dt><dd>{f.voice_daily_limit > 0 ? f.voice_daily_limit : t("Instance cap")}</dd></div>
          <div><dt>{t("Usage alert")}</dt><dd>{f.usage_alert_percent > 0 ? `${f.usage_alert_percent}%` : t("Off")}</dd></div>
        </dl>
        <p className="text-sm text-fg-muted">{t("Caps stop new messages at acceptance; a broadcast that reaches its cap pauses with a reason instead of failing mid-send.")}</p>
      </aside>
    </form>
  );
}
