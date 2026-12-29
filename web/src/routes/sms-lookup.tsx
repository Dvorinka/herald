import { Select } from "@/components/ui/select";
import { Globe, ShieldCheck } from "lucide-react";
import { useState, type FormEvent } from "react";

import { Status } from "@/components/brand/marks";
import { CurlButton, PageHead } from "@/components/common";
import { Plaque } from "@/components/detail";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { t, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";
import { lookupSmsNumber, type SmsLookupResult } from "@/lib/sms";
import { errorText, useSmsSenders } from "./sms-shared";

const EXAMPLES = ["+1 415 555 0132", "+420 777 000 111", "+44 20 7946 0958"] as const;

function inspectDraft(raw: string) {
  const trimmed = raw.trim();
  const compact = trimmed.replace(/[\s().-]+/g, "");
  const hasPlus = compact.startsWith("+");
  const digits = compact.replace(/^\+/, "");
  const digitsOnly = /^\d+$/.test(digits);
  const lengthOk = digits.length >= 8 && digits.length <= 15;
  return {
    empty: trimmed === "",
    hasPlus,
    digitsOnly,
    lengthOk,
    digitCount: digits.length,
    normalized: hasPlus && digitsOnly ? `+${digits}` : compact,
    valid: hasPlus && digitsOnly && lengthOk,
  };
}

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
  const draft = inspectDraft(number);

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
        sub={t("Check E.164 formatting offline for free, or query Twilio/Telnyx to catch landlines and VoIP before paying to send.")}
        actions={<CurlButton method="POST" path="/v1/sms/lookup" body={{ number: number || "+14155550132" }} />}
      />
      <form className="askbar" onSubmit={(e) => void submit(e)} data-testid="sms-lookup-form">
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
        <Button type="submit" disabled={busy} data-testid="sms-lookup-submit">{busy ? t("Checking…") : t("Look up")}</Button>
      </form>

      <div className="flex flex-wrap items-center gap-2">
        <span className="text-xs text-fg-subtle">{t("Try an example:")}</span>
        {EXAMPLES.map((ex) => (
          <button key={ex} type="button" className="chip font-mono text-xs" onClick={() => setNumber(ex)}>
            {ex}
          </button>
        ))}
      </div>

      {!draft.empty && (
        <section className="lookup-anatomy" aria-label={t("Live format check")}>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-sm font-medium">{t("Live format check")}</span>
            <Status status={draft.valid ? "ok" : "pending"}>
              {draft.valid ? t("Looks valid") : t("Needs E.164 format")}
            </Status>
          </div>
          <div className="lookup-checks">
            <span><Status status={draft.hasPlus ? "ok" : "failed"}>{t("Starts with +")}</Status></span>
            <span><Status status={draft.digitsOnly && draft.digitCount > 0 ? "ok" : "failed"}>{t("Digits only after +")}</Status></span>
            <span><Status status={draft.lengthOk ? "ok" : "failed"}>{t("{count} digits (need 8-15)", { count: draft.digitCount })}</Status></span>
            {draft.normalized && <span className="mono text-fg">{draft.normalized}</span>}
          </div>
        </section>
      )}

      {error && <p className="text-sm text-gules-text" role="alert" data-testid="sms-lookup-error">{error}</p>}

      {result && (
        <div className="grid gap-4" data-testid="sms-lookup-result">
          <div className="lookup-verdict">
            <Status status={result.valid ? "ok" : "fail"}>{result.valid ? t("Deliverable format") : t("Invalid number")}</Status>
            <span className="big-num">{result.e164 ?? result.input}</span>
            <span className="flex flex-wrap gap-2">
              {result.line_type && <span className="pill">{result.line_type}</span>}
              {result.carrier && <span className="pill">{result.carrier}</span>}
            </span>
          </div>
          <Plaque
            label={t("Result")}
            facts={[
              { k: t("Valid"), v: <Status status={result.valid ? "ok" : "fail"}>{result.valid ? t("Yes") : t("No")}</Status> },
              { k: t("E.164"), v: result.e164 ?? "-", ...(result.e164 ? { copy: result.e164 } : {}) },
              { k: t("Country code"), v: result.country_code ?? "-" },
              { k: t("Carrier"), v: result.carrier ?? "-" },
              { k: t("Line type"), v: result.line_type ?? "-" },
              { k: t("Source"), v: result.source },
            ]}
          />
          {result.reason && <p className="text-sm text-fg-muted">{result.reason}</p>}
        </div>
      )}

      <div className="lookup-modes" aria-label={t("Lookup modes")}>
        <div className="lookup-mode">
          <div className="flex items-center gap-2"><ShieldCheck size={16} aria-hidden="true" /><b>{t("Offline syntax check")}</b></div>
          <p>{t("Instant and free. Normalizes spaces and hyphens to E.164 and verifies length and country prefix with zero external calls.")}</p>
        </div>
        <div className="lookup-mode">
          <div className="flex items-center gap-2"><Globe size={16} aria-hidden="true" /><b>{t("Carrier lookup")}</b></div>
          <p>{t("Uses a configured Twilio or Telnyx sender to report carrier and line type, helping you skip landlines and invalid numbers before sending.")}</p>
        </div>
      </div>
    </div>
  );
}
