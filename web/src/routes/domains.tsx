import { Fragment, useState, type FormEvent } from "react";
import { Plus } from "lucide-react";
import { Link, Navigate, useNavigate, useParams, useSearchParams } from "react-router";
import { toast } from "sonner";

import { ApiError, type Schemas } from "@/api/client";
import { useDeleteDomain, useDomainHealthHistory, useDomainRecords, useDomains, useMtaStsPolicy, useProviders, useTlsrptReports, useUpdateDomain, useUpdateDomainProvider } from "@/api/queries";
import { Seal } from "@/components/brand/devices";
import { CopyButton } from "@/components/brand/copy-button";
import { Mark } from "@/components/brand/marks";
import { CurlButton, Empty, ErrorState, Loading, PageHead, Seg } from "@/components/common";
import { DnsActions, DnsRecords, ProviderInstructions } from "@/components/dns-records";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { outstanding } from "@/lib/dns";
import { useProject } from "@/lib/project";

import { routingSummary } from "./providers";
import { statusOf } from "@/lib/status";

type Domain = Schemas["Domain"];
type Rec = Schemas["DnsRecord"];

const role = (d: Domain) => (d.sending && d.receiving ? "sending and receiving" : d.receiving ? "receiving" : d.sending ? "sending" : "paused");

export interface VerifyCopy {
  title: string;
  text: string;
}

/** The headline and explanation for where verification stands, in plain words. */
export function verifyCopy(d: Domain, records: Rec[]): VerifyCopy {
  const failed = records.filter((r) => r.required && r.state === "error");
  if (failed.length > 0) {
    return {
      title: "Herald can't check DNS right now",
      text: `The lookup itself failed on this instance, so herald can't tell whether ${failed.length === 1 ? "the record is" : "the records are"} published yet. Nothing was marked missing or failing; check again shortly.`,
    };
  }
  const left = outstanding(records);
  const n = records.filter((r) => r.required).length;
  const goal = d.sending ? `herald starts sending from ${d.name}` : `Mail to ${d.name} reaches herald`;
  if (left.length === 0) {
    return {
      title: `${d.name} is verified`,
      text: d.sending ? (d.provider === "ses" ? `All ${n} records herald can check resolve. SES signs after its identity and Easy DKIM setup are complete in AWS.` : d.provider === "postmark" ? `All ${n} records herald can check resolve. Postmark signs after its sender-domain setup is complete in Postmark.` : d.provider === "mailgun" ? `All ${n} records herald can check resolve. Mailgun signs after its sender-domain setup is complete in Mailgun.` : d.provider === "brevo" ? `All ${n} records herald can check resolve. Brevo signs after its sender-domain setup is complete in Brevo.` : d.provider === "sparkpost" ? `All ${n} records herald can check resolve. SparkPost signs after its sending-domain setup is complete in SparkPost.` : d.provider === "scaleway" ? `All ${n} records herald can check resolve. Scaleway signs after its sender-domain setup is complete in Scaleway.` : d.provider === "mailjet" ? `All ${n} records herald can check resolve. Mailjet signs after its sender-domain setup is complete in Mailjet.` : `All ${n} required records resolve, so herald can sign and send from ${d.name}.`) : `The MX record resolves, so mail to ${d.name} reaches herald.`,
    };
  }
  if (d.status === "failing") {
    return {
      title: left.length === 1 ? `${left[0]?.purpose ?? "A record"} stopped resolving` : `${left.length} records stopped resolving`,
      text: `herald found ${left.length === 1 ? "it" : "them"} before, but not on the last check. Put ${left.length === 1 ? "it" : "them"} back at your DNS host; receivers may reject mail from ${d.name} until then.`,
    };
  }
  return {
    title: left.length === 1 ? `${left[0]?.purpose ?? "One record"} is missing` : left.length === n ? `Add ${n} records to verify ${d.name}` : `${left.length} records are missing`,
    text: d.provider === "scaleway" && d.sending
      ? `Add ${left.length === 1 ? "it" : "them"} at your DNS host. This completes herald's local DNS check; finish the Scaleway sender-domain setup below before sending. Most hosts publish within minutes, some take up to a day.`
      : d.provider === "brevo" && d.sending
      ? `Add ${left.length === 1 ? "it" : "them"} at your DNS host. This completes herald's local DNS check; finish the Brevo sender-domain setup below before sending. Most hosts publish within minutes, some take up to a day.`
      : d.provider === "sparkpost" && d.sending
      ? `Add ${left.length === 1 ? "it" : "them"} at your DNS host. This completes herald's local DNS check; finish the SparkPost sending-domain setup below before sending. Most hosts publish within minutes, some take up to a day.`
      : d.provider === "mailgun" && d.sending
      ? `Add ${left.length === 1 ? "it" : "them"} at your DNS host. This completes herald's local DNS check; finish the Mailgun sender-domain setup below before sending. Most hosts publish within minutes, some take up to a day.`
      : d.provider === "postmark" && d.sending
      ? `Add ${left.length === 1 ? "it" : "them"} at your DNS host. This completes herald's local DNS check; finish the Postmark sender-domain setup below before sending. Most hosts publish within minutes, some take up to a day.`
      : (d.provider === "ses" || d.provider === "sesv2") && d.sending
      ? `Add ${left.length === 1 ? "it" : "them"} at your DNS host. This completes herald's local DNS check; finish the SES identity and Easy DKIM steps below before sending. Most hosts publish within minutes, some take up to a day.`
      : `Add ${left.length === 1 ? "it" : "them"} at your DNS host. ${goal} as soon as all ${n} resolve. Most hosts publish within minutes, some take up to a day.`,
  };
}

function Verify({ d, records }: { d: Domain; records: Rec[] }) {
  const s = statusOf(d.status);
  const done = d.status === "verified";
  const copy = verifyCopy(d, records);
  const via = d.provider ? `${d.sending ? "Sending" : "Receiving"} through ${d.provider.toUpperCase()}${d.region ? `, ${d.region}` : ""}` : `For ${role(d)}`;
  return (
    <section className="card verify" aria-label="Verification" data-testid="verify">
      <Seal of={d.records_required} done={d.records_found} tincture={d.status === "failing" ? "gules" : "vert"}>
        <div className="figure">{d.records_found}<small>/{d.records_required}</small></div>
        <div className="figure-l">records found</div>
      </Seal>
      <div className="min-w-0">
        <div className="eyebrow-st">
          <span className={`pill t-${s.tincture}`}><Mark status={d.status} label="" />{done ? "Verified" : d.status === "failing" ? "Failing" : "Not verified yet"}</span>
          {d.dns_drift && <span className="pill t-gules" data-testid="dns-drift">DNS drift</span>}
          {!!d.blocklisted?.length && <span className="pill t-gules" data-testid="blocklisted">Blocklisted</span>}
          <span className="subtle text-sm">{via}</span>
        </div>
        <h2>{copy.title}</h2>
        <p>{copy.text}</p>
        {d.dns_drift && (
          <p data-testid="dns-drift-note">
            Herald&apos;s daily DNS check found published records that no longer match what was verified
            {d.dns_checked_at ? ` (last checked ${d.dns_checked_at.slice(0, 10)})` : ""}. Put the records back at your DNS host; project alerts fire while the drift lasts.
          </p>
        )}
        {!!d.blocklisted?.length && (
          <p data-testid="blocklisted-note">
            Herald&apos;s daily blocklist check found {d.name} listed on {d.blocklisted.join(", ")}
            {d.blocklist_checked_at ? ` (last checked ${d.blocklist_checked_at.slice(0, 10)})` : ""}. Receivers may reject mail from {d.name} until the listing clears; follow the zone&apos;s delisting process. Project alerts fire while the listing lasts.
          </p>
        )}
        {d.dkim_public_key && d.dkim_selector ? (
          <p className="subtle text-sm">DKIM: {d.dkim_selector}._domainkey.{d.name}</p>
        ) : null}
        <div className="mt-6">
          <DnsActions id={d.id} records={records} checkedAt={d.checked_at} every={done ? null : 60_000} />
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
  return `${report.period_start.slice(0, 10)} – ${report.period_end.slice(0, 10)}`;
}

/** Total failure rows across a page of reports. */
export function tlsrptFailureTotal(reports: Schemas["TlsrptReport"][]): number {
  return reports.reduce((n, r) => n + r.failure_count, 0);
}

/** TLS-RPT reports the project ingested for this domain: who reported, the period, how much failed and why. */
function TlsrptReports({ d }: { d: Domain }) {
  const q = useTlsrptReports(d.name);
  const rows = q.data?.data ?? [];
  const [expanded, setExpanded] = useState<string | null>(null);
  return (
    <section className="section" aria-label="TLS-RPT reports" data-testid="tlsrpt-reports">
      <div className="section-head">
        <h2>TLS-RPT reports</h2>
        <span className="meta">
          {q.data ? `${rows.length} report${rows.length === 1 ? "" : "s"} · ${tlsrptFailureTotal(rows)} failure${tlsrptFailureTotal(rows) === 1 ? "" : "s"}` : "receiving health"}
        </span>
      </div>
      <p className="field-help">
        When a sending MTA cannot negotiate TLS with {d.name}, it may send a TLS-RPT report to the mailbox your TLS
        policy names. Herald parses those reports out of inbound mail; each row below is one report for this domain.
      </p>
      {q.isError ? (
        <p className="text-sm text-gules-text" role="alert">
          Could not read TLS-RPT reports.{" "}
          <Button variant="secondary" size="sm" onClick={() => void q.refetch()}>Retry</Button>
        </p>
      ) : !q.data ? (
        <p className="text-sm text-fg-muted" aria-busy="true">Loading TLS-RPT reports…</p>
      ) : rows.length === 0 ? (
        <p className="text-sm text-fg-muted" data-testid="tlsrpt-empty">
          No TLS-RPT reports for {d.name} yet. If delivery to this domain starts failing TLS, the sending
          MTA&rsquo;s report lands here once it reaches a herald inbound mailbox.
        </p>
      ) : (
        <table className="table table-stack" aria-label={`TLS-RPT reports for ${d.name}`}>
          <thead>
            <tr>
              <th scope="col">Reporting organisation</th>
              <th scope="col">Period</th>
              <th scope="col" className="num">Failures</th>
              <th scope="col">Failure types</th>
              <th scope="col"><span className="sr-only">Failure rows</span></th>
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
                    <td><span className="gl-l">Period</span>{tlsrptPeriodLabel(r)}</td>
                    <td className="num"><span className="gl-l">Failures</span>{r.failure_count}</td>
                    <td><span className="gl-l">Failure types</span>{breakdown.length === 0 ? "—" : breakdown.map((b) => `${b.resultType} ×${b.count}`).join(", ")}</td>
                    <td>
                      <Button
                        variant="secondary"
                        size="sm"
                        aria-expanded={open}
                        data-testid="tlsrpt-toggle"
                        onClick={() => setExpanded(open ? null : r.id)}
                      >
                        {open ? "Hide failures" : "Show failures"}
                      </Button>
                    </td>
                  </tr>
                  {open && (
                    <tr>
                      <td colSpan={5}>
                        {r.failures.length === 0 ? (
                          <p className="text-sm text-fg-muted">No failure rows in this report.</p>
                        ) : (
                          <ul className="grid gap-1.5" data-testid="tlsrpt-failures">
                            {r.failures.map((f, i) => (
                              <li key={`${f.mx_host}-${f.sending_mta_ip}-${f.result_type}-${i}`} className="font-mono text-xs break-all">
                                <span className="font-medium">{f.mx_host}{f.receiving_mx_port ? `:${f.receiving_mx_port}` : ""}</span>
                                {" · sender "}{f.sending_mta_ip}{" → receiver "}{f.receiving_mta_ip}
                                {" · "}<span className="text-gules-text">{f.result_type}</span>
                                {f.additional_info_uri ? (
                                  f.additional_info_uri.startsWith("https://") ? (
                                    <> · <a className="link" href={f.additional_info_uri} target="_blank" rel="noreferrer">more info</a></>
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
  const enabled = d.receiving && !!d.mta_sts_mode && d.mta_sts_mode !== "off";
  const q = useMtaStsPolicy(d.id, enabled);
  if (!enabled) return null;
  return (
    <section className="section" aria-label="MTA-STS policy" data-testid="mta-sts-policy">
      <div className="section-head">
        <h2>MTA-STS policy</h2>
        <span className="meta">{d.mta_sts_mode}</span>
        {q.data && <CopyButton value={q.data} label="Copy MTA-STS policy" />}
      </div>
      <p className="field-help">
        Publish this text at <code>https://mta-sts.{d.name}/.well-known/mta-sts.txt</code> by pointing that subdomain at
        herald (reverse proxy) and forwarding the path to <code>GET /v1/domains/{d.id}/mta-sts.txt</code>.
      </p>
      {q.isError ? (
        <p className="text-sm text-gules-text" role="alert">
          Could not read the MTA-STS policy.{" "}
          <Button variant="secondary" size="sm" onClick={() => void q.refetch()}>Retry</Button>
        </p>
      ) : !q.data ? (
        <p className="text-sm text-fg-muted" aria-busy="true">Loading MTA-STS policy…</p>
      ) : (
        <pre className="code whitespace-pre-wrap" data-testid="mta-sts-policy-text">{q.data}</pre>
      )}
    </section>
  );
}

/** Sending/receiving switches for this domain (Edit sending dialog). The
 * provider selection itself lives in the Outbound provider section below;
 * this dialog only carries the two switches, so a save that changes neither
 * field the operator toggled never resets DNS verification. */
function SendingSettings({ d }: { d: Domain }) {
  const update = useUpdateDomain();
  const [open, setOpen] = useState(false);
  const [sending, setSending] = useState(d.sending);
  const [receiving, setReceiving] = useState(d.receiving);
  const openDialog = () => {
    setSending(d.sending);
    setReceiving(d.receiving);
    setOpen(true);
  };
  const body: Schemas["UpdateDomainRequest"] = {};
  if (sending !== d.sending) body.sending = sending;
  if (receiving !== d.receiving) body.receiving = receiving;
  const save = () =>
    update.mutate(
      { id: d.id, body },
      {
        onSuccess: () => {
          setOpen(false);
          toast.success("Domain updated", { description: d.name });
        },
        onError: (err) => toast.error("Update failed", { description: err instanceof ApiError ? err.message : "The request failed." }),
      },
    );
  return (
    <section className="section" data-testid="sending-settings">
      <div className="section-head">
        <h2>Sending settings</h2>
        <span className="meta">{role(d)}</span>
        <Button variant="secondary" size="sm" onClick={openDialog} data-testid="edit-sending">Edit sending</Button>
      </div>
      <p className="field-help">
        Sending {d.sending ? "on" : "off"}: {d.sending ? "live sends from this domain are accepted." : "live sends are refused at acceptance and queued mail fails at handoff; test-mode sends still record in the sandbox."}{" "}
        Receiving {d.receiving ? "on" : "off"}: {d.receiving ? "pushed inbound is stored." : "pushes to this domain are refused before storage, so the pusher keeps the message."}
      </p>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="domain-edit-dialog">
          <DialogHeader>
            <DialogTitle className="text-lg font-semibold">Edit sending for {d.name}</DialogTitle>
            <DialogDescription>The domain name cannot change. Turning sending or receiving off takes effect on the next send or push.</DialogDescription>
          </DialogHeader>
          <div className="field">
            <span className="field-label">Sending</span>
            <Seg label="Sending" value={sending ? "on" : "off"} onChange={(v) => setSending(v === "on")} options={[{ value: "on", label: "On" }, { value: "off", label: "Off" }]} />
            <span className="field-help">Off refuses live-key sends from this domain. Test-mode sends still record in the sandbox.</span>
          </div>
          <div className="field">
            <span className="field-label">Receiving</span>
            <Seg label="Receiving" value={receiving ? "on" : "off"} onChange={(v) => setReceiving(v === "on")} options={[{ value: "on", label: "On" }, { value: "off", label: "Off" }]} />
            <span className="field-help">Off refuses pushed inbound for this domain before storage; the pusher keeps the message and can retry.</span>
          </div>
          <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
            <Button variant="secondary" onClick={() => setOpen(false)}>Cancel</Button>
            <Button onClick={save} disabled={update.isPending || Object.keys(body).length === 0} data-testid="domain-edit-save">{update.isPending ? "Saving" : "Save changes"}</Button>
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
        onSuccess: () => toast.success("Provider selection updated", { description: d.name }),
        onError: (err) => {
          setError(err instanceof ApiError ? `${err.message} (${err.code})` : "The request failed.");
          toast.error("Selection not saved", { description: err instanceof ApiError ? err.message : "The request failed." });
        },
      },
    );
  };
  return (
    <section className="section" aria-label="Outbound provider" data-testid="domain-provider">
      <div className="section-head">
        <h2>Outbound provider</h2>
        <span className="meta">
          {selected ? `${selected.name} - ${routingSummary(selected)}` : `Instance provider${d.provider ? ` (${d.provider.toUpperCase()})` : ""}`}
        </span>
      </div>
      <div className="grid max-w-xl gap-2">
        <label className="field-label" htmlFor="domain-provider-select">Deliver {d.name} through</label>
        <select
          id="domain-provider-select"
          className="h-10 w-full rounded-md border border-border-strong bg-bg px-3 text-md text-fg outline-none focus-visible:border-fg disabled:opacity-50"
          value={d.provider_id ?? ""}
          disabled={providers.isPending || update.isPending}
          onChange={(e) => apply(e.target.value === "" ? null : e.target.value)}
          data-testid="domain-provider-select"
        >
          <option value="">Instance provider</option>
          {list.map((p) => <option key={p.id} value={p.id}>{p.name} ({p.type.toUpperCase()}, {routingSummary(p)})</option>)}
        </select>
        <p className="field-help">
          Manage rows on the <Link className="link" to={`/p/${project}/providers`}>Providers</Link> screen. Changing the selection resets this domain to pending until DNS is re-checked.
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
  if (c.blocklisted.length > 0) return { label: "Blocklisted", tincture: "gules", detail: `Listed on ${c.blocklisted.join(", ")}` };
  if (c.dns_drift) return { label: "DNS drift", tincture: "gules", detail: `${c.records_found ?? 0} of ${c.records_required} required records found` };
  if (c.records_found === null) return { label: "Healthy", tincture: "vert", detail: "Blocklist check clean; DNS lookup failed that day" };
  return { label: "Healthy", tincture: "vert", detail: `All ${c.records_required} required records found` };
}

/** The domain's daily health-check history, newest first: each run's date,
 * status and what changed, so drift and listing episodes (and their
 * recoveries) read as a timeline. History is pruned after 180 days. */
function HealthHistory({ id }: { id: string }) {
  const history = useDomainHealthHistory(id);
  const rows = history.data?.data ?? [];
  return (
    <section className="section" aria-label="Daily health checks" data-testid="health-history">
      <div className="section-head">
        <h2>Daily health checks</h2>
        <span className="meta">kept for 180 days</span>
      </div>
      {history.isPending ? (
        <p className="subtle text-sm">Loading check history...</p>
      ) : history.isError ? (
        <p className="text-sm text-gules-text" role="alert">Could not load the check history. <button type="button" className="link" onClick={() => void history.refetch()}>Retry</button></p>
      ) : rows.length === 0 ? (
        <p className="subtle text-sm">No daily checks yet. Herald checks verified domains once a day and records each run here.</p>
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
      toast.success("Domain deleted", { description: d.name });
      void navigate(`/p/${project}/domains`);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.message} (${err.code})` : "The request failed.");
    }
  };

  return (
    <section className="section">
      <div className="section-head">
        <h2>Delete domain</h2>
      </div>
      <p className="subtle text-sm">
        Removing {d.name} deletes its DNS verification state and herald DKIM key. Mail already sent from it keeps its
        history.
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
          Delete domain
        </Button>
      </div>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="delete-domain-dialog">
          <DialogHeader>
            <DialogTitle className="text-lg font-semibold">Delete {d.name}?</DialogTitle>
            <DialogDescription>
              This cannot be undone. The name can be added again afterwards, with a fresh DKIM key.
            </DialogDescription>
          </DialogHeader>
          <form className="grid gap-4" id="delete-domain-form" onSubmit={(e) => void submit(e)}>
            <div className="field">
              <Label htmlFor="dd-confirm">Type {d.name} to confirm</Label>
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
              Cancel
            </Button>
            <Button
              type="submit"
              form="delete-domain-form"
              variant="danger"
              disabled={typed !== d.name || del.isPending}
              data-testid="delete-domain-submit"
            >
              Delete domain
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </section>
  );
}


export default function Domains() {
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
      <Empty title="No domains match" action={<Button variant="secondary" onClick={() => setParams({}, { replace: true })}>Show all</Button>}>
        Nothing matching “{params.get("q")}”. Widen the filter to see every domain in this project.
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
      <PageHead title="Domains" sub="Where herald sends from and receives at." actions={id && <CurlButton path={`/v1/domains/${id}/records`} />} />
      {list.length === 0 ? (
        <Empty title="No domains yet" action={<Button onClick={setup}><Plus />Add a domain</Button>}>
          herald sends from domains you verify. Add one and herald lists the DNS records to publish.
        </Empty>
      ) : (
        <>
          <nav className="switcher" aria-label="Domains">
            {shown.map((x) => (
              <button key={x.id} type="button" className="chip" aria-pressed={x.id === id} onClick={() => void navigate(`/p/${project}/domains/${x.id}`, { replace: true })} data-testid="domain-chip">
                <Mark status={x.status} label="" />
                {x.name}
                {!x.sending && <span className="sub">receiving</span>}
              </button>
            ))}
            <button type="button" className="chip add" onClick={setup}><Plus size={16} />Add domain</button>
          </nav>
          {!d ? (
            <ErrorState error={new Error("This domain is not in this project.")} />
          ) : records.isError ? (
            <ErrorState error={records.error} retry={() => void records.refetch()} />
          ) : !records.data ? (
            <Loading rows={4} />
          ) : (
            <>
              <Verify d={d} records={records.data.records} />
              {d.sending && <DomainProvider d={d} />}
              <SendingSettings d={d} />
              <TlsrptReports d={d} />
              <MtaStsPolicy d={d} />
              <ProviderInstructions instructions={records.data.instructions} />
              <section className="section">
                <div className="section-head">
                  <h2>DNS records</h2>
                  <span className="meta">
                    {records.data.records.filter((r) => r.required).length} required
                    {records.data.records.some((r) => !r.required) && `, ${records.data.records.filter((r) => !r.required).length} recommended`}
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
