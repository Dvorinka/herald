import { Monitor, Send, Smartphone } from "lucide-react";
import { useState, type FormEvent } from "react";
import { Link } from "react-router";
import { toast } from "sonner";

import type { Schemas } from "@/api/client";
import { useBroadcastInsights, usePreflight, useTestBroadcast } from "@/api/queries/campaigns";
import { Meter, Swatch, type MeterPart } from "@/components/brand/devices";
import { Mark } from "@/components/brand/marks";
import { niceMax } from "@/components/brand/volume-chart";
import { ErrorState, Loading, Seg, errorText } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { formatHour, formatNumber, formatPercent } from "@/lib/format";
import { intlLocale, t, tn, tText, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";

type Preflight = Schemas["BroadcastPreflight"];
type Insights = Schemas["BroadcastInsights"];

const PREVIEW_CSP = `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; img-src data:">`;

const CHECK_TITLES = new Map(Object.entries({
  unsubscribe: "Unsubscribe link", sender_identity: "Sender identity", address_shown: "Postal address shown", privacy: "Privacy notice", consent: "Consent",
  domain: "Sending domain", reputation: "Sender reputation", blocklist: "Blocklists", quota: "Sending quota", pacing: "Pace",
  template: "Template", subject: "Subject line", plain_text: "Plain text version", size: "Message size", images: "Images", active_content: "Active content", links: "Links",
  audience: "Audience", role_addresses: "Shared mailboxes",
}));
const GROUPS = [["legal", "Legal"], ["sender", "Sender"], ["content", "Content"], ["audience", "Audience"]] as const;

/** Who gets it, who is left out and why, and every check, before anything is sent. */
export function PreflightPanel({ id }: { id: string }) {
  useLocale();
  const q = usePreflight(id, true);
  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  if (!q.data) return <Loading rows={4} />;
  return (
    <>
      <Readiness pre={q.data} />
      {q.data.sample && <Letter sample={q.data.sample} />}
    </>
  );
}

function Readiness({ pre }: { pre: Preflight }) {
  const project = useProject();
  const a = pre.audience;
  const count = (level: string) => pre.checks.filter((c) => c.level === level).length;
  const fails = count("fail"), warns = count("warn");
  const parts: MeterPart[] = [
    { key: "deliverable", label: "Will receive it", value: a.deliverable, tincture: "vert" },
    { key: "unsubscribed", label: "Unsubscribed", value: a.unsubscribed, tincture: "or" },
    { key: "suppressed", label: "Suppressed", value: a.suppressed, tincture: "argent" },
    { key: "capped", label: "Over the frequency cap", value: a.frequency_capped, tincture: "azure" },
  ];
  return (
    <section className={`ready ${fails ? "t-gules" : warns ? "t-or" : "t-vert"}`} aria-labelledby="ready-heading" data-testid="preflight">
      <div className="ready-top">
        <div>
          <p className="ready-k"><Mark status={fails ? "fail" : warns ? "warn" : "pass"} label="" />{fails ? tn(fails, "{count} check failed") : warns ? tn(warns, "{count} warning to review") : t("Every check passed")}</p>
          <h2 id="ready-heading">{fails ? t("Not ready to send") : t("Ready to send")}</h2>
        </div>
        <div className="ready-n">
          <b data-testid="preflight-deliverable">{formatNumber(a.deliverable)}</b>
          <span>{t("of {count} matched contacts will receive it", { count: formatNumber(a.matched) })}</span>
        </div>
      </div>
      {a.matched > 0 && (
        <>
          <Meter parts={parts} label={parts.map((p) => `${tText(p.label)} ${formatNumber(p.value)}`).join(", ")} />
          <div className="legend mt-3">
            {parts.filter((p) => p.value > 0).map((p) => <span key={p.key}><Swatch tincture={p.tincture} />{tText(p.label)} <b>{formatNumber(p.value)}</b></span>)}
          </div>
        </>
      )}
      <div className="checks">
        {GROUPS.map(([key, label]) => {
          const list = pre.checks.filter((c) => c.group === key);
          if (list.length === 0) return null;
          return (
            <section key={key} aria-label={tText(label)}>
              <h3>{tText(label)}</h3>
              <ul>
                {list.map((c) => (
                  <li key={c.id} data-level={c.level}>
                    <Mark status={c.level} />
                    <span><b>{tText(CHECK_TITLES.get(c.id) ?? c.id)}</b>{c.level !== "pass" && <span className="why" lang="en">{c.message}</span>}</span>
                  </li>
                ))}
              </ul>
            </section>
          );
        })}
      </div>
      <p className="ready-foot"><Link className="link" to={`/p/${project}/settings?tab=campaigns`}>{t("Campaign settings")}</Link></p>
    </section>
  );
}

function Letter({ sample }: { sample: NonNullable<Preflight["sample"]> }) {
  const [view, setView] = useState<"desktop" | "mobile" | "text">("desktop");
  return (
    <section className="section" aria-labelledby="letter-heading">
      <div className="section-head">
        <h2 id="letter-heading">{t("Preview")}</h2>
        <span className="meta">{t("as one matched contact sees it")}</span>
        <div className="actions">
          <Seg label={t("Preview size")} value={view} onChange={setView} options={[
            { value: "desktop", label: <><Monitor size={14} />{t("Desktop")}</> },
            { value: "mobile", label: <><Smartphone size={14} />{t("Mobile")}</> },
            { value: "text", label: t("Text") },
          ]} />
        </div>
      </div>
      <div className="letter">
        <p className="letter-subject"><span>{t("Subject")}</span><b>{sample.subject}</b></p>
        {view === "text" ? (
          <pre className="letter-text">{sample.text ?? t("There is no plain text version.")}</pre>
        ) : (
          <iframe title={t("Broadcast preview")} sandbox="" srcDoc={PREVIEW_CSP + (sample.html ?? `<pre>${(sample.text ?? "").replaceAll("&", "&amp;").replaceAll("<", "&lt;")}</pre>`)} className="mail-frame" style={{ width: view === "mobile" ? 390 : "100%", maxWidth: "100%" }} data-testid="broadcast-preview" />
        )}
      </div>
    </section>
  );
}

const SKIP_LABELS: Record<Insights["skipped"][number]["reason"], string> = {
  suppressed: "On the suppression list", unsubscribed: "Unsubscribed", frequency_cap: "Over the frequency cap", render_failed: "Missing template data",
};

export function InsightsPanel({ id }: { id: string }) {
  useLocale();
  const q = useBroadcastInsights(id, true);
  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  if (!q.data) return <Loading rows={3} />;
  const d = q.data;
  const top = Math.max(1, ...d.links.map((l) => l.unique_clicks));
  return (
    <>
      <Engagement data={d} />
      <div className="cols cols-2 section">
        <section className="card" aria-labelledby="links-heading" data-testid="insight-links">
          <div className="card-head"><h2 id="links-heading">{t("Most clicked links")}</h2></div>
          {d.links.length === 0 ? (
            <p className="text-sm text-fg-muted">{d.tracking_enabled ? t("Nobody has clicked a link yet.") : t("Open and click tracking is off for this project.")}</p>
          ) : (
            <ol className="ranks">
              {d.links.map((l) => (
                <li key={l.url}>
                  <span className="trunc" title={l.url}>{l.url.replace(/^https?:\/\//, "")}</span>
                  <b title={t("{count} clicks in total", { count: formatNumber(l.clicks) })}>{formatNumber(l.unique_clicks)}</b>
                  <i className="rank-bar t-purpure" aria-hidden="true"><i className="tinct" style={{ width: `${(l.unique_clicks / top) * 100}%` }} /></i>
                </li>
              ))}
            </ol>
          )}
        </section>
        <section className="card" aria-labelledby="skipped-heading" data-testid="insight-skipped">
          <div className="card-head"><h2 id="skipped-heading">{t("Left out")}</h2></div>
          {d.skipped.length === 0 ? <p className="text-sm text-fg-muted">{t("Nobody was left out.")}</p> : (
            <ul className="facts">
              {d.skipped.map((k) => <li key={k.reason}><span>{tText(SKIP_LABELS[k.reason])}</span><b>{formatNumber(k.count)}</b></li>)}
            </ul>
          )}
          {d.bot_events > 0 && <p className="mt-4 text-sm text-fg-subtle">{t("{count} automated opens and clicks are not counted.", { count: formatNumber(d.bot_events) })}</p>}
        </section>
      </div>
      {d.domains.length > 0 && (
        <section className="section" aria-labelledby="mailboxes-heading">
          <div className="section-head"><h2 id="mailboxes-heading">{t("Mailbox providers")}</h2></div>
          <div className="overflow-x-auto">
            <table className="table table-plain table-compact mailboxes" data-testid="insight-domains">
              <thead><tr>
                <th scope="col">{t("Domain")}</th><th scope="col" className="num">{t("Sent")}</th><th scope="col" className="num">{t("Delivered")}</th><th scope="col" className="num">{t("Opened")}</th><th scope="col" className="num">{t("Bounced")}</th><th scope="col" className="num">{t("Complained")}</th>
              </tr></thead>
              <tbody>
                {d.domains.map((m) => (
                  <tr key={m.domain}>
                    <td><span className="mono">{m.domain}</span></td>
                    <td className="num">{formatNumber(m.sent)}</td>
                    {[m.delivered, m.opened, m.bounced, m.complained].map((v, i) => <td className="num" key={i} title={formatNumber(v)}>{m.sent > 0 ? `${formatPercent(v / m.sent)}%` : "0%"}</td>)}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      )}
    </>
  );
}

/** Opens and clicks per bucket as paired hatched columns. */
function Engagement({ data }: { data: Insights }) {
  const [hover, setHover] = useState<number | null>(null);
  const pts = data.timeline;
  const max = niceMax(Math.max(1, ...pts.map((p) => Math.max(p.opened, p.clicked))));
  const label = (start: string) => data.bucket === "hour" ? formatHour(start) : new Date(start).toLocaleDateString(intlLocale(), { day: "numeric", month: "short" });
  if (!pts.some((p) => p.opened + p.clicked > 0)) return null;
  const at = hover === null ? undefined : pts[hover];
  const every = Math.max(1, Math.ceil(pts.length / 8));
  return (
    <section className="section card" aria-labelledby="engagement-heading" data-testid="insight-timeline">
      <div className="card-head">
        <h2 id="engagement-heading">{data.bucket === "hour" ? t("Engagement by hour") : t("Engagement by day")}</h2>
        <div className="legend ms-auto">
          <span><Swatch tincture="azure" />{t("Opened")} {at && <b>{formatNumber(at.opened)}</b>}</span>
          <span><Swatch tincture="purpure" />{t("Clicked")} {at && <b>{formatNumber(at.clicked)}</b>}</span>
          {at && <span>{label(at.start)}</span>}
        </div>
      </div>
      <div className="vol" style={{ height: 190 }}>
        <div className="y"><span>{formatNumber(max)}</span><span>{formatNumber(max / 2)}</span><span>0</span></div>
        <div className="plot" role="img" aria-label={t("{opened} opens and {clicked} clicks over time", { opened: formatNumber(pts.reduce((n, p) => n + p.opened, 0)), clicked: formatNumber(pts.reduce((n, p) => n + p.clicked, 0)) })}>
          <div className="g"><i /><i /><i /></div>
          <div className="pairs" onMouseLeave={() => setHover(null)}>
            {pts.map((p, i) => (
              <div key={p.start} onMouseEnter={() => setHover(i)} data-on={hover === i || undefined}>
                <i className="tinct t-azure" style={{ height: `${(p.opened / max) * 100}%` }} />
                <i className="tinct t-purpure" style={{ height: `${(p.clicked / max) * 100}%` }} />
              </div>
            ))}
          </div>
        </div>
      </div>
      <div className="vol"><div /><div className="xlab">{pts.map((p, i) => <span key={p.start}>{i % every === 0 ? label(p.start) : ""}</span>)}</div></div>
    </section>
  );
}

export function TestSendDialog({ id, open, onClose, defaultTo }: { id: string; open: boolean; onClose: () => void; defaultTo: string }) {
  useLocale();
  const send = useTestBroadcast();
  const [to, setTo] = useState(defaultTo);
  const [error, setError] = useState<string | null>(null);
  const list = to.split(/[\s,;]+/).filter(Boolean);
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    try {
      await send.mutateAsync({ id, to: list });
      toast.success(tn(list.length, "Test sent to {count} address"));
      onClose();
    } catch (err) {
      setError(errorText(err));
    }
  };
  return (
    <Dialog open={open} onOpenChange={(o) => { if (!o) onClose(); }}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="broadcast-test-dialog">
        <form className="grid gap-5" onSubmit={(e) => void submit(e)}>
          <DialogHeader>
            <DialogTitle className="text-lg font-semibold">{t("Send a test copy")}</DialogTitle>
            <DialogDescription>{t("The subject starts with [Test]. Results and consent stay untouched.")}</DialogDescription>
          </DialogHeader>
          <div className="field">
            <Label htmlFor="broadcast-test-to">{t("Send to")}</Label>
            <Input id="broadcast-test-to" value={to} onChange={(e) => setTo(e.target.value)} placeholder="you@example.com" data-testid="broadcast-test-to" />
            <p className="field-help">{t("Up to 5 addresses, separated by commas.")}</p>
          </div>
          {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
          <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
            <Button type="button" variant="secondary" onClick={onClose}>{t("Cancel")}</Button>
            <Button type="submit" disabled={list.length === 0 || list.length > 5 || send.isPending} data-testid="broadcast-test-send"><Send />{t("Send test")}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
