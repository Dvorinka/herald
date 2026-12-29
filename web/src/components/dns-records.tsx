import { FileText, RefreshCw } from "lucide-react";
import { useEffect } from "react";
import { toast } from "sonner";

import { ApiError, type Schemas } from "@/api/client";
import { useVerifyDomain } from "@/api/queries/domains";
import { CopyButton } from "@/components/brand/copy-button";
import { Mark } from "@/components/brand/marks";
import { Button } from "@/components/ui/button";
import { diffTail, mergedSpfValue, zoneFile } from "@/lib/dns";
import { formatRelative } from "@/lib/format";
import { t, tn, tText, useLocale } from "@/lib/i18n";
import { useNow } from "@/lib/now";

type Rec = Schemas["DnsRecord"];

const markFor = (r: Rec) => (r.state === "found" ? "found" : r.state === "missing" ? "missing" : r.state === "error" ? "warn" : r.required ? "mismatch" : "warn");
const labelFor = (r: Rec) => tText(r.state === "found" ? "Found" : r.state === "missing" ? "Not found" : r.state === "error" ? "Lookup failed" : "Differs");

export function DnsRecords({ records }: { records: Rec[] }) {
  useLocale();
  // Point at the stragglers only once something resolves; a fresh domain is all missing.
  const some = records.some((r) => r.state === "found");
  return (
    <ol className="recs" aria-label={t("DNS records")} data-testid="dns-records">
      {records.map((r) => {
        const merged = r.state === "mismatch" && r.found ? mergedSpfValue(r.found, r.value) : null;
        return (
        <li key={`${r.type}-${r.host}`} className={some && r.required && r.state !== "found" ? "missing" : ""}>
          <span className="mk"><Mark status={markFor(r)} label={labelFor(r)} /></span>
          <div className="min-w-0">
            <div className="what">
              {r.purpose}
              {!r.required && <span className="subtle font-normal">{" "}{t("recommended")}</span>}
            </div>
            <div className="host"><b>{r.type}</b><span className="min-w-0 [overflow-wrap:anywhere]">{r.host}</span><CopyButton value={r.host} label={t("Copy {purpose} host", { purpose: r.purpose })} /></div>
          </div>
          <div className="min-w-0">
            <div className="val"><code>{r.value}</code><CopyButton value={r.value} label={t("Copy {purpose} value", { purpose: r.purpose })} /></div>
            {r.state === "missing" && <div className="note">{t("Nothing at this name yet.")}</div>}
            {r.state === "error" && <div className="note">{t("Herald could not look this name up - a resolver problem on this instance, not a missing record. Check DNS again shortly.")}</div>}
            {r.state === "mismatch" && r.found && (
              <>
                <dl className="diff">
                  <dt>{t("Found")}</dt>
                  <dd>{r.found}</dd>
                  <dt>{t("Expected")}</dt>
                  <dd>{diffTail(r.found, r.value)[0]}<ins>{diffTail(r.found, r.value)[1]}</ins></dd>
                  {merged && (
                    <>
                      <dt>{t("Merged SPF")}</dt>
                      <dd>
                        <div className="flex items-center gap-2">
                          <code className="min-w-0 flex-1 break-all">{merged}</code>
                          <CopyButton value={merged} label={t("Copy merged SPF value")} />
                        </div>
                      </dd>
                    </>
                  )}
                </dl>
                {merged && <div className="note">{t("Keep your existing mailbox includes and add Herald's mechanism to one SPF record (DNS allows only one v=spf1 record per host).")}</div>}
                {!r.required && <div className="note">{t("Sending works without it. Fix it to get the full benefit.")}</div>}
              </>
            )}
          </div>
        </li>
        );
      })}
    </ol>
  );
}

/** Provider-owned setup steps herald cannot express as exact DNS records. */
export function ProviderInstructions({ instructions }: { instructions: string[] }) {
  useLocale();
  if (instructions.length === 0) return null;
  return (
    <section className="provider-setup" aria-label={t("Provider setup")} data-testid="provider-instructions">
      <h2>{t("Finish setup in your provider")}</h2>
      <ol>
        {instructions.map((step) => <li key={step}>{step}</li>)}
      </ol>
    </section>
  );
}

/** Check now, copy as a zone file, and the live line that says when herald last looked. */
export function DnsActions({ id, records, checkedAt, every, size }: { id: string; records: Rec[]; checkedAt: string | null | undefined; every: number | null; size?: "sm" }) {
  useLocale();
  const verify = useVerifyDomain();
  const { mutate } = verify;
  const now = useNow();
  // While records are outstanding and the page is open, herald checks on a schedule.
  useEffect(() => {
    if (every === null) return;
    const timer = setInterval(() => mutate(id), every);
    return () => clearInterval(timer);
  }, [id, every, mutate]);
  const check = () =>
    verify.mutate(id, {
      onError: (err) => toast.error(t("Check failed"), { description: err instanceof ApiError ? err.message : t("The request failed.") }),
    });
  const copy = () =>
    void navigator.clipboard.writeText(zoneFile(records)).then(() => toast.success(t("Copied as zone file"), { description: tn(records.length, "{count} record") }));
  return (
    <>
      <div className="row flex-wrap gap-2">
        <Button size={size === "sm" ? "sm" : "default"} variant={size === "sm" ? "secondary" : "primary"} onClick={check} disabled={verify.isPending} data-testid="check-dns">
          <RefreshCw className={verify.isPending ? "animate-spin" : ""} />
          {verify.isPending ? t("Checking") : size === "sm" ? t("Check now") : t("Check DNS now")}
        </Button>
        <Button size={size === "sm" ? "sm" : "default"} variant={size === "sm" ? "ghost" : "secondary"} onClick={copy}>
          <FileText />
          {t("Copy as zone file")}
        </Button>
      </div>
      <div className="live-line" aria-live="polite">
        {every !== null && <i aria-hidden="true" />}
        {checkedAt ? t("Checked {value}.", { value: formatRelative(checkedAt, now) }) : t("Not checked yet.")}
        {every !== null && (every === 60_000 ? t(" Checking every minute while this page is open.") : t(" Checking every {seconds} s while this page is open.", { seconds: every / 1000 }))}
      </div>
    </>
  );
}
