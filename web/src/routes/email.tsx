import { RotateCw } from "lucide-react";
import { useMemo, useState } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { toast } from "sonner";

import { ApiError, type Schemas } from "@/api/client";
import { useQueryClient } from "@tanstack/react-query";

import { emailAttachmentQuery, useCancelEmail, useEmail, useEmails, useEvents, useLiveDetail, useSendEmail } from "@/api/queries";
import { CopyButton } from "@/components/brand/copy-button";
import { Journey, Notice, type JourneyStep } from "@/components/brand/devices";
import { Mark, Pennant } from "@/components/brand/marks";
import { CurlButton, ErrorState, LiveIndicator, Loading, PageHead, Seg, Tabs } from "@/components/common";
import { Timeline } from "@/components/timeline";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { addressOf, formatBytes, formatDateTime, formatRelative, formatRetention, formatTime } from "@/lib/format";
import { useDetailKeys } from "@/lib/keyboard";
import { useFirstTime } from "@/lib/motion";
import { useProject } from "@/lib/project";
import { statusOf, type Tincture } from "@/lib/status";

type Email = Schemas["Email"];
type Ev = Schemas["Event"];

const done = (key: string, label: string, status: string, meta?: string): JourneyStep => ({ key, label, status, state: "done", ...(meta ? { meta } : {}) });
const pend = (key: string, label: string): JourneyStep => ({ key, label, status: "pending", state: "pending" });
const end = (key: string, label: string, status: string, tincture: Tincture, meta?: string): JourneyStep => ({ key, label, status, state: "terminal", tincture, ...(meta ? { meta } : {}) });

/** The journey of one email, from its status and events (ui.md section 3.4). */
export function emailJourney(e: Email, events: Ev[]): JourneyStep[] {
  const at = (t: Ev["type"]) => events.find((x) => x.type === t);
  const time = (t: Ev["type"]) => {
    const x = at(t);
    return x ? formatTime(x.created_at) : undefined;
  };
  const accepted = e.status === "scheduled" ? done("acc", "Scheduled", "scheduled", e.scheduled_at ? `for ${formatDateTime(e.scheduled_at)}` : undefined) : done("acc", "Accepted", "ok", time("email.queued"));
  const checked = at("email.suppression_checked") ? done("chk", "Not suppressed", "ok", "checked") : pend("chk", "Not suppressed");
  const provider = e.provider ? `via ${e.provider.toUpperCase()}` : undefined;
  const attempts = e.attempts ?? events.filter((x) => x.type === "email.attempted").length;
  const attemptMeta = attempts === 1 ? "attempt 1" : attempts > 1 ? `${attempts} attempts` : undefined;
  const sending = attempts > 0 || at("email.attempted") ? done("snd", "Sending", "sending", attemptMeta) : pend("snd", "Sending");
  const sent = at("email.sent") ? done("sent", "Sent", "sent", [time("email.sent"), provider].filter(Boolean).join(" ")) : pend("sent", "Sent");
  switch (e.status) {
    case "suppressed":
      return [accepted, end("sup", "Suppressed", "suppressed", "argent", "not sent"), pend("sent", "Sent"), pend("del", "Delivered")];
    case "canceled":
      return [accepted, end("can", "Canceled", "canceled", "argent"), pend("sent", "Sent"), pend("del", "Delivered")];
    case "test":
      return [accepted, end("tst", "Test mode", "test", "azure", "never handed to a provider"), pend("sent", "Sent"), pend("del", "Delivered")];
    case "failed":
      return [accepted, checked, sending, end("fail", "Failed", "failed", "gules", time("email.failed")), pend("del", "Delivered")];
    case "delayed":
      return [accepted, checked, sending, sent, end("dly", "Delayed", "delayed", "or", "retrying"), pend("del", "Delivered")];
    case "delivered":
      return [accepted, checked, sending, sent, end("del", "Delivered", "delivered", "vert", time("email.delivered"))];
    case "bounced":
      return [accepted, checked, sending, sent, end("bnc", "Bounced", "bounced", "gules", e.bounce ? `${e.bounce.smtp_code}, ${e.bounce.type}` : time("email.bounced"))];
    case "complained":
      return [accepted, checked, sending, sent, done("del", "Delivered", "delivered", time("email.delivered")), end("cmp", "Complained", "complained", "purpure", time("email.complained"))];
    default:
      return [accepted, checked, sending, sent, pend("del", "Delivered")];
  }
}

function Diagnosis({ e, events, project }: { e: Email; events: Ev[]; project: string }) {
  const to = e.to[0] ?? "the recipient";
  const host = to.split("@")[1] ?? "The receiving server";
  const last = (t: Ev["type"]) => events.filter((x) => x.type === t).at(-1);
  // Removal stays on the Suppressions screen, where the complaint warning
  // lives; the notice only carries the reader to the matching row.
  const viewSuppression = (q: string) => (
    <Link className="link" data-testid="view-suppression" to={`/p/${project}/suppressions?q=${encodeURIComponent(q)}`}>
      View suppression
    </Link>
  );
  if (e.status === "bounced" && e.bounce) {
    const hard = e.bounce.type === "hard";
    return (
      <Notice tincture="gules" status="bounced" title={e.bounce.smtp_code.includes("5.1.1") ? "The mailbox does not exist" : hard ? "The receiving server refused it for good" : "The receiving server could not take it"}>
        {host} rejected {to} {hard ? "for good" : "for now"} ({e.bounce.smtp_code}).{" "}
        {e.bounce.suppressed ? (
          <>
            herald suppressed the address, so later sends to it are skipped and your bounce rate stays clean. {viewSuppression(to)}
          </>
        ) : (
          "herald will not retry a hard bounce."
        )}
      </Notice>
    );
  }
  if (e.status === "complained") {
    return (
      <Notice tincture="purpure" status="complained" title={`${to} marked this as spam`}>
        herald suppressed the address, so they will not hear from you again. Complaint rates above 0.1% put your sending at risk. {viewSuppression(to)}
      </Notice>
    );
  }
  if (e.status === "failed") {
    const ev = last("email.failed");
    return (
      <Notice tincture="gules" status="failed" title="The provider refused to send it">
        {ev?.detail ?? "The provider rejected the message."} {ev?.response && <span className="mono">{ev.response}</span>}
      </Notice>
    );
  }
  if (e.status === "delayed") {
    const ev = last("email.delayed");
    return (
      <Notice tincture="or" status="delayed" title="Delivery is delayed">
        {ev?.detail ?? `${host} asked to try again later.`} herald keeps retrying; nothing to do yet.
      </Notice>
    );
  }
  if (e.status === "suppressed") {
    // The blocking rule may be the address or its domain; the domain query
    // matches both kinds of row.
    return (
      <Notice tincture="argent" status="suppressed" title="herald did not send this">
        {to} is on the suppression list, so herald stopped before the provider. Sending to it again would hurt your reputation.{" "}
        {host !== "The receiving server" && viewSuppression(host)}
      </Notice>
    );
  }
  if (e.status === "test") {
    return (
      <Notice tincture="azure" status="test" title="herald did not send this">
        This email was accepted with a test-mode key. herald recorded it here in the sandbox and never handed it to a provider.
      </Notice>
    );
  }
  return null;
}

export function Preview({ e }: { e: Email }) {
  const [part, setPart] = useState<"html" | "text">(e.html ? "html" : "text");
  const [width, setWidth] = useState<"desktop" | "mobile">("desktop");
  const [remote, setRemote] = useState(false);
  if (e.body_present === false) {
    const days = e.body_retention_days;
    return (
      <p className="subtle py-6" data-testid="body-expired-notice">
        Content removed{days != null && days > 0 ? ` after ${days} ${days === 1 ? "day" : "days"}` : ""} by the retention policy. Metadata and events are kept.
      </p>
    );
  }
  // No scripts and no same origin either way; remote images stay off until
  // the reader asks, so simply opening the preview never phones home.
  const csp = `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; img-src ${remote ? "https: " : ""}data:">`;
  return (
    <div>
      <div className="row mb-3 flex-wrap">
        <Seg label="Width" value={width} onChange={setWidth} options={[{ value: "desktop", label: "Desktop" }, { value: "mobile", label: "Mobile" }]} />
        <Seg label="Part" value={part} onChange={setPart} options={[{ value: "html", label: "HTML" }, { value: "text", label: "Plain text" }]} />
        <Button variant="secondary" size="sm" onClick={() => setRemote((v) => !v)} aria-pressed={remote} data-testid="remote-images-toggle">
          {remote ? "Remote images on" : "Load remote images"}
        </Button>
        <span className="ml-auto text-xs text-fg-subtle">Sandboxed. Scripts blocked; remote images {remote ? "loaded" : "off"}.</span>
      </div>
      {part === "html" && e.html ? (
        <iframe title="Email preview" sandbox="" srcDoc={csp + e.html} className="mail-frame" style={{ width: width === "mobile" ? 390 : "100%" }} data-testid="preview" />
      ) : (
        <pre className="code whitespace-pre-wrap">{e.text ?? "This email has no plain-text part."}</pre>
      )}
    </div>
  );
}

/** Stored outbound attachments with per-file download (mirrors inbound). */
function AttachmentDownloads({ e }: { e: Email }) {
  const qc = useQueryClient();
  const project = useProject();
  const [busy, setBusy] = useState<number | null>(null);
  const atts = e.attachments ?? [];
  if (atts.length === 0) return <span className="tabular">None</span>;
  const download = async (index: number, filename: string) => {
    setBusy(index);
    try {
      const bytes = await qc.fetchQuery(emailAttachmentQuery(project, e.id, index));
      const url = URL.createObjectURL(new Blob([bytes]));
      const a = Object.assign(document.createElement("a"), { href: url, download: filename });
      a.click();
      URL.revokeObjectURL(url);
    } catch (err) {
      toast.error("Download failed", { description: err instanceof ApiError ? err.message : "The request failed." });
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
            {busy === a.index ? "Downloading" : "Download"}
          </Button>
        </span>
      ))}
    </span>
  );
}

function SendAgain({ e }: { e: Email }) {
  const [open, setOpen] = useState(false);
  const send = useSendEmail();
  const navigate = useNavigate();
  const project = useProject();
  const go = async () => {
    try {
      const res = await send.mutateAsync({
        from: e.from,
        to: e.to,
        subject: e.subject,
        ...(e.html ? { html: e.html } : {}),
        ...(e.text ? { text: e.text } : {}),
        tags: e.tags,
      });
      setOpen(false);
      toast.success("Sent again", { description: res.id });
      void navigate(`/p/${project}/emails/${res.id}`);
    } catch (err) {
      toast.error("Not sent", { description: err instanceof ApiError ? err.message : "The request failed." });
    }
  };
  // A swept email has no stored bodies left to copy, and a send with neither
  // html nor text is rejected, so the action is disabled rather than failing.
  const swept = e.body_present === false || (!e.html && !e.text);
  return (
    <>
      <Button variant="secondary" onClick={() => setOpen(true)} disabled={swept} data-testid="send-again" title={swept ? "Body removed by the retention policy; nothing to resend" : "Creates a new email with the same content"}>
        <RotateCw />
        Send again
      </Button>
      {swept && <span className="text-xs text-fg-subtle" data-testid="send-again-swept-note">Body removed by retention; nothing to resend.</span>}
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md">
          <DialogHeader>
            <DialogTitle className="text-lg font-semibold">Send this email again?</DialogTitle>
            <DialogDescription>
              herald creates a new email to {e.to.join(", ")} with the same content. Suppressed addresses are still skipped.
            </DialogDescription>
          </DialogHeader>
          <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
            <Button variant="secondary" onClick={() => setOpen(false)}>Cancel</Button>
            <Button onClick={() => void go()} disabled={send.isPending}>{send.isPending ? "Sending" : "Send again"}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}

function CancelSend({ e }: { e: Email }) {
  const [open, setOpen] = useState(false);
  const cancel = useCancelEmail();
  const go = async () => {
    try {
      await cancel.mutateAsync(e.id);
      setOpen(false);
      toast.success("Scheduled email canceled", { description: e.id });
    } catch (err) {
      toast.error("Not canceled", { description: err instanceof ApiError ? err.message : "The request failed." });
    }
  };
  return (
    <>
      <Button variant="secondary" onClick={() => setOpen(true)} data-testid="cancel-send">
        Cancel send
      </Button>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="cancel-send-dialog">
          <DialogHeader>
            <DialogTitle className="text-lg font-semibold">Cancel this scheduled email?</DialogTitle>
            <DialogDescription>
              herald will not send it{e.scheduled_at ? ` at ${formatDateTime(e.scheduled_at)}` : ""}. The email and its timeline stay in the log as canceled.
            </DialogDescription>
          </DialogHeader>
          <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
            <Button variant="secondary" onClick={() => setOpen(false)}>Keep it scheduled</Button>
            <Button variant="danger" onClick={() => void go()} disabled={cancel.isPending} data-testid="cancel-send-confirm">{cancel.isPending ? "Canceling" : "Cancel email"}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}

const KIND_LABEL: Record<Schemas["EmailRecipient"]["kind"], string> = { to: "To", cc: "Cc", bcc: "Bcc" };

function Recipients({ e }: { e: Email }) {
  const rows = e.recipients ?? [];
  if (rows.length === 0) {
    return <p className="subtle py-6" data-testid="recipients-empty">herald held no recipients for this email. The timeline says why.</p>;
  }
  return (
    <table className="table table-plain recipients" aria-label="Recipients" data-testid="recipients-table">
      <colgroup><col /><col style={{ width: 90 }} className="hide-sm" /><col style={{ width: 144 }} /></colgroup>
      <thead><tr><th scope="col">Address</th><th scope="col" className="hide-sm">Kind</th><th scope="col">Status</th></tr></thead>
      <tbody>
        {rows.map((r) => {
          const s = statusOf(r.status);
          return (
            <tr key={`${r.kind}:${r.address}`}>
              <td className="mono" title={r.address}>{r.address}</td>
              <td className="subtle hide-sm">{KIND_LABEL[r.kind]}</td>
              <td><span className={`pill t-${s.tincture}`}><Mark status={r.status} label="" />{s.label}</span></td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}

export default function EmailDetail() {
  const { id = "" } = useParams();
  const project = useProject();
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
    onBack: () => void navigate(`/p/${project}/emails?sel=${id}`),
    navigateTo: (next) => void navigate(`/p/${project}/emails/${next}`),
  });
  const play = useFirstTime(`journey-${id}`);
  const [tab, setTab] = useState<"timeline" | "preview" | "headers" | "recipients" | "json">("timeline");
  const [allFields, setAllFields] = useState(false);
  if (email.isError) return <ErrorState error={email.error} retry={() => void email.refetch()} />;
  if (!email.data) return <Loading rows={4} />;
  const e = email.data;
  const evs = events.data?.data ?? [];
  const s = statusOf(e.status);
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
            <span>To <b>{e.to.join(", ")}</b></span>
            <span className="hide-sm">From <b>{addressOf(e.from)}</b></span>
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
            label="Email sections"
            idPrefix="email-sections"
            value={tab}
            onChange={setTab}
            tabs={[
              { value: "timeline", label: "Timeline", count: evs.length },
              { value: "preview", label: "Preview" },
              { value: "headers", label: "Headers" },
              { value: "recipients", label: "Recipients", count: (e.recipients ?? []).length },
              { value: "json", label: "API object" },
            ]}
          />
          <div role="tabpanel" id={`email-sections-panel-${tab}`} aria-labelledby={`email-sections-${tab}`}>
            {tab === "timeline" && (events.isError ? <ErrorState error={events.error} retry={() => void events.refetch()} /> : events.data ? <Timeline events={evs} /> : <Loading />)}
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
        <aside className="card card-sunken" aria-label="Details">
          <div className="card-head"><h2>Details</h2></div>
          <dl className="dl">
            <dt>ID</dt>
            <dd><span className="mono trunc">{e.id}</span><CopyButton value={e.id} label="Copy id" /></dd>
            <dt>Created</dt>
            <dd className="tabular">{formatDateTime(e.created_at)}</dd>
            <dt>Body retention</dt>
            <dd className="tabular">{formatRetention(e.body_retention_days, e.body_present)}</dd>
            {e.sent_at && (<><dt>Sent</dt><dd className="tabular">{formatDateTime(e.sent_at)}</dd></>)}
            {e.provider && (<><dt>Provider</dt><dd>{e.provider.toUpperCase()}</dd></>)}
            {e.api_key_id && (<><dt>API key</dt><dd>{e.api_key_name ? <span className="trunc">{e.api_key_name}</span> : <span className="mono trunc">{e.api_key_id}</span>}<CopyButton value={e.api_key_id} label="Copy API key id" /></dd></>)}
            {e.provider_message_id && (<><dt>Provider id</dt><dd><span className="mono trunc">{e.provider_message_id}</span><CopyButton value={e.provider_message_id} label="Copy provider id" /></dd></>)}
            {e.last_error && (<><dt>Last error</dt><dd><span className="block trunc" title={e.last_error}>{e.last_error}</span></dd></>)}
            {e.reply_to && (<><dt>Reply to</dt><dd className="trunc">{e.reply_to}</dd></>)}
            {Object.keys(e.tags).length > 0 && (
              <>
                <dt>Tags</dt>
                <dd>{Object.entries(e.tags).map(([k, v]) => <Pennant key={k} k={k} v={v} />)}</dd>
              </>
            )}
            {allFields && (
              <>
                <dt>Updated</dt>
                <dd className="tabular">{e.updated_at ? formatDateTime(e.updated_at) : "—"}</dd>
                <dt>Next attempt</dt>
                <dd className="tabular">{e.next_attempt_at ? formatDateTime(e.next_attempt_at) : "—"}</dd>
                <dt>Attempts</dt>
                <dd className="tabular">{e.attempts ?? 0}</dd>
                <dt>Size</dt>
                <dd className="tabular">{e.size_bytes != null ? formatBytes(e.size_bytes) : "—"}</dd>
                <dt>Idempotency key</dt>
                <dd>
                  {e.idempotency_key ? (
                    <><span className="mono trunc">{e.idempotency_key}</span><CopyButton value={e.idempotency_key} label="Copy idempotency key" /></>
                  ) : (
                    <span className="subtle">None</span>
                  )}
                </dd>
                {e.template_id && (
                  <>
                    <dt>Template</dt>
                    <dd><span className="mono trunc">{e.template_id}{e.template_version != null ? ` v${e.template_version}` : ""}</span></dd>
                  </>
                )}
                <dt>Attachments</dt>
                <dd className="tabular">
                  <AttachmentDownloads e={e} />
                </dd>
                {e.bounce && (
                  <>
                    <dt>Bounce</dt>
                    <dd>
                      <span className="block trunc">{e.bounce.type}{e.bounce.smtp_code ? ` · ${e.bounce.smtp_code}` : ""}{e.bounce.suppressed ? " · suppressed" : ""}</span>
                      {e.bounce.diagnostic && <span className="subtle block trunc">{e.bounce.diagnostic}</span>}
                    </dd>
                  </>
                )}
              </>
            )}
          </dl>
          <Button variant="secondary" size="sm" className="mt-4" onClick={() => setAllFields((v) => !v)} aria-expanded={allFields} data-testid="all-fields-toggle">
            {allFields ? "Show fewer fields" : "All fields"}
          </Button>
        </aside>
      </div>
    </>
  );
}
