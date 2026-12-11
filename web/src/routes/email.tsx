import { RotateCw } from "lucide-react";
import { useMemo, useState } from "react";
import { useNavigate, useParams } from "react-router";
import { toast } from "sonner";

import { ApiError, type Schemas } from "@/api/client";
import { useEmail, useEmails, useEvents, useSendEmail } from "@/api/queries";
import { CopyButton } from "@/components/brand/copy-button";
import { Journey, Notice, type JourneyStep } from "@/components/brand/devices";
import { Mark, Pennant } from "@/components/brand/marks";
import { CurlButton, ErrorState, Loading, PageHead, Seg, Tabs } from "@/components/common";
import { Timeline } from "@/components/timeline";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { addressOf, formatDateTime, formatRelative, formatTime } from "@/lib/format";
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
  const sent = at("email.sent") ? done("sent", "Sent", "sent", [time("email.sent"), provider].filter(Boolean).join(" ")) : pend("sent", "Sent");
  switch (e.status) {
    case "suppressed":
      return [accepted, end("sup", "Suppressed", "suppressed", "argent", "not sent"), pend("sent", "Sent"), pend("del", "Delivered")];
    case "canceled":
      return [accepted, end("can", "Canceled", "canceled", "argent"), pend("sent", "Sent"), pend("del", "Delivered")];
    case "test":
      return [accepted, end("tst", "Test mode", "test", "azure", "never handed to a provider"), pend("sent", "Sent"), pend("del", "Delivered")];
    case "failed":
      return [accepted, checked, end("fail", "Failed", "failed", "gules", time("email.failed")), pend("del", "Delivered")];
    case "delayed":
      return [accepted, checked, sent, end("dly", "Delayed", "delayed", "or", "retrying"), pend("del", "Delivered")];
    case "delivered":
      return [accepted, checked, sent, end("del", "Delivered", "delivered", "vert", time("email.delivered"))];
    case "bounced":
      return [accepted, checked, sent, end("bnc", "Bounced", "bounced", "gules", e.bounce ? `${e.bounce.smtp_code}, ${e.bounce.type}` : time("email.bounced"))];
    case "complained":
      return [accepted, checked, sent, done("del", "Delivered", "delivered", time("email.delivered")), end("cmp", "Complained", "complained", "purpure", time("email.complained"))];
    default:
      return [accepted, checked, sent, pend("del", "Delivered")];
  }
}

function Diagnosis({ e, events }: { e: Email; events: Ev[] }) {
  const to = e.to[0] ?? "the recipient";
  const host = to.split("@")[1] ?? "The receiving server";
  const last = (t: Ev["type"]) => events.filter((x) => x.type === t).at(-1);
  if (e.status === "bounced" && e.bounce) {
    const hard = e.bounce.type === "hard";
    return (
      <Notice tincture="gules" status="bounced" title={e.bounce.smtp_code.includes("5.1.1") ? "The mailbox does not exist" : hard ? "The receiving server refused it for good" : "The receiving server could not take it"}>
        {host} rejected {to} {hard ? "for good" : "for now"} ({e.bounce.smtp_code}).{" "}
        {e.bounce.suppressed ? "herald suppressed the address, so later sends to it are skipped and your bounce rate stays clean." : "herald will not retry a hard bounce."}
      </Notice>
    );
  }
  if (e.status === "complained") {
    return (
      <Notice tincture="purpure" status="complained" title={`${to} marked this as spam`}>
        herald suppressed the address, so they will not hear from you again. Complaint rates above 0.1% put your sending at risk.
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
    return (
      <Notice tincture="argent" status="suppressed" title="herald did not send this">
        {to} is on the suppression list, so herald stopped before the provider. Sending to it again would hurt your reputation.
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

function Preview({ e }: { e: Email }) {
  const [part, setPart] = useState<"html" | "text">(e.html ? "html" : "text");
  const [width, setWidth] = useState<"desktop" | "mobile">("desktop");
  // No scripts, no same origin, no remote loads: the email cannot reach out.
  const csp = `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; img-src data:">`;
  return (
    <div>
      <div className="row mb-3 flex-wrap">
        <Seg label="Width" value={width} onChange={setWidth} options={[{ value: "desktop", label: "Desktop" }, { value: "mobile", label: "Mobile" }]} />
        <Seg label="Part" value={part} onChange={setPart} options={[{ value: "html", label: "HTML" }, { value: "text", label: "Plain text" }]} />
        <span className="ml-auto text-xs text-fg-subtle">Sandboxed. Remote images and scripts blocked.</span>
      </div>
      {part === "html" && e.html ? (
        <iframe title="Email preview" sandbox="" srcDoc={csp + e.html} className="mail-frame" style={{ width: width === "mobile" ? 390 : "100%" }} data-testid="preview" />
      ) : (
        <pre className="code whitespace-pre-wrap">{e.text ?? "This email has no plain-text part."}</pre>
      )}
    </div>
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
  return (
    <>
      <Button variant="secondary" onClick={() => setOpen(true)} title="Creates a new email with the same content">
        <RotateCw />
        Send again
      </Button>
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

export default function EmailDetail() {
  const { id = "" } = useParams();
  const project = useProject();
  const navigate = useNavigate();
  const email = useEmail(id);
  const events = useEvents(id);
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
  const [tab, setTab] = useState<"timeline" | "preview" | "headers" | "json">("timeline");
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
            <SendAgain e={e} />
          </>
        }
      />
      {events.data && <Journey steps={emailJourney(e, evs)} play={play} />}
      <div className="mb-10"><Diagnosis e={e} events={evs} /></div>
      <div className="grid-2">
        <div className="min-w-0">
          <Tabs
            label="Email sections"
            value={tab}
            onChange={setTab}
            tabs={[
              { value: "timeline", label: "Timeline", count: evs.length },
              { value: "preview", label: "Preview" },
              { value: "headers", label: "Headers" },
              { value: "json", label: "API object" },
            ]}
          />
          <div role="tabpanel">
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
            {e.sent_at && (<><dt>Sent</dt><dd className="tabular">{formatDateTime(e.sent_at)}</dd></>)}
            {e.provider && (<><dt>Provider</dt><dd>{e.provider.toUpperCase()}</dd></>)}
            {e.provider_message_id && (<><dt>Provider id</dt><dd><span className="mono trunc">{e.provider_message_id}</span><CopyButton value={e.provider_message_id} label="Copy provider id" /></dd></>)}
            {e.reply_to && (<><dt>Reply to</dt><dd className="trunc">{e.reply_to}</dd></>)}
            {Object.keys(e.tags).length > 0 && (
              <>
                <dt>Tags</dt>
                <dd>{Object.entries(e.tags).map(([k, v]) => <Pennant key={k} k={k} v={v} />)}</dd>
              </>
            )}
          </dl>
        </aside>
      </div>
    </>
  );
}
