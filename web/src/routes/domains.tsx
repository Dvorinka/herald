import { Select } from "@/components/ui/select";
import { Fragment, useState, type FormEvent } from "react";
import { Plus } from "lucide-react";
import { Link, Navigate, useNavigate, useParams, useSearchParams } from "react-router";
import { toast } from "sonner";

import { ApiError, type Schemas } from "@/api/client";
import { useCreateSender, useDeleteDomain, useDeleteSender, useDomainHealthHistory, useDomainRecords, useDomainTracking, useDomains, useSenders, useUpdateDomain, useUpdateDomainTracking, useUpdateSender, useVerifyDomainTracking } from "@/api/queries/domains";
import { useProviders, useUpdateDomainProvider } from "@/api/queries/providers";
import { useMtaStsPolicy, usePosture, useTlsrptReports } from "@/api/queries/stats";
import { Seal } from "@/components/brand/devices";
import { CopyButton } from "@/components/brand/copy-button";
import { Mark } from "@/components/brand/marks";
import { CurlButton, Empty, ErrorState, Loading, PageHead, Seg } from "@/components/common";
import { DnsActions, DnsRecords, ProviderInstructions } from "@/components/dns-records";
import { CloudflareDnsSyncButton } from "@/components/smart-connect";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { SwitchButton } from "@/components/ui/switch";
import { outstanding } from "@/lib/dns";
import { formatNumber } from "@/lib/format";
import { t, tn, tText, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";

import { routingSummary } from "./providers";
import { statusOf } from "@/lib/status";

type Domain = Schemas["Domain"];
type Rec = Schemas["DnsRecord"];

const role = (d: Domain) => tText(d.sending && d.receiving ? "sending and receiving" : d.receiving ? "receiving" : d.sending ? "sending" : "paused");

export interface VerifyCopy {
  title: string;
  text: string;
}

const itWord = (n2: number) => (n2 === 1 ? t("it") : t("them"));

/** The headline and explanation for where verification stands, in plain words. */
export function verifyCopy(d: Domain, records: Rec[]): VerifyCopy {
  const failed = records.filter((r) => r.required && r.state === "error");
  if (failed.length > 0) {
    return {
      title: t("Herald can't check DNS right now"),
      text: `${t("The lookup itself failed on this instance, so herald can't tell whether ")}${tn(failed.length, "the record is")}${t(" published yet. Nothing was marked missing or failing; check again shortly.")}`,
    };
  }
  const left = outstanding(records);
  const mismatched = left.filter((r) => r.state === "mismatch");
  const n = records.filter((r) => r.required).length;
  const goal = d.sending ? t("herald starts sending from {name}", { name: d.name }) : t("Mail to {name} reaches herald", { name: d.name });
  if (left.length === 0) {
    return {
      title: t("{name} is verified", { name: d.name }),
      text: d.sending ? ((d.provider === "ses" || d.provider === "sesv2") ? t("All {n} records herald can check resolve. SES signs after its identity and Easy DKIM setup are complete in AWS.", { n: formatNumber(n) }) : d.provider === "postmark" ? t("All {n} records herald can check resolve. Postmark signs after its sender-domain setup is complete in Postmark.", { n: formatNumber(n) }) : d.provider === "mailgun" ? t("All {n} records herald can check resolve. Mailgun signs after its sender-domain setup is complete in Mailgun.", { n: formatNumber(n) }) : d.provider === "brevo" ? t("All {n} records herald can check resolve. Brevo signs after its sender-domain setup is complete in Brevo.", { n: formatNumber(n) }) : d.provider === "sparkpost" ? t("All {n} records herald can check resolve. SparkPost signs after its sending-domain setup is complete in SparkPost.", { n: formatNumber(n) }) : d.provider === "scaleway" ? t("All {n} records herald can check resolve. Scaleway signs after its sender-domain setup is complete in Scaleway.", { n: formatNumber(n) }) : d.provider === "mailjet" ? t("All {n} records herald can check resolve. Mailjet signs after its sender-domain setup is complete in Mailjet.", { n: formatNumber(n) }) : t("All {n} required records resolve, so herald can sign and send from {name}.", { n: formatNumber(n), name: d.name })) : n === 0 ? t("Receiving is enabled for {name} via inbound sources.", { name: d.name }) : t("The MX record resolves, so mail to {name} reaches herald.", { name: d.name }),
    };
  }
  if (d.status === "failing") {
    if (mismatched.length === left.length && mismatched.length > 0) {
      const first = mismatched[0];
      return {
        title: left.length === 1 ? t("{purpose} points elsewhere", { purpose: first?.purpose ?? t("A record") }) : tn(left.length, "{count} record points elsewhere"),
        text: t("DNS for {name} resolves, but to a different target than herald expects. Found {found}; expected {expected}. Mail still routes to the found host; update DNS if Herald should receive this domain, or turn off receiving here if another service handles it.", { name: d.name, found: first?.found || t("another target"), expected: first?.value || "" }),
      };
    }
    return {
      title: left.length === 1 ? t("{purpose} stopped resolving", { purpose: left[0]?.purpose ?? t("A record") }) : tn(left.length, "{count} record stopped resolving"),
      text: t("herald found {it} before, but not on the last check. Put {it} back at your DNS host; receivers may reject mail from {name} until then.", { it: itWord(left.length), name: d.name }),
    };
  }
  return {
    title: left.length === 1 ? t("{purpose} is missing", { purpose: left[0]?.purpose ?? t("One record") }) : left.length === n ? t("Add {n} records to verify {name}", { n: formatNumber(n), name: d.name }) : tn(left.length, "{count} record is missing"),
    text: d.provider === "scaleway" && d.sending
      ? t("Add {it} at your DNS host. This completes herald's local DNS check; finish the Scaleway sender-domain setup below before sending. Most hosts publish within minutes, some take up to a day.", { it: itWord(left.length) })
      : d.provider === "brevo" && d.sending
      ? t("Add {it} at your DNS host. This completes herald's local DNS check; finish the Brevo sender-domain setup below before sending. Most hosts publish within minutes, some take up to a day.", { it: itWord(left.length) })
      : d.provider === "sparkpost" && d.sending
      ? t("Add {it} at your DNS host. This completes herald's local DNS check; finish the SparkPost sending-domain setup below before sending. Most hosts publish within minutes, some take up to a day.", { it: itWord(left.length) })
      : d.provider === "mailgun" && d.sending
      ? t("Add {it} at your DNS host. This completes herald's local DNS check; finish the Mailgun sender-domain setup below before sending. Most hosts publish within minutes, some take up to a day.", { it: itWord(left.length) })
      : d.provider === "postmark" && d.sending
      ? t("Add {it} at your DNS host. This completes herald's local DNS check; finish the Postmark sender-domain setup below before sending. Most hosts publish within minutes, some take up to a day.", { it: itWord(left.length) })
      : (d.provider === "ses" || d.provider === "sesv2") && d.sending
      ? t("Add {it} at your DNS host. This completes herald's local DNS check; finish the SES identity and Easy DKIM steps below before sending. Most hosts publish within minutes, some take up to a day.", { it: itWord(left.length) })
      : t("Add {it} at your DNS host. {goal} as soon as all {n} resolve. Most hosts publish within minutes, some take up to a day.", { it: itWord(left.length), goal, n: formatNumber(n) }),
  };
}

function Verify({ d, records, allDomains }: { d: Domain; records: Rec[]; allDomains: Domain[] }) {
  useLocale();
  const project = useProject();
  const s = statusOf(d.status);
  const done = d.status === "verified";
  const copy = verifyCopy(d, records);
  const missing = outstanding(records);
  const isApex = d.name.split(".").length === 2;
  const verifiedSub = !done && isApex ? allDomains.find((x) => x.status === "verified" && x.name.endsWith(`.${d.name}`)) : undefined;
  const via = d.sending && d.provider ? `${t("Sending")} ${t("through")} ${d.provider.toUpperCase()}${d.region ? `, ${d.region}` : ""}` : t("For {role}", { role: role(d) });
  return (
    <section className="card verify" aria-label={t("Verification")} data-testid="verify">
      <Seal of={d.records_required} done={d.records_found} tincture={d.status === "failing" ? "gules" : "vert"}>
        <div className="figure">{d.records_found}<small>/{d.records_required}</small></div>
        <div className="figure-l">{t("records matched")}</div>
      </Seal>
      <div className="min-w-0">
        <div className="eyebrow-st">
          <span className={`pill t-${s.tincture}`}><Mark status={d.status} label="" />{done ? t("Verified") : d.status === "failing" ? t("Failing") : t("Not verified yet")}</span>
          {d.dns_drift && <span className="pill t-gules" data-testid="dns-drift">{t("DNS drift")}</span>}
          {!!d.blocklisted?.length && <span className="pill t-gules" data-testid="blocklisted">{t("Blocklisted")}</span>}
          <span className="subtle text-sm">{via}</span>
        </div>
        <h2>{copy.title}</h2>
        <p>{copy.text}</p>
        {!done && missing.length > 0 && (
          <p className="subtle text-sm mt-2" data-testid="missing-records-summary">
            {missing.some((r) => r.state === "mismatch")
              ? t("Needs update: {list}", { list: missing.map((r) => `${r.purpose} (${r.type})`).join(", ") })
              : t("Missing: {list}", { list: missing.map((r) => `${r.purpose} (${r.type})`).join(", ") })}
          </p>
        )}
        {verifiedSub && (
          <div className="notice t-argent mt-3" data-testid="apex-subdomain-note">
            <div className="title">{t("Subdomain {sub} is already verified", { sub: verifiedSub.name })}</div>
            <p className="text mt-1">
              {t("Sending from {sub} does not require verifying the apex domain {apex}. Publish the records below if you send from {apex}, switch it to receiving-only, or remove it if unused.", { sub: verifiedSub.name, apex: d.name })}{" "}
              <Link className="link" to={`/p/${project}/domains/${verifiedSub.id}`}>{t("Open {sub}", { sub: verifiedSub.name })}</Link>
            </p>
          </div>
        )}
        {d.dns_drift && (
          <p data-testid="dns-drift-note">
            {t("Herald's daily DNS check found published records that no longer match what was verified")}{d.dns_checked_at ? t(" (last checked {date})", { date: d.dns_checked_at.slice(0, 10) }) : ""}{t(". Put the records back at your DNS host; project alerts fire while the drift lasts.")}
          </p>
        )}
        {!!d.blocklisted?.length && (
          <p data-testid="blocklisted-note">
            {t("Herald's daily blocklist check found {name} listed on {list}", { name: d.name, list: d.blocklisted.join(", ") })}{d.blocklist_checked_at ? t(" (last checked {date})", { date: d.blocklist_checked_at.slice(0, 10) }) : ""}{t(". Receivers may reject mail from {name} until the listing clears; follow the zone's delisting process. Project alerts fire while the listing lasts.", { name: d.name })}
          </p>
        )}
        {d.sending && d.dkim_public_key && d.dkim_selector ? (
          <p className="subtle text-sm">DKIM: {d.dkim_selector}._domainkey.{d.name}</p>
        ) : null}
        <div className="mt-6 flex flex-wrap items-center gap-3">
          <DnsActions id={d.id} records={records} checkedAt={d.checked_at} every={done ? null : 60_000} />
          <CloudflareDnsSyncButton domainId={d.id} domainName={d.name} />
        </div>
      </div>
    </section>
  );
}

/** Failure counts by result type, largest first (name breaks ties); tallied from the failure rows when the report carries no breakdown. */
export function tlsrptBreakdown(report: Schemas["TlsrptReport"]): { resultType: string; count: number }[] {
  const counts = new Map(Object.entries(report.failures_by_result_type));
  if (counts.size === 0) {
    for (const f of report.failures) counts.set(f.result_type, (counts.get(f.result_type) ?? 0) + 1);
  }
  return [...counts.entries()]
    .map(([resultType, count]) => ({ resultType, count }))
    .toSorted((a, b) => b.count - a.count || a.resultType.localeCompare(b.resultType));
}

/** The reporting period as two calendar dates, as the API stamps them. */
export function tlsrptPeriodLabel(report: Schemas["TlsrptReport"]): string {
  return `${report.period_start.slice(0, 10)} - ${report.period_end.slice(0, 10)}`;
}

/** Total failure rows across a page of reports. */
export function tlsrptFailureTotal(reports: Schemas["TlsrptReport"][]): number {
  return reports.reduce((n, r) => n + r.failure_count, 0);
}

/** TLS-RPT reports the project ingested for this domain: who reported, the period, how much failed and why. */
function TlsrptReports({ d }: { d: Domain }) {
  useLocale();
  const q = useTlsrptReports(d.name);
  const rows = q.data?.data ?? [];
  const [expanded, setExpanded] = useState<string | null>(null);
  return (
    <section className="section" aria-label={t("TLS-RPT reports")} data-testid="tlsrpt-reports">
      <div className="section-head">
        <h2>{t("TLS-RPT reports")}</h2>
        <span className="meta">
          {q.data ? `${tn(rows.length, "{count} report")} · ${tn(tlsrptFailureTotal(rows), "{count} failure")}` : t("receiving health")}
        </span>
      </div>
      <p className="field-help">
        {t("When a sending MTA cannot negotiate TLS with {name}, it may send a TLS-RPT report to the mailbox your TLS policy names. Herald parses those reports out of inbound mail; each row below is one report for this domain.", { name: d.name })}
      </p>
      {q.isError ? (
        <p className="text-sm text-gules-text" role="alert">
          {t("Could not read TLS-RPT reports.")}{" "}
          <Button variant="secondary" size="sm" onClick={() => void q.refetch()}>{t("Retry")}</Button>
        </p>
      ) : !q.data ? (
        <p className="text-sm text-fg-muted" aria-busy="true">{t("Loading TLS-RPT reports…")}</p>
      ) : rows.length === 0 ? (
        <p className="text-sm text-fg-muted" data-testid="tlsrpt-empty">
          {t("No TLS-RPT reports for {name} yet. If delivery to this domain starts failing TLS, the sending MTA’s report lands here once it reaches a herald inbound mailbox.", { name: d.name })}
        </p>
      ) : (
        <table className="table table-stack" aria-label={t("TLS-RPT reports for {name}", { name: d.name })}>
          <thead>
            <tr>
              <th scope="col">{t("Reporting organisation")}</th>
              <th scope="col">{t("Period")}</th>
              <th scope="col" className="num">{t("Failures")}</th>
              <th scope="col">{t("Failure types")}</th>
              <th scope="col"><span className="sr-only">{t("Failure rows")}</span></th>
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => {
              const open = expanded === r.id;
              const breakdown = tlsrptBreakdown(r);
              return (
                <Fragment key={r.id}>
                  <tr data-testid="tlsrpt-row">
                    <td className="font-medium">
                      {r.org_name}
                      <span className="subtle block text-xs">{r.report_id}</span>
                    </td>
                    <td><span className="gl-l">{t("Period")}</span>{tlsrptPeriodLabel(r)}</td>
                    <td className="num"><span className="gl-l">{t("Failures")}</span>{formatNumber(r.failure_count)}</td>
                    <td><span className="gl-l">{t("Failure types")}</span>{breakdown.length === 0 ? "-" : breakdown.map((b) => `${b.resultType} ×${formatNumber(b.count)}`).join(", ")}</td>
                    <td>
                      <Button
                        variant="secondary"
                        size="sm"
                        aria-expanded={open}
                        data-testid="tlsrpt-toggle"
                        onClick={() => setExpanded(open ? null : r.id)}
                      >
                        {open ? t("Hide failures") : t("Show failures")}
                      </Button>
                    </td>
                  </tr>
                  {open && (
                    <tr>
                      <td colSpan={5}>
                        {r.failures.length === 0 ? (
                          <p className="text-sm text-fg-muted">{t("No failure rows in this report.")}</p>
                        ) : (
                          <ul className="grid gap-1.5" data-testid="tlsrpt-failures">
                            {r.failures.map((f, i) => (
                              <li key={`${f.mx_host}-${f.sending_mta_ip}-${f.result_type}-${i}`} className="font-mono text-xs break-all">
                                <span className="font-medium">{f.mx_host}{f.receiving_mx_port ? `:${f.receiving_mx_port}` : ""}</span>
                                {" · "}{t("sender")} {f.sending_mta_ip}{" → "}{t("receiver")} {f.receiving_mta_ip}
                                {" · "}<span className="text-gules-text">{f.result_type}</span>
                                {f.additional_info_uri ? (
                                  f.additional_info_uri.startsWith("https://") ? (
                                    <> · <a className="link" href={f.additional_info_uri} target="_blank" rel="noreferrer">{t("more info")}</a></>
                                  ) : (
                                    <> · {f.additional_info_uri}</>
                                  )
                                ) : null}
                              </li>
                            ))}
                          </ul>
                        )}
                      </td>
                    </tr>
                  )}
                </Fragment>
              );
            })}
          </tbody>
        </table>
      )}
    </section>
  );
}

/** The published MTA-STS policy for a receiving domain, shown only when the domain publishes one. */
function MtaStsPolicy({ d }: { d: Domain }) {
  useLocale();
  const enabled = d.receiving && !!d.mta_sts_mode && d.mta_sts_mode !== "off";
  const q = useMtaStsPolicy(d.id, enabled);
  if (!enabled) return null;
  return (
    <section className="section" aria-label={t("MTA-STS policy")} data-testid="mta-sts-policy">
      <div className="section-head">
        <h2>{t("MTA-STS policy")}</h2>
        <span className="meta">{d.mta_sts_mode}</span>
        {q.data && <CopyButton value={q.data} label={t("Copy MTA-STS policy")} />}
      </div>
      <p className="field-help">
        {t("Publish this text at ")}<code>https://mta-sts.{d.name}/.well-known/mta-sts.txt</code>{t(" by pointing that subdomain at herald (reverse proxy) and forwarding the path to ")}<code>GET /v1/domains/{d.id}/mta-sts.txt</code>
      </p>
      {q.isError ? (
        <p className="text-sm text-gules-text" role="alert">
          {t("Could not read the MTA-STS policy.")}{" "}
          <Button variant="secondary" size="sm" onClick={() => void q.refetch()}>{t("Retry")}</Button>
        </p>
      ) : !q.data ? (
        <p className="text-sm text-fg-muted" aria-busy="true">{t("Loading MTA-STS policy…")}</p>
      ) : (
        <pre className="code whitespace-pre-wrap" data-testid="mta-sts-policy-text">{q.data}</pre>
      )}
    </section>
  );
}

function ReceivingStatus({ d }: { d: Domain }) {
  useLocale();
  const project = useProject();
  const posture = usePosture();
  if (!d.receiving) return null;
  const mx = posture.data?.mx;
  return (
    <section className="section" aria-label={t("Receiving & MX")} data-testid="receiving-status">
      <div className="section-head">
        <h2>{t("Receiving & MX")}</h2>
        <span className="meta">{mx?.enabled ? t("Built-in MX enabled") : t("Inbound sources")}</span>
      </div>
      {mx?.enabled ? (
        <p className="field-help">
          {t("Built-in SMTP MX is active at {host} (TLS: {tls}). Point MX 10 at {host} for {name}.", { host: mx.domain || t("configured host"), tls: mx.tls_mode, name: d.name })}
        </p>
      ) : (
        <p className="field-help">
          {t("Built-in SMTP MX is not enabled on this instance. Receive mail for {name} through ", { name: d.name })}
          <Link className="link" to={`/p/${project}/providers?tab=inbound`}>{t("Inbound sources")}</Link>
          {t(" and dispatch it with ")}
          <Link className="link" to={`/p/${project}/routes`}>{t("Inbound routes")}</Link>
          .
        </p>
      )}
    </section>
  );
}

/** Sending/receiving switches for this domain (Edit sending dialog). The
 * provider selection itself lives in the Outbound provider section below;
 * this dialog only carries the two switches, so a save that changes neither
 * field the operator toggled never resets DNS verification. */
function overrideValue(v: boolean | null | undefined): string {
  return v === null || v === undefined ? "inherit" : v ? "on" : "off";
}

type TrackingField = "tracking_open" | "tracking_click" | "tracking_plaintext" | "tracking_metadata" | "tracking_require_consent";

function DomainTrackingForm({ id, cur }: { id: string; cur: Schemas["DomainTrackingSettings"] }) {
  useLocale();
  const update = useUpdateDomainTracking();
  const verify = useVerifyDomainTracking();
  const [domain, setDomain] = useState(cur.tracking_domain ?? "");
  const fields: { key: TrackingField; label: string }[] = [
    { key: "tracking_open", label: t("Track opens") },
    { key: "tracking_click", label: t("Track clicks") },
    { key: "tracking_plaintext", label: t("Also rewrite plain-text links") },
    { key: "tracking_metadata", label: t("Record client metadata") },
    { key: "tracking_require_consent", label: t("Require recorded consent") },
  ];
  const patchField = (key: TrackingField, raw: string) => {
    const body: Schemas["DomainTrackingUpdate"] = {};
    body[key] = raw === "inherit" ? null : raw === "on";
    update.mutate({ id, body }, { onError: (err) => toast.error(t("Not saved"), { description: err instanceof ApiError ? err.message : t("The request failed.") }) });
  };
  const saveDomain = (e: FormEvent) => {
    e.preventDefault();
    const cleaned = domain.trim().toLowerCase().replace(/\.$/, "");
    const next = cleaned === "" ? null : cleaned;
    update.mutate({ id, body: { tracking_domain: next } }, {
      onSuccess: () => toast.success(t("Tracking settings updated")),
      onError: (err) => toast.error(t("Not saved"), { description: err instanceof ApiError ? err.message : t("The request failed.") }),
    });
  };
  const onVerify = () => verify.mutate(id, {
    onSuccess: (d) => toast.success(d.tracking_domain_status === "verified" ? t("Tracking domain verified") : t("CNAME not pointing at herald yet")),
    onError: (err) => toast.error(t("Not checked"), { description: err instanceof ApiError ? err.message : t("The request failed.") }),
  });
  return (
    <section className="section" data-testid="domain-tracking">
      <div className="section-head">
        <h2>{t("Domain tracking")}</h2>
        <span className="meta">{t("Overrides this sending domain; inherit uses the project setting")}</span>
      </div>
      <div className="field">
        {fields.map((f) => (
          <label key={f.key} className="field-label flex items-center justify-between gap-4" htmlFor={`domain-${f.key}`}>
            <span>{f.label}</span>
            <Select
              id={`domain-${f.key}`}
              className="h-9 w-40 rounded-md border border-border-strong bg-bg px-2 text-sm text-fg outline-none focus-visible:border-fg"
              value={overrideValue(cur[f.key])}
              disabled={update.isPending}
              onChange={(e) => patchField(f.key, e.target.value)}
              data-testid={`domain-${f.key}`}
            >
              <option value="inherit">{t("Inherit")}</option>
              <option value="on">{t("On")}</option>
              <option value="off">{t("Off")}</option>
            </Select>
          </label>
        ))}
      </div>
      <form className="field" onSubmit={saveDomain}>
        <Label htmlFor="domain-tracking-domain">{t("Custom tracking domain")}</Label>
        <div className="flex gap-2">
          <Input id="domain-tracking-domain" data-testid="domain-tracking-domain" placeholder="links.example.com" value={domain} onChange={(e) => setDomain(e.target.value)} />
          <Button type="submit" variant="secondary" disabled={update.isPending} data-testid="domain-tracking-save">{t("Save")}</Button>
          <Button type="button" variant="secondary" onClick={onVerify} disabled={verify.isPending || !cur.tracking_domain} data-testid="domain-tracking-verify">
            {verify.isPending ? t("Checking…") : t("Verify CNAME")}
          </Button>
        </div>
        <span className="field-help">
          {t("Status:")} <span data-testid="domain-tracking-status">{cur.tracking_domain_status}</span>
          {cur.tracking_domain_caa?.length ? <> · CAA: <span className="mono">{cur.tracking_domain_caa.join(", ")}</span></> : null}
        </span>
      </form>
    </section>
  );
}

function DomainTracking({ d }: { d: Domain }) {
  useLocale();
  const q = useDomainTracking(d.id);
  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  if (!q.data) return <Loading rows={2} />;
  return <DomainTrackingForm key={`${q.data.tracking_domain ?? ""}/${q.data.tracking_domain_status}/${q.data.tracking_open}/${q.data.tracking_click}/${q.data.tracking_plaintext}/${q.data.tracking_metadata}/${q.data.tracking_require_consent}`} id={d.id} cur={q.data} />;
}

/** Sending/receiving switches and MTA-STS mode for this domain (Edit sending dialog). */
function SendingSettings({ d }: { d: Domain }) {
  useLocale();
  const update = useUpdateDomain();
  const [open, setOpen] = useState(false);
  const [sending, setSending] = useState(d.sending);
  const [receiving, setReceiving] = useState(d.receiving);
  const currentMtaSts = d.mta_sts_mode ?? "off";
  const [mtaStsMode, setMtaStsMode] = useState<"off" | "testing" | "enforce">(currentMtaSts);
  const openDialog = () => {
    setSending(d.sending);
    setReceiving(d.receiving);
    setMtaStsMode(d.mta_sts_mode ?? "off");
    setOpen(true);
  };
  const body: Schemas["UpdateDomainRequest"] = {};
  if (sending !== d.sending) body.sending = sending;
  if (receiving !== d.receiving) body.receiving = receiving;
  if (receiving && mtaStsMode !== currentMtaSts) body.mta_sts_mode = mtaStsMode;
  const save = () =>
    update.mutate(
      { id: d.id, body },
      {
        onSuccess: () => {
          setOpen(false);
          toast.success(t("Domain updated"), { description: d.name });
        },
        onError: (err) => toast.error(t("Update failed"), { description: err instanceof ApiError ? err.message : t("The request failed.") }),
      },
    );
  return (
    <section className="section" data-testid="sending-settings">
      <div className="section-head">
        <h2>{t("Sending settings")}</h2>
        <span className="meta">{role(d)}</span>
        <Button variant="secondary" size="sm" onClick={openDialog} data-testid="edit-sending">{t("Edit sending")}</Button>
      </div>
      <p className="field-help">
        {t("Sending")} {d.sending ? t("on") : t("off")}: {d.sending ? t("live sends from this domain are accepted.") : t("live sends are refused at acceptance and queued mail fails at handoff; test-mode sends still record in the sandbox.")}{" "}
        {t("Receiving")} {d.receiving ? t("on") : t("off")}: {d.receiving ? t("pushed inbound is stored.") : t("pushes to this domain are refused before storage, so the pusher keeps the message.")}
      </p>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="domain-edit-dialog">
          <DialogHeader>
            <DialogTitle className="text-lg font-semibold">{t("Edit sending for {name}", { name: d.name })}</DialogTitle>
            <DialogDescription>{t("The domain name cannot change. Turning sending or receiving off takes effect on the next send or push.")}</DialogDescription>
          </DialogHeader>
          <div className="field">
            <span className="field-label">{t("Sending")}</span>
            <Seg label={t("Sending")} value={sending ? "on" : "off"} onChange={(v) => setSending(v === "on")} options={[{ value: "on", label: t("On") }, { value: "off", label: t("Off") }]} />
            <span className="field-help">{t("Off refuses live-key sends from this domain. Test-mode sends still record in the sandbox.")}</span>
          </div>
          <div className="field">
            <span className="field-label">{t("Receiving")}</span>
            <Seg label={t("Receiving")} value={receiving ? "on" : "off"} onChange={(v) => setReceiving(v === "on")} options={[{ value: "on", label: t("On") }, { value: "off", label: t("Off") }]} />
            <span className="field-help">{t("Off refuses pushed inbound for this domain before storage; the pusher keeps the message and can retry.")}</span>
          </div>
          {receiving && (
            <div className="field">
              <span className="field-label">{t("MTA-STS mode")}</span>
              <div data-testid="domain-edit-mta-sts">
                <Seg<"off" | "testing" | "enforce">
                  label={t("MTA-STS mode")}
                  value={mtaStsMode}
                  onChange={setMtaStsMode}
                  options={[
                    { value: "off", label: t("Off") },
                    { value: "testing", label: t("Testing") },
                    { value: "enforce", label: t("Enforce") },
                  ]}
                />
              </div>
              <span className="field-help">{t("Publishes the RFC 8461 policy text served at GET /v1/domains/{id}/mta-sts.txt.", { id: d.id })}</span>
            </div>
          )}
          <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
            <Button variant="secondary" onClick={() => setOpen(false)}>{t("Cancel")}</Button>
            <Button onClick={save} disabled={update.isPending || Object.keys(body).length === 0} data-testid="domain-edit-save">{update.isPending ? t("Saving") : t("Save changes")}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </section>
  );
}

/**
 * Which provider row delivers this domain's mail, or the instance provider when
 * none is selected. Changing the selection resets the domain to pending until
 * DNS is re-checked (PATCH /v1/domains/:id).
 */
function DomainProvider({ d }: { d: Domain }) {
  useLocale();
  const project = useProject();
  const providers = useProviders();
  const update = useUpdateDomainProvider();
  const [error, setError] = useState<string | null>(null);
  const list = providers.data?.data ?? [];
  const selected = list.find((p) => p.id === d.provider_id);
  const apply = (providerId: string | null) => {
    setError(null);
    update.mutate(
      { id: d.id, providerId },
      {
        onSuccess: () => toast.success(t("Provider selection updated"), { description: d.name }),
        onError: (err) => {
          setError(err instanceof ApiError ? `${err.message} (${err.code})` : t("The request failed."));
          toast.error(t("Selection not saved"), { description: err instanceof ApiError ? err.message : t("The request failed.") });
        },
      },
    );
  };
  return (
    <section className="section" aria-label={t("Outbound provider")} data-testid="domain-provider">
      <div className="section-head">
        <h2>{t("Outbound provider")}</h2>
        <span className="meta">
          {selected ? `${selected.name} - ${routingSummary(selected)}` : `${t("Instance provider")}${d.provider ? ` (${d.provider.toUpperCase()})` : ""}`}
        </span>
      </div>
      <div className="grid max-w-xl gap-2">
        <label className="field-label" htmlFor="domain-provider-select">{t("Deliver {name} through", { name: d.name })}</label>
        <Select
          id="domain-provider-select"
          className="h-10 w-full rounded-md border border-border-strong bg-bg px-3 text-md text-fg outline-none focus-visible:border-fg disabled:opacity-50"
          value={d.provider_id ?? ""}
          disabled={providers.isPending || update.isPending}
          onChange={(e) => apply(e.target.value === "" ? null : e.target.value)}
          data-testid="domain-provider-select"
        >
          <option value="">{t("Instance provider")}</option>
          {list.map((p) => <option key={p.id} value={p.id}>{p.name} ({p.type.toUpperCase()}, {routingSummary(p)})</option>)}
        </Select>
        <p className="field-help">
          {t("Manage rows on the ")}<Link className="link" to={`/p/${project}/providers`}>{t("Providers")}</Link>{t(" screen. Changing the selection resets this domain to pending until DNS is re-checked.")}
        </p>
        {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
      </div>
    </section>
  );
}

type HealthCheck = Schemas["DomainHealthCheck"];

/** One daily-check snapshot as a pill plus a plain-words detail line. When
 * the DNS lookup failed that run (records_found null) the snapshot carries
 * the previous drift state, so only the blocklist result is fresh news. */
function healthSummary(c: HealthCheck) {
  if (c.blocklisted.length > 0) return { label: t("Blocklisted"), tincture: "gules", detail: t("Listed on {list}", { list: c.blocklisted.join(", ") }) };
  if (c.dns_drift) return { label: t("DNS drift"), tincture: "gules", detail: t("{found} of {required} required records found", { found: formatNumber(c.records_found ?? 0), required: formatNumber(c.records_required) }) };
  if (c.records_found === null) return { label: t("Healthy"), tincture: "vert", detail: t("Blocklist check clean; DNS lookup failed that day") };
  return { label: t("Healthy"), tincture: "vert", detail: t("All {required} required records found", { required: formatNumber(c.records_required) }) };
}

/** The domain's daily health-check history, newest first: each run's date,
 * status and what changed, so drift and listing episodes (and their
 * recoveries) read as a timeline. History is pruned after 180 days. */
function HealthHistory({ id }: { id: string }) {
  useLocale();
  const history = useDomainHealthHistory(id);
  const rows = history.data?.data ?? [];
  return (
    <section className="section" aria-label={t("Daily health checks")} data-testid="health-history">
      <div className="section-head">
        <h2>{t("Daily health checks")}</h2>
        <span className="meta">{t("kept for 180 days")}</span>
      </div>
      {history.isPending ? (
        <p className="subtle text-sm">{t("Loading check history...")}</p>
      ) : history.isError ? (
        <p className="text-sm text-gules-text" role="alert">{t("Could not load the check history.")} <button type="button" className="link" onClick={() => void history.refetch()}>{t("Retry")}</button></p>
      ) : rows.length === 0 ? (
        <p className="subtle text-sm">{t("No daily checks yet. Herald checks verified domains once a day and records each run here.")}</p>
      ) : (
        <ol className="grid gap-2">
          {rows.map((c) => {
            const s = healthSummary(c);
            return (
              <li key={c.id} className="flex flex-wrap items-baseline gap-x-4 gap-y-1" data-testid="health-check-row">
                <span className="tabular-nums text-sm">{c.checked_at.slice(0, 10)}</span>
                <span className={`pill t-${s.tincture}`}>{s.label}</span>
                <span className="subtle text-sm">{s.detail}</span>
              </li>
            );
          })}
        </ol>
      )}
    </section>
  );
}

/** Delete domain behind a typed confirmation (ui.md 2.7 and 3.5). */
function DeleteDomain({ d }: { d: Domain }) {
  useLocale();
  const project = useProject();
  const navigate = useNavigate();
  const del = useDeleteDomain();
  const [open, setOpen] = useState(false);
  const [typed, setTyped] = useState("");
  const [error, setError] = useState<string | null>(null);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    try {
      await del.mutateAsync(d.id);
      setOpen(false);
      toast.success(t("Domain deleted"), { description: d.name });
      void navigate(`/p/${project}/domains`);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.message} (${err.code})` : t("The request failed."));
    }
  };

  return (
    <section className="section">
      <div className="section-head">
        <h2>{t("Delete domain")}</h2>
      </div>
      <p className="subtle text-sm">
        {t("Removing {name} deletes its DNS verification state and herald DKIM key. Mail already sent from it keeps its history.", { name: d.name })}
      </p>
      <div className="mt-4">
        <Button
          variant="danger"
          data-testid="delete-domain"
          onClick={() => {
            setTyped("");
            setError(null);
            setOpen(true);
          }}
        >
          {t("Delete domain")}
        </Button>
      </div>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="delete-domain-dialog">
          <DialogHeader>
            <DialogTitle className="text-lg font-semibold">{t("Delete {name}?", { name: d.name })}</DialogTitle>
            <DialogDescription>
              {t("This cannot be undone. The name can be added again afterwards, with a fresh DKIM key.")}
            </DialogDescription>
          </DialogHeader>
          <form className="grid gap-4" id="delete-domain-form" onSubmit={(e) => void submit(e)}>
            <div className="field">
              <Label htmlFor="dd-confirm">{t("Type {name} to confirm", { name: d.name })}</Label>
              <Input
                id="dd-confirm"
                autoComplete="off"
                spellCheck={false}
                value={typed}
                onChange={(e) => setTyped(e.target.value)}
                data-testid="delete-domain-confirm"
              />
            </div>
            {error && (
              <p className="text-sm text-gules-text" role="alert">
                {error}
              </p>
            )}
          </form>
          <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
            <Button variant="secondary" onClick={() => setOpen(false)}>
              {t("Cancel")}
            </Button>
            <Button
              type="submit"
              form="delete-domain-form"
              variant="danger"
              disabled={typed !== d.name || del.isPending}
              data-testid="delete-domain-submit"
            >
              {t("Delete domain")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </section>
  );
}


function SenderAddresses() {
  useLocale();
  const project = useProject();
  const senders = useSenders();
  const create = useCreateSender();
  const update = useUpdateSender();
  const remove = useDeleteSender();
  const [email, setEmail] = useState("");
  const [displayName, setDisplayName] = useState("");
  const [replyTo, setReplyTo] = useState("");
  const [isDefault, setIsDefault] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const rows = senders.data?.data ?? [];

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    try {
      await create.mutateAsync({
        email: email.trim(),
        ...(displayName.trim() ? { display_name: displayName.trim() } : {}),
        ...(replyTo.trim() ? { reply_to: replyTo.trim() } : {}),
        is_default: isDefault,
      });
      setEmail("");
      setDisplayName("");
      setReplyTo("");
      setIsDefault(false);
      toast.success(t("Sending address added"));
    } catch (err) {
      setError(err instanceof ApiError ? err.message : t("The request failed."));
    }
  };

  return (
    <section className="section" aria-label={t("Sending addresses")} data-testid="sender-addresses">
      <div className="section-head">
        <h2>{t("Sending addresses")}</h2>
        <span className="meta">{tn(rows.length, "{count} configured")}</span>
      </div>
      <p className="field-help">
        {t("Configure multiple sender identities for this project. Requests to POST /v1/emails can omit from to use the default sender, or pass any verified address explicitly.")}
      </p>
      <form className="mt-4 grid gap-3 sm:grid-cols-4 sm:items-end" onSubmit={(e) => void submit(e)} data-testid="sender-form">
        <div className="field">
          <Label htmlFor="sender-email">{t("Email address")}</Label>
          <Input id="sender-email" type="email" required value={email} onChange={(e) => setEmail(e.target.value)} placeholder="e.g. billing@example.org" data-testid="sender-email" />
        </div>
        <div className="field">
          <Label htmlFor="sender-name">{t("Display name")}</Label>
          <Input id="sender-name" value={displayName} onChange={(e) => setDisplayName(e.target.value)} placeholder="e.g. Acme Billing" data-testid="sender-name" />
        </div>
        <div className="field">
          <Label htmlFor="sender-reply">{t("Default reply-to")}</Label>
          <Input id="sender-reply" type="email" value={replyTo} onChange={(e) => setReplyTo(e.target.value)} placeholder="e.g. replies@example.org" data-testid="sender-reply-to" />
        </div>
        <div className="flex flex-wrap items-center gap-3">
          <div className="flex min-h-6 items-center gap-2 text-sm">
            <SwitchButton checked={isDefault} onToggle={() => setIsDefault((v) => !v)} label={t("Default")} testId="sender-default" />
            <span>{t("Default")}</span>
          </div>
          <Button type="submit" disabled={create.isPending} data-testid="sender-add">{create.isPending ? t("Adding") : t("Add address")}</Button>
        </div>
      </form>
      {error && <p className="mt-2 text-sm text-gules-text" role="alert">{error}</p>}
      {senders.isError ? (
        <ErrorState error={senders.error} retry={() => void senders.refetch()} />
      ) : rows.length > 0 ? (
        <table className="table table-stack mt-4" aria-label={t("Sending addresses")} data-testid="sender-table">
          <thead>
            <tr>
              <th scope="col">{t("From address")}</th>
              <th scope="col">{t("Domain status")}</th>
              <th scope="col">{t("Reply-to")}</th>
              <th scope="col" className="num">{t("Actions")}</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((si) => (
              <tr key={si.id} data-testid="sender-row">
                <td>
                  <div className="two">
                    <span className="flex flex-wrap items-center gap-2">
                      <span className="mono">{si.from_header}</span>
                      {si.is_default && <span className="tag">{t("Default")}</span>}
                    </span>
                    <span className="s mono">{si.email}</span>
                  </div>
                </td>
                <td>
                  <span className="flex flex-wrap items-center gap-2">
                    <Mark status={si.verified ? "verified" : si.domain_status === "unregistered" ? "pending" : si.domain_status} label="" />
                    <span>{si.verified ? t("Verified") : si.domain_status}</span>
                    {!si.verified && (
                      <Link className="link text-xs" to={si.domain_id ? `/p/${project}/domains/${si.domain_id}` : `/p/${project}/setup?role=sending&domainName=${encodeURIComponent(si.domain_name)}`}>
                        {si.domain_id ? t("Verify domain") : t("Add domain")}
                      </Link>
                    )}
                  </span>
                </td>
                <td className="mono subtle">{si.reply_to || "-"}</td>
                <td className="num">
                  <div className="flex justify-end gap-1">
                    {!si.is_default && (
                      <Button variant="ghost" size="sm" onClick={() => update.mutate({ id: si.id, body: { is_default: true } })} disabled={update.isPending}>
                        {t("Set default")}
                      </Button>
                    )}
                    <Button variant="ghost" size="sm" className="act-danger" onClick={() => remove.mutate(si.id)} disabled={remove.isPending}>
                      {t("Delete")}
                    </Button>
                  </div>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      ) : null}
    </section>
  );
}

export default function Domains() {
  useLocale();
  const { id } = useParams();
  const project = useProject();
  const navigate = useNavigate();
  const domains = useDomains();
  const records = useDomainRecords(id);
  const [params, setParams] = useSearchParams();
  const q = (params.get("q") ?? "").toLowerCase();
  const list = domains.data?.data ?? [];
  const shown = q ? list.filter((d) => d.name.toLowerCase().includes(q)) : list;
  const setup = () => void navigate(`/p/${project}/setup`);

  if (domains.isError) return <ErrorState error={domains.error} retry={() => void domains.refetch()} />;
  if (!domains.data) return <Loading rows={4} />;
  if (q && shown.length === 0 && !id) {
    return (
      <Empty title={t("No domains match")} action={<Button variant="secondary" onClick={() => setParams({}, { replace: true })}>{t("Show all")}</Button>}>
        {t("Nothing matching “{q}”. Widen the filter to see every domain in this project.", { q: params.get("q") ?? "" })}
      </Empty>
    );
  }
  if (!id && shown.length > 0) {
    // Open the domain that needs attention first.
    const first = shown.find((d) => d.status !== "verified" || d.dns_drift || !!d.blocklisted?.length) ?? shown[0];
    if (first) return <Navigate to={first.id} replace />;
  }
  // The verify call keeps the list fresh; the records response carries the newest copy.
  const d = records.data?.domain ?? list.find((x) => x.id === id);

  return (
    <>
      <PageHead title={t("Domains")} sub={t("Verify the domains you send from and accept mail on. DNS health is checked continuously while open.")} actions={id && <CurlButton path={`/v1/domains/${id}/records`} />} />
      {list.length === 0 ? (
        <Empty title={t("No domains yet")} action={<Button onClick={setup}><Plus />{t("Add a domain")}</Button>}>
          {t("herald sends from domains you verify. Add one and herald lists the DNS records to publish.")}
        </Empty>
      ) : (
        <>
          <nav className="switcher" aria-label={t("Domains")}>
            {shown.map((x) => (
              <button key={x.id} type="button" className="chip" aria-pressed={x.id === id} onClick={() => void navigate(`/p/${project}/domains/${x.id}`, { replace: true })} data-testid="domain-chip">
                <Mark status={x.status} label="" />
                {x.name}
                {!x.sending && <span className="sub">{t("receiving")}</span>}
              </button>
            ))}
            <button type="button" className="chip add" onClick={setup}><Plus size={16} />{t("Add domain")}</button>
          </nav>
          {!d ? (
            <ErrorState error={new Error(t("This domain is not in this project."))} />
          ) : records.isError ? (
            <ErrorState error={records.error} retry={() => void records.refetch()} />
          ) : !records.data ? (
            <Loading rows={4} />
          ) : (
            <>
              <Verify d={d} records={records.data.records} allDomains={list} />
              {d.sending && <DomainProvider d={d} />}
              <ReceivingStatus d={d} />
              <SendingSettings d={d} />
              <DomainTracking d={d} />
              <SenderAddresses />
              <TlsrptReports d={d} />
              <MtaStsPolicy d={d} />
              <ProviderInstructions instructions={records.data.instructions} />
              <section className="section">
                <div className="section-head">
                  <h2>{t("DNS records")}</h2>
                  <span className="meta">
                    {tn(records.data.records.filter((r) => r.required).length, "{count} required")}{records.data.records.some((r) => !r.required) && t(", {count} recommended", { count: formatNumber(records.data.records.filter((r) => !r.required).length) })}
                  </span>
                </div>
                <DnsRecords records={records.data.records} />
              </section>
              <HealthHistory id={d.id} />
              <DeleteDomain d={d} />
            </>
          )}
        </>
      )}
    </>
  );
}
