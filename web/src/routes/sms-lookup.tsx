import { CheckCircle2, CircleAlert, Copy, Radar } from "lucide-react";
import { useState, type FormEvent } from "react";
import { Link } from "react-router";

import { CurlButton, PageHead } from "@/components/common";
import { Picker } from "@/components/pickers";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { t, tText, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";
import { checkPhoneFormat, lookupSmsNumber, type SmsLookupResult } from "@/lib/sms";
import { errorText, useSmsSenders } from "./sms-shared";

const EXAMPLES = ["+420 777 123 456", "+1 415 555 0132", "+44 20 7946 0958"] as const;

export default function SmsLookup() {
  useLocale();
  const project = useProject();
  const senders = useSmsSenders();
  const [number, setNumber] = useState("");
  const [senderId, setSenderId] = useState("");
  const [result, setResult] = useState<SmsLookupResult | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState("");
  const senderRows = (senders.data?.data ?? []).filter((s) => s.kind === "twilio" || s.kind === "telnyx");
  const check = checkPhoneFormat(number);
  const effectiveSenderId = senderId || senderRows[0]?.id || "";

  const changeNumber = (value: string) => {
    setNumber(value);
    setResult(null);
    setError(null);
  };

  const changeSender = (value: string) => {
    setSenderId(value);
    setResult(null);
    setError(null);
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!check.valid) return;
    setError(null);
    setBusy(true);
    try {
      setResult(await lookupSmsNumber(project, number, effectiveSenderId || undefined));
    } catch (err) {
      setError(errorText(err));
      setResult(null);
    } finally {
      setBusy(false);
    }
  };

  const copyE164 = async () => {
    if (!check.e164) return;
    try {
      await navigator.clipboard.writeText(check.e164);
      setCopied(check.e164);
      window.setTimeout(() => setCopied(""), 1500);
    } catch {
      // clipboard unavailable: keep the value on screen
    }
  };

  const senderOptions = senderRows.map((s) => ({ id: s.id, label: `${s.name} (${s.kind})` }));
  const hasCarrierSender = senderRows.length > 0;

  return (
    <div className="grid gap-5">
      <PageHead
        title={t("SMS number lookup")}
        sub={t("Validate an E.164 number, or look up its carrier through a Twilio or Telnyx sender.")}
        actions={<CurlButton method="POST" path="/v1/sms/lookup" body={{ number: number || "+14155550132", ...(effectiveSenderId ? { sender_id: effectiveSenderId } : {}) }} />}
      />
      <div className="grid gap-3 sm:grid-cols-3">
        <div className="card flex items-start gap-3 p-4" data-testid="sms-lookup-intro-format">
          <span className="inline-grid size-9 shrink-0 place-items-center rounded-lg bg-bg-selected text-fg"><Radar size={17} aria-hidden="true" /></span>
          <div>
            <div className="text-sm font-semibold">{t("Live format check")}</div>
            <p className="mt-1 text-xs leading-5 text-fg-muted">{t("Instant and free. Spaces, hyphens and brackets are normalized; nothing leaves the browser.")}</p>
          </div>
        </div>
        <div className="card flex items-start gap-3 p-4" data-testid="sms-lookup-intro-carrier">
          <span className="inline-grid size-9 shrink-0 place-items-center rounded-lg bg-bg-selected text-fg"><CheckCircle2 size={17} aria-hidden="true" /></span>
          <div>
            <div className="text-sm font-semibold">{t("Carrier lookup sender (optional)")}</div>
            <p className="mt-1 text-xs leading-5 text-fg-muted">{hasCarrierSender ? t("Pick a Twilio or Telnyx sender to add carrier and line type. Leave validation only to keep the lookup free and offline.") : t("No Twilio or Telnyx sender is configured in this project, so only offline validation is available.")}</p>
          </div>
        </div>
        <div className="card flex items-start gap-3 p-4" data-testid="sms-lookup-intro-safe">
          <span className="inline-grid size-9 shrink-0 place-items-center rounded-lg bg-bg-selected text-fg"><Copy size={17} aria-hidden="true" /></span>
          <div>
            <div className="text-sm font-semibold">{t("Validation only (offline)")}</div>
            <p className="mt-1 text-xs leading-5 text-fg-muted">{t("No SMS is sent by this lookup.")}</p>
          </div>
        </div>
      </div>
      <div className="grid gap-5 lg:grid-cols-2">
        <form className="card grid content-start gap-4 p-6" onSubmit={(e) => void submit(e)} data-testid="sms-lookup-form">
          <div className="flex items-center gap-3 border-b border-border pb-4">
            <span className="inline-grid size-9 shrink-0 place-items-center rounded-lg bg-bg-selected text-fg"><Radar size={17} aria-hidden="true" /></span>
            <div>
              <h2 className="text-sm font-semibold">{t("Phone number")}</h2>
              <p className="text-xs text-fg-muted">{t("Validate an E.164 number, or look up its carrier through a Twilio or Telnyx sender.")}</p>
            </div>
          </div>
          <div className="field">
            <Label htmlFor="sms-lookup-number">{t("Phone number")}</Label>
            <Input
              id="sms-lookup-number"
              required
              value={number}
              onChange={(e) => changeNumber(e.target.value)}
              placeholder="+420 777 123 456"
              inputMode="tel"
              autoComplete="tel"
              data-testid="sms-lookup-number"
            />
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-xs text-fg-muted">{t("Try an example:")}</span>
            {EXAMPLES.map((ex) => (
              <button
                key={ex}
                type="button"
                className="rounded-full border border-border-strong bg-bg px-2.5 py-1 font-mono text-xs text-fg-muted transition-colors hover:border-fg hover:bg-bg-hover hover:text-fg"
                onClick={() => changeNumber(ex)}
                data-testid="sms-lookup-example"
              >
                {ex}
              </button>
            ))}
          </div>
          <div className="field">
            <Label htmlFor="sms-lookup-sender">{t("Carrier lookup sender (optional)")}</Label>
            <Picker
              id="sms-lookup-sender"
              value={effectiveSenderId}
              onChange={changeSender}
              options={senderOptions}
              noneLabel={t("Validation only (offline)")}
              testId="sms-lookup-sender"
            />
            <p className="mt-1 text-xs text-fg-muted">
              {hasCarrierSender
                ? t("Pick a Twilio or Telnyx sender to add carrier and line type. Leave validation only to keep the lookup free and offline.")
                : t("No Twilio or Telnyx sender is configured in this project, so only offline validation is available.")}
              {!hasCarrierSender && (
                <>
                  {" "}
                  <Link className="link" to={`/p/${project}/sms/senders`}>{t("Open SMS senders")}</Link>
                </>
              )}
            </p>
          </div>
          <div className="flex items-center gap-2">
            <Button type="submit" disabled={busy || !check.valid} className="w-fit" data-testid="sms-lookup-submit">
              <Radar size={14} aria-hidden="true" />
              {busy ? t("Looking up...") : t("Look up")}
            </Button>
            {effectiveSenderId && <span className="text-xs text-fg-muted">{t("Carrier lookup is a paid API call")}</span>}
          </div>
        </form>

        <section className="card grid content-start gap-4 p-6" aria-labelledby="sms-lookup-check-title" data-testid="sms-lookup-check">
          <div className="flex items-center justify-between gap-3">
            <div>
              <h2 id="sms-lookup-check-title" className="text-sm font-semibold">{t("Live format check")}</h2>
              <p className="text-xs text-fg-muted">{t("Instant and free. Spaces, hyphens and brackets are normalized; nothing leaves the browser.")}</p>
            </div>
            {number.trim() !== "" && (
              <span className={`inline-flex shrink-0 items-center gap-1.5 rounded-full border px-2.5 py-1 text-xs font-medium ${check.valid ? "border-success/35 bg-success-subtle text-success" : "border-gules/35 bg-gules-subtle text-gules-text"}`}>
                {check.valid ? <CheckCircle2 size={13} aria-hidden="true" /> : <CircleAlert size={13} aria-hidden="true" />}
                {check.valid ? t("Looks valid") : t("Not valid yet")}
              </span>
            )}
          </div>
          <dl className="grid gap-2 text-sm" data-testid="sms-lookup-checks">
            <div className="flex items-center justify-between gap-4 rounded-lg border border-border px-3 py-2">
              <dt className="text-fg-muted">{t("Starts with +")}</dt>
              <dd className="font-medium">{check.startsPlus && check.e164 ? t("Yes") : t("No")}</dd>
            </div>
            <div className="flex items-center justify-between gap-4 rounded-lg border border-border px-3 py-2">
              <dt className="text-fg-muted">{t("Digits only after +")}</dt>
              <dd className="font-medium">{check.digitsOnly && check.startsPlus ? t("Yes") : t("No")}</dd>
            </div>
            <div className="flex items-center justify-between gap-4 rounded-lg border border-border px-3 py-2">
              <dt className="text-fg-muted">{t("Digits (need 8-15)")}</dt>
              <dd className="font-medium tabular-nums">{check.digits}</dd>
            </div>
            <div className="flex items-center justify-between gap-4 rounded-lg border border-border px-3 py-2">
              <dt className="text-fg-muted">{t("Deliverable format")}</dt>
              <dd className="flex min-w-0 items-center gap-1.5 font-mono text-xs">
                <span className="truncate">{check.e164 || "—"}</span>
                {check.e164 && (
                  <button type="button" onClick={() => void copyE164()} className="rounded p-1 text-fg-muted hover:bg-bg-hover hover:text-fg" aria-label={t("Copy E.164 number")}>
                    <Copy size={13} aria-hidden="true" />
                  </button>
                )}
              </dd>
            </div>
          </dl>
          {copied && <p className="text-xs text-success">{t("Copied {number}", { number: copied })}</p>}
          {number.trim() !== "" && !check.valid && check.reason && (
            <p className="rounded-lg border border-gules/30 bg-gules-subtle px-3 py-2 text-xs text-gules-text" data-testid="sms-lookup-format-error">
              {tText(check.reason)}
            </p>
          )}
        </section>
      </div>

      {error && <p className="text-sm text-gules-text" role="alert" data-testid="sms-lookup-error">{error}</p>}
      {result && (
        <section className="card grid max-w-2xl gap-3 p-6 text-sm" aria-label={t("Lookup result")} data-testid="sms-lookup-result">
          <div className="mb-1 flex items-center justify-between gap-3">
            <h2 className="text-sm font-semibold">{t("Lookup result")}</h2>
            <span className={`rounded-full border px-2.5 py-1 text-xs font-medium ${result.valid ? "border-success/35 bg-success-subtle text-success" : "border-gules/35 bg-gules-subtle text-gules-text"}`}>{result.valid ? t("Looks valid") : t("Not valid yet")} · <span className="font-mono">{result.source}</span></span>
          </div>
          <div className="flex justify-between gap-4"><span className="text-fg-muted">{t("Valid")}</span><strong className="tabular-nums">{result.valid ? t("Yes") : t("No")}</strong></div>
          <div className="flex justify-between gap-4"><span className="text-fg-muted">{t("E.164")}</span><span className="font-mono text-xs tabular-nums">{result.e164 ?? "—"}</span></div>
          <div className="flex justify-between gap-4"><span className="text-fg-muted">{t("Country code")}</span><span className="tabular-nums">{result.country_code ?? "—"}</span></div>
          <div className="flex justify-between gap-4"><span className="text-fg-muted">{t("Carrier")}</span><span>{result.carrier ?? "—"}</span></div>
          <div className="flex justify-between gap-4"><span className="text-fg-muted">{t("Line type")}</span><span>{result.line_type ?? "—"}</span></div>
          <div className="flex justify-between gap-4"><span className="text-fg-muted">{t("Source")}</span><span className="font-mono text-xs">{result.source}</span></div>
          {result.source === "validation" && hasCarrierSender && (
            <p className="pt-1 text-xs text-fg-muted">{t("Choose a Twilio or Telnyx sender to add carrier and line type from the live lookup.")}</p>
          )}
          {result.reason && <p className="pt-1 text-fg-subtle">{result.reason}</p>}
        </section>
      )}
    </div>
  );
}
