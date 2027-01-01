import { RotateCw } from "lucide-react";
import { useMemo, useState } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { toast } from "sonner";

import { ApiError, type Schemas } from "@/api/client";
import { useQueryClient } from "@tanstack/react-query";

import { emailAttachmentQuery, useCancelEmail, useEmail, useEmails, useResendEmail } from "@/api/queries/emails";
import { useEvents, useLiveDetail } from "@/api/queries/events";
import { CopyButton } from "@/components/brand/copy-button";
import { Journey, Notice, type JourneyStep } from "@/components/brand/devices";
import { Mark, Pennant } from "@/components/brand/marks";
import { CurlButton, ErrorState, LiveIndicator, Loading, PageHead, Seg, Tabs } from "@/components/common";
import { Timeline } from "@/components/timeline";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { formatUsd, formatUsdRate, loadCostPreferences } from "@/lib/cost";
import { addressOf, formatBytes, formatDateTime, formatRelative, formatRetention, formatTime } from "@/lib/format";
import { smtpFailureReason, type FailureReason } from "@/lib/email-reason";
import { estimatedEmailCost } from "@/lib/message-overview";
import { t, tn, tText, useLocale } from "@/lib/i18n";
import { useDetailKeys } from "@/lib/keyboard";
import { useFirstTime } from "@/lib/motion";
import { modeSuffix, useMode } from "@/lib/mode";
import { useProject } from "@/lib/project";
import { statusOf, type Tincture } from "@/lib/status";

type Email = Schemas["Email"];
type Ev = Schemas["Event"];

const done = (key: string, label: string, status: string, meta?: string): JourneyStep => ({ key, label, status, state: "done", ...(meta ? { meta } : {}) });
const pend = (key: string, label: string): JourneyStep => ({ key, label, status: "pending", state: "pending" });
const end = (key: string, label: string, status: string, tincture: Tincture, meta?: string): JourneyStep => ({ key, label, status, state: "terminal", tincture, ...(meta ? { meta } : {}) });

/** The journey of one email, from its status and events (ui.md section 3.4). */
export function emailJourney(e: Email, events: Ev[]): JourneyStep[] {
  const at = (evType: Ev["type"]) => events.find((x) => x.type === evType);
  const time = (evType: Ev["type"]) => {
    const x = at(evType);
    return x ? formatTime(x.created_at) : undefined;
  };
  const accepted = e.status === "scheduled" ? done("acc", t("Scheduled"), "scheduled", e.scheduled_at ? t("for {when}", { when: formatDateTime(e.scheduled_at) }) : undefined) : done("acc", t("Accepted"), "ok", time("email.queued"));
  const checked = at("email.suppression_checked") ? done("chk", t("Not suppressed"), "ok", t("checked")) : pend("chk", t("Not suppressed"));
  const provider = e.provider ? t("via {provider}", { provider: e.provider.toUpperCase() }) : undefined;
  const attempts = e.attempts ?? events.filter((x) => x.type === "email.attempted").length;
  const attemptMeta = attempts > 0 ? tn(attempts, "{count} attempt") : undefined;
  const sending = attempts > 0 || at("email.attempted") ? done("snd", t("Sending"), "sending", attemptMeta) : pend("snd", t("Sending"));
  const sent = at("email.sent") ? done("sent", t("Sent"), "sent", [time("email.sent"), provider].filter(Boolean).join(" ")) : pend("sent", t("Sent"));
  switch (e.status) {
    case "suppressed":
      return [accepted, end("sup", t("Suppressed"), "suppressed", "argent", t("not sent")), pend("sent", t("Sent")), pend("del", t("Delivered"))];
    case "canceled":
      return [accepted, end("can", t("Canceled"), "canceled", "argent"), pend("sent", t("Sent")), pend("del", t("Delivered"))];
    case "test":
      return [accepted, end("tst", t("Test mode"), "test", "azure", t("never handed to a provider")), pend("sent", t("Sent")), pend("del", t("Delivered"))];
    case "failed":
      return [accepted, checked, sending, end("fail", t("Failed"), "failed", "gules", time("email.failed")), pend("del", t("Delivered"))];
    case "delayed":
      return [accepted, checked, sending, sent, end("dly", t("Delayed"), "delayed", "or", t("retrying")), pend("del", t("Delivered"))];
    case "delivered":
      return [accepted, checked, sending, sent, end("del", t("Delivered"), "delivered", "vert", time("email.delivered"))];
    case "bounced":
      return [accepted, checked, sending, sent, end("bnc", t("Bounced"), "bounced", "gules", e.bounce ? `${e.bounce.smtp_code}, ${e.bounce.type}` : time("email.bounced"))];
    case "complained":
      return [accepted, checked, sending, sent, done("del", t("Delivered"), "delivered", time("email.delivered")), end("cmp", t("Complained"), "complained", "purpure", time("email.complained"))];
    default:
      return [accepted, checked, sending, sent, pend("del", t("Delivered"))];
  }
}

function Diagnosis({ e, events, project }: { e: Email; events: Ev[]; project: string }) {
  useLocale();
  const to = e.to[0] ?? t("the recipient");
  const hostRaw = to.split("@")[1];
  const host = hostRaw ?? t("The receiving server");
  const last = (evType: Ev["type"]) => events.filter((x) => x.type === evType).at(-1);
  // Removal stays on the Suppressions screen, where the complaint warning
  // lives; the notice only carries the reader to the matching row.
  const viewSuppression = (q: string) => (
    <Link className="link" data-testid="view-suppression" to={`/p/${project}/suppressions?q=${encodeURIComponent(q)}`}>
      {t("View suppression")}
    </Link>
  );
  if (e.status === "bounced" && e.bounce) {
    const hard = e.bounce.type === "hard";
    return (
      <Notice tincture="gules" status="bounced" title={e.bounce.smtp_code.includes("5.1.1") ? t("The mailbox does not exist") : hard ? t("The receiving server refused it for good") : t("The receiving server could not take it")}>
        {hard ? t("{host} rejected {to} for good ({code}).", { host, to, code: e.bounce.smtp_code }) : t("{host} rejected {to} for now ({code}).", { host, to, code: e.bounce.smtp_code })}{" "}
        {e.bounce.suppressed ? (
          <>
            {t("herald suppressed the address, so later sends to it are skipped and your bounce rate stays clean.")} {viewSuppression(to)}
          </>
        ) : (
          t("herald will not retry a hard bounce.")
        )}
      </Notice>
    );
  }
  if (e.status === "complained") {
    return (
      <Notice tincture="purpure" status="complained" title={t("{to} marked this as spam", { to })}>
        {t("herald suppressed the address, so they will not hear from you again. Complaint rates above 0.1% put your sending at risk.")} {viewSuppression(to)}
      </Notice>
    );
  }
  if (e.status === "failed") {
    const ev = last("email.failed");
    const reason = smtpFailureReason(ev?.response) ?? smtpFailureReason(ev?.detail);
    const titles: Record<FailureReason, string> = {
      mailbox_missing: t("The mailbox does not exist"),
      policy: t("The provider refused it for policy or account reasons"),
      format: t("The receiving server rejected the message format"),
      temporary: t("The receiving server could not take it right now"),
      rejected: t("The provider refused to send it"),
    };
    return (
      <Notice tincture="gules" status="failed" title={reason ? titles[reason] : t("The provider refused to send it")}>
        {ev?.detail ?? t("The provider rejected the message.")} {ev?.response && <span className="mono">{ev.response}</span>}
      </Notice>
    );
  }
  if (e.status === "delayed") {
    const ev = last("email.delayed");
    return (
      <Notice tincture="or" status="delayed" title={t("Delivery is delayed")}>
        {ev?.detail ?? t("{host} asked to try again later.", { host })} {t("herald keeps retrying; nothing to do yet.")}
      </Notice>
    );
  }
  if (e.status === "suppressed") {
    // The blocking rule may be the address or its domain; the domain query
    // matches both kinds of row.
    return (
      <Notice tincture="argent" status="suppressed" title={t("herald did not send this")}>
        {t("{to} is on the suppression list, so herald stopped before the provider. Sending to it again would hurt your reputation.", { to })}{" "}
        {hostRaw !== undefined && viewSuppression(hostRaw)}
      </Notice>
    );
  }
  if (e.status === "test") {
    return (
      <Notice tincture="azure" status="test" title={t("herald did not send this")}>
        {t("This email was accepted with a test-mode key. herald recorded it here in the sandbox and never handed it to a provider.")}
      </Notice>
    );
  }
  return null;
}

/** The raw provider/SMTP exchanges for one email, in order, with copyable responses. */
function DeliveryConversation({ events }: { events: Ev[] }) {
  useLocale();
  const types = new Set(["email.attempted", "email.sent", "email.delayed", "email.failed", "email.bounced"]);
  const rows = events.filter((ev) => types.has(ev.type) && (ev.response || ev.detail));
  if (rows.length === 0) return null;
  return (
    <section className="card card-sunken mt-6" aria-label={t("Provider conversation")} data-testid="delivery-conversation">
      <div className="card-head"><h2>{t("Provider conversation")}</h2></div>
      <ol className="grid gap-3">
        {rows.map((ev) => (
          <li key={ev.id} className="grid gap-1">
            <div className="flex flex-wrap items-baseline gap-2">
              <span className="font-mono text-xs">{ev.type}</span>
              <span className="subtle text-xs tabular">{formatDateTime(ev.created_at)}</span>
              {ev.response && (
                <span className="ml-auto">
                  <CopyButton value={ev.response} label={t("Copy provider response")} />
                </span>
              )}
            </div>
            {ev.detail && <div className="text-sm">{ev.detail}</div>}
            {ev.response && <pre className="code whitespace-pre-wrap break-words">{ev.response}</pre>}
          </li>
        ))}
      </ol>
    </section>
  );
}

export function Preview({ e }: { e: Email }) {
  useLocale();
  const [part, setPart] = useState<"html" | "text">(e.html ? "html" : "text");
  const [width, setWidth] = useState<"desktop" | "mobile">("desktop");
  const [remote, setRemote] = useState(false);
  if (e.body_present === false) {
    const days = e.body_retention_days;
    return (
      <p className="subtle py-6" data-testid="body-expired-notice">
        {days != null && days > 0 ? tn(days, "Content removed after {count} day by the retention policy. Metadata and events are kept.") : t("Content removed by the retention policy. Metadata and events are kept.")}
      </p>
    );
  }
  // No scripts and no same origin either way; remote images stay off until
  // the reader asks, so simply opening the preview never phones home.
  const csp = `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; img-src ${remote ? "https: " : ""}data:">`;
  return (
    <div>
      <div className="row mb-3 flex-wrap">
        <Seg label={t("Width")} value={width} onChange={setWidth} options={[{ value: "desktop", label: t("Desktop") }, { value: "mobile", label: t("Mobile") }]} />
        <Seg label={t("Part")} value={part} onChange={setPart} options={[{ value: "html", label: t("HTML") }, { value: "text", label: t("Plain text") }]} />
        <Button variant="secondary" size="sm" onClick={() => setRemote((v) => !v)} aria-pressed={remote} data-testid="remote-images-toggle">
          {remote ? t("Remote images on") : t("Load remote images")}
        </Button>
        <span className="ml-auto text-xs text-fg-subtle">{t("Sandboxed. Scripts blocked; remote images {state}.", { state: remote ? t("loaded") : t("off") })}</span>
      </div>
      {part === "html" && e.html ? (
        <iframe title={t("Email preview")} sandbox="" srcDoc={csp + e.html} className="mail-frame" style={{ width: width === "mobile" ? 390 : "100%" }} data-testid="preview" />
      ) : (
        <pre className="code whitespace-pre-wrap">{e.text ?? t("This email has no plain-text part.")}</pre>
      )}
    </div>
  );
}

/** Stored outbound attachments with per-file download (mirrors inbound). */
function AttachmentDownloads({ e }: { e: Email }) {
  useLocale();
  const qc = useQueryClient();
  const project = useProject();
  const [busy, setBusy] = useState<number | null>(null);
  const atts = e.attachments ?? [];
  if (atts.length === 0) return <span className="tabular">{t("None")}</span>;
  const download = async (index: number, filename: string) => {
    setBusy(index);
    try {
      const bytes = await qc.fetchQuery(emailAttachmentQuery(project, e.id, index));
      const url = URL.createObjectURL(new Blob([bytes]));
      const a = Object.assign(document.createElement("a"), { href: url, download: filename });
      a.click();
      URL.revokeObjectURL(url);
    } catch (err) {
      toast.error(t("Download failed"), { description: err instanceof ApiError ? err.message : t("The request failed.") });
    } finally {
      setBusy(null);
    }
  };
  return (
    <span className="flex flex-col gap-1">
      {atts.map((a) => (
        <span key={a.index} className="flex items-center gap-2">
          <span className="trunc">{a.filename}</span>
          <Button variant="secondary" size="sm" disabled={busy !== null} onClick={() => void download(a.index, a.filename)} data-testid={`attachment-download-${a.index}`}>
            {busy === a.index ? t("Downloading") : t("Download")}
          </Button>
        </span>
      ))}
    </span>
  );
}

function SendAgain({ e }: { e: Email }) {
  useLocale();
  const mode = useMode();
  const suffix = modeSuffix(mode);
  const [open, setOpen] = useState(false);
  const send = useResendEmail();
  const navigate = useNavigate();
  const project = useProject();
  const go = async () => {
    try {
      const res = await send.mutateAsync(e.id);
      setOpen(false);
      toast.success(t("Sent again"), { description: res.id });
      void navigate(`/p/${project}/emails/${res.id}${suffix}`);
    } catch (err) {
      toast.error(t("Not sent"), { description: err instanceof ApiError ? err.message : t("The request failed.") });
    }
  };
  // A swept email has no stored bodies left to copy, and a send with neither
  // html nor text is rejected, so the action is disabled rather than failing.
  const swept = e.body_present === false || (!e.html && !e.text);
  return (
    <>
      <Button variant="secondary" onClick={() => setOpen(true)} disabled={swept} data-testid="send-again" title={swept ? t("Body removed by the retention policy; nothing to resend") : t("Creates a new email with the same content")}>
        <RotateCw />
        {t("Send again")}
      </Button>
      {swept && <span className="text-xs text-fg-subtle" data-testid="send-again-swept-note">{t("Body removed by retention; nothing to resend.")}</span>}
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md">
          <DialogHeader>
            <DialogTitle className="text-lg font-semibold">{t("Send this email again?")}</DialogTitle>
            <DialogDescription>
              {t("herald creates a new email to {to} with the same content. Suppressed addresses are still skipped.", { to: e.to.join(", ") })}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
            <Button variant="secondary" onClick={() => setOpen(false)}>{t("Cancel")}</Button>
            <Button onClick={() => void go()} disabled={send.isPending}>{send.isPending ? t("Sending") : t("Send again")}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}

function CancelSend({ e }: { e: Email }) {
  useLocale();
  const [open, setOpen] = useState(false);
  const cancel = useCancelEmail();
  const go = async () => {
    try {
      await cancel.mutateAsync(e.id);
      setOpen(false);
      toast.success(t("Scheduled email canceled"), { description: e.id });
    } catch (err) {
      toast.error(t("Not canceled"), { description: err instanceof ApiError ? err.message : t("The request failed.") });
    }
  };
  return (
    <>
      <Button variant="secondary" onClick={() => setOpen(true)} data-testid="cancel-send">
        {t("Cancel send")}
      </Button>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="cancel-send-dialog">
          <DialogHeader>
            <DialogTitle className="text-lg font-semibold">{t("Cancel this scheduled email?")}</DialogTitle>
            <DialogDescription>
              {e.scheduled_at ? t("herald will not send it at {when}. The email and its timeline stay in the log as canceled.", { when: formatDateTime(e.scheduled_at) }) : t("herald will not send it. The email and its timeline stay in the log as canceled.")}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
            <Button variant="secondary" onClick={() => setOpen(false)}>{t("Keep it scheduled")}</Button>
            <Button variant="danger" onClick={() => void go()} disabled={cancel.isPending} data-testid="cancel-send-confirm">{cancel.isPending ? t("Canceling") : t("Cancel email")}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}

const KIND_LABEL: Record<Schemas["EmailRecipient"]["kind"], string> = { to: "To", cc: "Cc", bcc: "Bcc" };

function Recipients({ e }: { e: Email }) {
  useLocale();
  const rows = e.recipients ?? [];
  if (rows.length === 0) {
    return <p className="subtle py-6" data-testid="recipients-empty">{t("herald held no recipients for this email. The timeline says why.")}</p>;
  }
  return (
    <table className="table table-plain recipients" aria-label={t("Recipients")} data-testid="recipients-table">
      <colgroup><col /><col style={{ width: 90 }} className="hide-sm" /><col style={{ width: 144 }} /></colgroup>
      <thead><tr><th scope="col">{t("Address")}</th><th scope="col" className="hide-sm">{t("Kind")}</th><th scope="col">{t("Status")}</th></tr></thead>
      <tbody>
        {rows.map((r) => {
          const s = statusOf(r.status);
          return (
            <tr key={`${r.kind}:${r.address}`}>
              <td className="mono" title={r.address}>{r.address}</td>
              <td className="subtle hide-sm">{tText(KIND_LABEL[r.kind])}</td>
              <td><span className={`pill t-${s.tincture}`}><Mark status={r.status} label="" />{s.label}</span></td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}

export default function EmailDetail() {
  useLocale();
  const { id = "" } = useParams();
  const project = useProject();
  const mode = useMode();
  const suffix = modeSuffix(mode);
  const navigate = useNavigate();
  const email = useEmail(id);
  const events = useEvents(id);
  const streamState = useLiveDetail(id, "email");
  const listQ = useEmails({});
  const neighborIds = useMemo(() => listQ.data?.pages.flatMap((p) => p.data.map((x) => x.id)) ?? [], [listQ.data]);
  // [/] walks the unfiltered newest-first list, fetching pages past the
  // loaded window until this email (or its neighbour) is found.
  useDetailKeys({
    id,
    ids: neighborIds,
    hasNextPage: listQ.hasNextPage ?? false,
    fetchNextPage: async () => {
      const res = await listQ.fetchNextPage();
      const pages = res.data?.pages ?? [];
      return { ids: pages.flatMap((p) => p.data.map((x) => x.id)), hasNextPage: pages.at(-1)?.next_cursor != null };
    },
    onBack: () => void navigate(`/p/${project}/emails?${mode === "test" ? "mode=test&" : ""}sel=${id}`),
    navigateTo: (next) => void navigate(`/p/${project}/emails/${next}${suffix}`),
  });
  const play = useFirstTime(`journey-${id}`);
  const [tab, setTab] = useState<"timeline" | "preview" | "headers" | "recipients" | "json">("timeline");
  const [allFields, setAllFields] = useState(false);
  if (email.isError) return <ErrorState error={email.error} retry={() => void email.refetch()} />;
  if (!email.data) return <Loading rows={4} />;
  const e = email.data;
  const evs = events.data?.data ?? [];
  const s = statusOf(e.status);
  const cost = estimatedEmailCost(e.provider, loadCostPreferences().rates);
  return (
    <>
      <PageHead
        eyebrow={
          <>
            <span className={`pill t-${s.tincture}`}><Mark status={e.status} label="" />{s.label}</span>
            <span className="subtle text-sm">{e.last_event_at ? formatRelative(e.last_event_at) : formatRelative(e.created_at)}</span>
            <LiveIndicator state={streamState} testId="email-live" />
          </>
        }
        title={e.subject}
        sub={
          <div className="head-meta">
            <span>{t("To")} <b>{e.to.join(", ")}</b></span>
            <span className="hide-sm">{t("From")} <b>{addressOf(e.from)}</b></span>
          </div>
        }
        actions={
          <>
            <CurlButton path={`/v1/emails/${e.id}`} />
            {e.status === "scheduled" && <CancelSend e={e} />}
            <SendAgain e={e} />
          </>
        }
      />
      {events.data && <Journey steps={emailJourney(e, evs)} play={play} />}
      <div className="mb-10"><Diagnosis e={e} events={evs} project={project} /></div>
      <div className="grid-2">
        <div className="min-w-0">
          <Tabs
            label={t("Email sections")}
            idPrefix="email-sections"
            value={tab}
            onChange={setTab}
            tabs={[
              { value: "timeline", label: t("Timeline"), count: evs.length },
              { value: "preview", label: t("Preview") },
              { value: "headers", label: t("Headers") },
              { value: "recipients", label: t("Recipients"), count: (e.recipients ?? []).length },
              { value: "json", label: t("API object") },
            ]}
          />
          <div role="tabpanel" id={`email-sections-panel-${tab}`} aria-labelledby={`email-sections-${tab}`}>
            {tab === "timeline" && (events.isError ? <ErrorState error={events.error} retry={() => void events.refetch()} /> : events.data ? (<><Timeline events={evs} /><DeliveryConversation events={evs} /></>) : <Loading />)}
            {tab === "preview" && <Preview e={e} />}
            {tab === "headers" && (
              <pre className="code">
                {(e.headers ?? []).map((h) => (
                  <span key={h.name + h.value} className="block">
                    <span className="k">{h.name}:</span> {h.value}
                  </span>
                ))}
              </pre>
            )}
            {tab === "recipients" && <Recipients e={e} />}
            {tab === "json" && <pre className="code">{JSON.stringify({ ...e, html: e.html ? `${e.html.slice(0, 80)}...` : null }, null, 2)}</pre>}
          </div>
        </div>
        <aside className="card card-sunken" aria-label={t("Details")}>
          <div className="card-head"><h2>{t("Details")}</h2></div>
          <dl className="dl">
            <dt>{t("ID")}</dt>
            <dd><span className="mono trunc">{e.id}</span><CopyButton value={e.id} label={t("Copy id")} /></dd>
            {e.message_id && (<><dt>{t("Message-ID")}</dt><dd><span className="mono trunc">{e.message_id}</span><CopyButton value={e.message_id} label={t("Copy message id")} /></dd></>)}
            <dt>{t("Created")}</dt>
            <dd className="tabular">{formatDateTime(e.created_at)}</dd>
            <dt>{t("Body retention")}</dt>
            <dd className="tabular">{formatRetention(e.body_retention_days, e.body_present)}</dd>
            {e.sent_at && (<><dt>{t("Sent")}</dt><dd className="tabular">{formatDateTime(e.sent_at)}</dd></>)}
            {e.provider && (<><dt>{t("Provider")}</dt><dd>{e.provider.toUpperCase()}</dd></>)}
            {cost && (
              <>
                <dt>{t("Estimated cost")}</dt>
                <dd className="tabular" title={t("Estimated at {rate} per 1,000 emails", { rate: formatUsdRate(cost.ratePerThousandUsd) })}>
                  {formatUsd(cost.perMessageUsd)}
                </dd>
              </>
            )}
            {e.api_key_id && (<><dt>{t("API key")}</dt><dd>{e.api_key_name ? <span className="trunc">{e.api_key_name}</span> : <span className="mono trunc">{e.api_key_id}</span>}<CopyButton value={e.api_key_id} label={t("Copy API key id")} /></dd></>)}
            {e.provider_message_id && (<><dt>{t("Provider id")}</dt><dd><span className="mono trunc">{e.provider_message_id}</span><CopyButton value={e.provider_message_id} label={t("Copy provider id")} /></dd></>)}
            {e.last_error && (<><dt>{t("Last error")}</dt><dd><span className="block trunc" title={e.last_error}>{e.last_error}</span></dd></>)}
            {e.reply_to && (<><dt>{t("Reply to")}</dt><dd className="trunc">{e.reply_to}</dd></>)}
            {Object.keys(e.tags).length > 0 && (
              <>
                <dt>{t("Tags")}</dt>
                <dd>{Object.entries(e.tags).map(([k, v]) => <Pennant key={k} k={k} v={v} />)}</dd>
              </>
            )}
            {allFields && (
              <>
                <dt>{t("Updated")}</dt>
                <dd className="tabular">{e.updated_at ? formatDateTime(e.updated_at) : "-"}</dd>
                <dt>{t("Next attempt")}</dt>
                <dd className="tabular">{e.next_attempt_at ? formatDateTime(e.next_attempt_at) : "-"}</dd>
                <dt>{t("Attempts")}</dt>
                <dd className="tabular">{e.attempts ?? 0}</dd>
                <dt>{t("Size")}</dt>
                <dd className="tabular">{e.size_bytes != null ? formatBytes(e.size_bytes) : "-"}</dd>
                <dt>{t("Idempotency key")}</dt>
                <dd>
                  {e.idempotency_key ? (
                    <><span className="mono trunc">{e.idempotency_key}</span><CopyButton value={e.idempotency_key} label={t("Copy idempotency key")} /></>
                  ) : (
                    <span className="subtle">{t("None")}</span>
                  )}
                </dd>
                {e.template_id && (
                  <>
                    <dt>{t("Template")}</dt>
                    <dd><span className="mono trunc">{e.template_id}{e.template_version != null ? ` v${e.template_version}` : ""}</span></dd>
                  </>
                )}
                <dt>{t("Attachments")}</dt>
                <dd className="tabular">
                  <AttachmentDownloads e={e} />
                </dd>
                {e.bounce && (
                  <>
                    <dt>{t("Bounce")}</dt>
                    <dd>
                      <span className="block trunc">{e.bounce.type}{e.bounce.smtp_code ? ` · ${e.bounce.smtp_code}` : ""}{e.bounce.suppressed ? t(" · suppressed") : ""}</span>
                      {e.bounce.diagnostic && <span className="subtle block trunc">{e.bounce.diagnostic}</span>}
                    </dd>
                  </>
                )}
              </>
            )}
          </dl>
          <Button variant="secondary" size="sm" className="mt-4" onClick={() => setAllFields((v) => !v)} aria-expanded={allFields} data-testid="all-fields-toggle">
            {allFields ? t("Show fewer fields") : t("All fields")}
          </Button>
        </aside>
      </div>
    </>
  );
}
