import { Select } from "@/components/ui/select";
import { useState, type FormEvent } from "react";

import { CurlButton, PageHead } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { t, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";
import { lookupSmsNumber, type SmsLookupResult } from "@/lib/sms";
import { errorText, useSmsSenders } from "./sms-shared";

export default function SmsLookup() {
  useLocale();
  const project = useProject();
  const senders = useSmsSenders();
  const [number, setNumber] = useState("");
  const [senderId, setSenderId] = useState("");
  const [result, setResult] = useState<SmsLookupResult | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const senderRows = (senders.data?.data ?? []).filter((s) => s.kind === "twilio" || s.kind === "telnyx");

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    setBusy(true);
    try {
      setResult(await lookupSmsNumber(project, number, senderId || undefined));
    } catch (err) {
      setError(errorText(err));
      setResult(null);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="grid gap-5">
      <PageHead
        title={t("SMS number lookup")}
        sub={t("Validate an E.164 number, or look up its carrier through a Twilio or Telnyx sender.")}
        actions={<CurlButton method="POST" path="/v1/sms/lookup" body={{ number: number || "+14155550132" }} />}
      />
      <form className="card grid max-w-xl gap-4 p-5" onSubmit={(e) => void submit(e)} data-testid="sms-lookup-form">
        <div className="field">
          <Label htmlFor="sms-lookup-number">{t("Phone number")}</Label>
          <Input id="sms-lookup-number" required value={number} onChange={(e) => setNumber(e.target.value)} placeholder="+1 415 555 0132" data-testid="sms-lookup-number" />
        </div>
        <div className="field">
          <Label htmlFor="sms-lookup-sender">{t("Carrier lookup sender (optional)")}</Label>
          <Select id="sms-lookup-sender" className="h-10 rounded-md border border-border-strong bg-bg px-3 text-sm outline-none focus-visible:border-fg" value={senderId} onChange={(e) => setSenderId(e.target.value)} data-testid="sms-lookup-sender">
            <option value="">{t("Validation only (offline)")}</option>
            {senderRows.map((s) => <option key={s.id} value={s.id}>{s.name} ({s.kind})</option>)}
          </Select>
        </div>
        <Button type="submit" disabled={busy} className="w-fit" data-testid="sms-lookup-submit">{t("Look up")}</Button>
      </form>
      {error && <p className="text-sm text-gules-text" data-testid="sms-lookup-error">{error}</p>}
      {result && (
        <div className="card grid max-w-xl gap-2.5 p-5 text-sm" data-testid="sms-lookup-result">
          <div className="flex justify-between gap-4"><span>{t("Valid")}</span><strong className="num">{result.valid ? t("Yes") : t("No")}</strong></div>
          <div className="flex justify-between gap-4"><span>{t("E.164")}</span><span className="mono num">{result.e164 ?? "-"}</span></div>
          <div className="flex justify-between gap-4"><span>{t("Country code")}</span><span className="num">{result.country_code ?? "-"}</span></div>
          <div className="flex justify-between gap-4"><span>{t("Carrier")}</span><span>{result.carrier ?? "-"}</span></div>
          <div className="flex justify-between gap-4"><span>{t("Line type")}</span><span>{result.line_type ?? "-"}</span></div>
          <div className="flex justify-between gap-4"><span>{t("Source")}</span><span className="mono">{result.source}</span></div>
          {result.reason && <p className="pt-1 text-fg-subtle">{result.reason}</p>}
        </div>
      )}
    </div>
  );
}
