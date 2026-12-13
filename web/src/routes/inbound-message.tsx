import { useQueryClient } from "@tanstack/react-query";
import { Download, RotateCw } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { useNavigate, useParams } from "react-router";
import { toast } from "sonner";

import { ApiError, type Schemas } from "@/api/client";
import { inboundAttachmentQuery, inboundRawQuery, useEvents, useInbound, useInboundList, useInboundRaw, useLiveDetail, useReprocessInbound, type RawMessage } from "@/api/queries";
import { CopyButton } from "@/components/brand/copy-button";
import { Journey, Notice, type JourneyStep } from "@/components/brand/devices";
import { Mark, Status } from "@/components/brand/marks";
import { CurlButton, ErrorState, LiveIndicator, Loading, PageHead, Seg, Tabs } from "@/components/common";
import { Timeline } from "@/components/timeline";
import { Button } from "@/components/ui/button";
import { formatBytes, formatDateTime, formatRelative, formatRetention, formatTime } from "@/lib/format";
import { useDetailKeys } from "@/lib/keyboard";
import { mimeLines } from "@/lib/mime";
import { useFirstTime } from "@/lib/motion";
import { useProject } from "@/lib/project";
import { statusOf } from "@/lib/status";

type Msg = Schemas["Inbound"];
type Ev = Schemas["Event"];

const step = (key: string, label: string, state: JourneyStep["state"], status: string, meta?: string, tincture?: JourneyStep["tincture"]): JourneyStep => ({
  key, label, state, status, ...(meta ? { meta } : {}), ...(tincture ? { tincture } : {}),
});

/** Received, stored, parsed, routed: where this message got to (ui.md section 3.4). */
export function inboundJourney(m: Msg, events: Ev[]): JourneyStep[] {
  const time = (t: Ev["type"]) => {
    const x = events.find((e) => e.type === t);
    return x ? formatTime(x.created_at) : undefined;
  };
  const received = m.status === "duplicate"
    ? step("rcv", "Duplicate copy", "done", "duplicate", time("inbound.duplicate"), "argent")
    : step("rcv", "Received", "done", "ok", time("inbound.received"));
  const stored = step("sto", "Stored, 202 sent", "done", "ok", time("inbound.stored"));
  const parseFailed = m.error?.code === "parse_failed";
  const routeFailed = m.error?.code === "route_failed";
  const parsed = parseFailed
    ? step("prs", "Parse failed", "terminal", "failed", m.error?.part ? `part ${m.error.part}` : undefined, "gules")
    : m.status === "received"
      ? step("prs", "Parsed", "pending", "pending", "waiting")
      : step("prs", "Parsed", "done", "ok", `${m.parts.length} parts`);
  const routed = routeFailed
    ? step("rte", "Route failed", "terminal", "failed", m.route ?? "no answer", "gules")
    : m.status === "duplicate"
      ? step("rte", "Not routed", "terminal", "duplicate", "duplicate copy", "argent")
      : m.status === "routed"
        ? step("rte", "Routed", "terminal", "routed", m.route ?? undefined, "vert")
        : step("rte", "Route", "pending", "pending", "not reached");
  return [received, stored, parsed, routed];
}

function RawView({ raw, failingPart, expected }: { raw: RawMessage; failingPart: string | null; expected: string }) {
  const lines = useMemo(() => mimeLines(raw.text), [raw.text]);
  // ponytail: renders up to 4,000 lines without virtualising; the download has the rest.
  const shown = lines.slice(0, 4000);
  const first = useRef<HTMLSpanElement>(null);
  useEffect(() => {
    first.current?.scrollIntoView({ block: "center" });
  }, []);
  const [wrap, setWrap] = useState(false);
  const [gotoText, setGotoText] = useState("");
  const [gotoLine, setGotoLine] = useState<number | null>(null);
  useEffect(() => {
    if (gotoLine !== null) document.getElementById(`raw-line-${gotoLine}`)?.scrollIntoView({ block: "center" });
  }, [gotoLine]);
  const match = raw.sha256 === null ? null : raw.sha256 === expected;
  const isBad = (l: (typeof lines)[number]) => failingPart !== null && l.kind === "header" && l.part === failingPart;
  const firstBad = shown.findIndex(isBad);
  const go = () => {
    const n = Number.parseInt(gotoText, 10);
    if (Number.isFinite(n) && n >= 1 && n <= shown.length) setGotoLine(n);
  };
  return (
    <div>
      <div className="rawbar">
        {match === true && <span className="pill t-vert" data-testid="byte-identical"><Mark status="ok" label="" />Byte-identical</span>}
        {match === false && <span className="pill t-gules"><Mark status="failed" label="" />Hash differs</span>}
        <span className="mono subtle" title={expected}>sha256 {expected.slice(0, 6)}...{expected.slice(-4)}</span>
        <Button variant="ghost" size="sm" onClick={() => setWrap((v) => !v)} aria-pressed={wrap} data-testid="raw-wrap">Wrap</Button>
        <span className="flex items-center gap-2">
          <label className="subtle" htmlFor="raw-goto">Line</label>
          <input id="raw-goto" className="raw-goto" inputMode="numeric" value={gotoText} onChange={(e) => setGotoText(e.target.value)} onKeyDown={(e) => { if (e.key === "Enter") go(); }} data-testid="raw-goto-input" />
          <Button variant="ghost" size="sm" onClick={go} data-testid="raw-goto">Go</Button>
        </span>
        <div className="right">{lines.length.toLocaleString("en-US")} lines, {formatBytes(raw.bytes.byteLength)}</div>
      </div>
      {match === null && <p className="subtle mb-3 text-sm">This browser cannot hash the download over plain http, so the stored hash is shown unchecked.</p>}
      <div className={`raw${wrap ? " wrap" : ""}`} data-testid="raw">
        <div className="ln" aria-hidden="true">{shown.map((_, i) => i + 1).join("\n")}</div>
        <div className="src">
          {shown.map((l, i) => {
            const hl = isBad(l) || gotoLine === i + 1;
            const ref = i === firstBad ? first : undefined;
            const k = l.kind === "header" ? /^([\w-]+:)(.*)$/.exec(l.text) : null;
            const body = k ? <><span className="hk">{k[1]}</span>{k[2]}</> : l.kind === "boundary" ? <span className="bd">{l.text}</span> : l.text;
            return (
              <span key={i} id={`raw-line-${i + 1}`}>
                {hl ? <span className="hl" ref={ref}>{body}</span> : body}
                {"\n"}
              </span>
            );
          })}
        </div>
      </div>
      {lines.length > shown.length && <p className="subtle mt-3 text-sm">Showing the first {shown.length.toLocaleString("en-US")} lines. Download the .eml for all of it.</p>}
    </div>
  );
}

function Structure({ m }: { m: Msg }) {
  const bad = m.error?.part ?? null;
  return (
    <ol className="mime" aria-label="MIME structure">
      {m.parts.map((p) => {
        const failed = p.path === bad || p.error;
        const note = p.content_type.startsWith("multipart/") ? null : failed ? "failed" : p.filename ? "neutral" : "ok";
        return (
          <li key={p.path || "root"} className={failed ? "bad" : ""} style={p.depth ? { "--d": p.depth } : undefined}>
            <span className="ct">
              {p.content_type}
              {p.charset && <small>{p.charset}</small>}
              {p.filename && <small>{p.filename}</small>}
              {p.error && <small className="err">{p.error}</small>}
            </span>
            <span className="sz">{formatBytes(p.size_bytes)}</span>
            {note ? <Mark status={note} label={note === "failed" ? "Failed" : note === "ok" ? "Parsed" : "Attachment"} /> : <span />}
          </li>
        );
      })}
    </ol>
  );
}

function Headers({ m }: { m: Msg }) {
  const [all, setAll] = useState(false);
  const pick = (name: string) => m.headers.find((h) => h.name.toLowerCase() === name)?.value;
  const rows = all ? m.headers : [{ name: "Date", value: pick("date") ?? "" }, { name: "Message-ID", value: m.message_id }].filter((h) => h.value);
  return (
    <>
      <dl className="hdrs">
        {rows.map((h, i) => (
          <div key={`${h.name}-${i}`} className="contents">
            <dt>{h.name}</dt>
            <dd className={h.name === "Message-ID" ? "mono" : ""} title={h.value}>{h.value}</dd>
          </div>
        ))}
        <dt>Checks</dt>
        <dd>
          <span className="auth">
            {(["spf", "dkim", "dmarc"] as const).map((k) => (
              <span key={k} className={`pill t-${statusOf(m.auth[k]).tincture}`} title={`${k.toUpperCase()} ${m.auth[k]}`}>
                <Mark status={m.auth[k]} label="" />
                {k.toUpperCase()}
              </span>
            ))}
            {(["spam", "virus"] as const).map((k) => (
              <span key={k} className={`pill t-${statusOf(m.verdicts[k]).tincture}`} title={`${k.toUpperCase()} verdict ${m.verdicts[k]}`}>
                <Mark status={m.verdicts[k]} label="" />
                {k.toUpperCase()}
              </span>
            ))}
          </span>
        </dd>
      </dl>
      <button type="button" className="more" onClick={() => setAll((v) => !v)} aria-expanded={all}>
        {all ? "Fewer headers" : `All ${m.headers.length} headers`}
      </button>
    </>
  );
}

function BodyView({ m }: { m: Msg }) {
  const [part, setPart] = useState<"html" | "text">(m.html ? "html" : "text");
  if (!m.html && !m.text) {
    return (
      <p className="subtle py-6" data-testid="inbound-body-notice">
        {m.raw_present ? "This message has no plain-text or HTML part." : "Content removed by the retention policy. Metadata and events are kept."}
      </p>
    );
  }
  // Same sandbox rules as the email preview: no scripts, remote images off.
  const csp = `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; img-src data:">`;
  return (
    <div>
      <div className="row mb-3 flex-wrap">
        <Seg label="Part" value={part} onChange={setPart} options={[{ value: "html", label: "HTML" }, { value: "text", label: "Plain text" }]} />
        <span className="ml-auto text-xs text-fg-subtle">Sandboxed. Scripts blocked; remote images off.</span>
      </div>
      {part === "html" && m.html ? (
        <iframe title="Inbound preview" sandbox="" srcDoc={csp + m.html} className="mail-frame" data-testid="inbound-preview" />
      ) : (
        <pre className="code whitespace-pre-wrap" data-testid="inbound-text">{m.text || "This message has no plain-text part."}</pre>
      )}
    </div>
  );
}

function Diagnosis({ m }: { m: Msg }) {
  if (!m.error) return null;
  const tail =
    m.error.code === "parse_failed"
      ? "The message is stored byte for byte and the sender got its 202. Reprocess replays it from those bytes."
      : "The message is stored and parsed. Reprocess runs the route again.";
  return (
    <Notice tincture="gules" status="failed" title="Nothing was lost">
      {m.error.message} {tail}
    </Notice>
  );
}

export default function InboundMessage() {
  const { id = "" } = useParams();
  const project = useProject();
  const navigate = useNavigate();
  const qc = useQueryClient();
  const msg = useInbound(id);
  const listQ = useInboundList(undefined);
  const neighborIds = useMemo(() => listQ.data?.pages.flatMap((p) => p.data.map((x) => x.id)) ?? [], [listQ.data]);
  // [/] walks the unfiltered newest-first list, fetching pages past the
  // loaded window until this message (or its neighbour) is found.
  useDetailKeys({
    id,
    ids: neighborIds,
    hasNextPage: listQ.hasNextPage ?? false,
    fetchNextPage: async () => {
      const res = await listQ.fetchNextPage();
      const pages = res.data?.pages ?? [];
      return { ids: pages.flatMap((p) => p.data.map((x) => x.id)), hasNextPage: pages.at(-1)?.next_cursor != null };
    },
    onBack: () => void navigate(`/p/${project}/inbound?sel=${id}`),
    navigateTo: (next) => void navigate(`/p/${project}/inbound/${next}`),
  });
  const events = useEvents(id);
  const streamState = useLiveDetail(id, "inbound");
  const play = useFirstTime(`journey-${id}`);
  const [tab, setTab] = useState<"parsed" | "raw" | "attachments" | "events">("parsed");
  const raw = useInboundRaw(id, tab === "raw");
  const reprocess = useReprocessInbound();
  const [downloading, setDownloading] = useState(false);
  const [downloadingFile, setDownloadingFile] = useState<string | null>(null);
  const [allFields, setAllFields] = useState(false);

  if (msg.isError) return <ErrorState error={msg.error} retry={() => void msg.refetch()} />;
  if (!msg.data) return <Loading rows={4} />;
  const m = msg.data;
  const evs = events.data?.data ?? [];
  const s = statusOf(m.status);
  const files = m.parts.filter((p) => p.filename);

  const download = async () => {
    setDownloading(true);
    try {
      const r = await qc.fetchQuery(inboundRawQuery(project, id));
      const url = URL.createObjectURL(new Blob([r.bytes], { type: "message/rfc822" }));
      const a = Object.assign(document.createElement("a"), { href: url, download: `${id}.eml` });
      a.click();
      URL.revokeObjectURL(url);
    } catch (err) {
      toast.error("Download failed", { description: err instanceof ApiError ? err.message : "The request failed." });
    } finally {
      setDownloading(false);
    }
  };

  const downloadFile = async (part: string, filename: string) => {
    setDownloadingFile(part);
    try {
      const bytes = await qc.fetchQuery(inboundAttachmentQuery(project, id, part));
      const url = URL.createObjectURL(new Blob([bytes]));
      const a = Object.assign(document.createElement("a"), { href: url, download: filename });
      a.click();
      URL.revokeObjectURL(url);
    } catch (err) {
      toast.error("Download failed", { description: err instanceof ApiError ? err.message : "The request failed." });
    } finally {
      setDownloadingFile(null);
    }
  };

  const run = async () => {
    try {
      const res = await reprocess.mutateAsync(id);
      if (res.status === "failed") toast.error("Reprocessed, still failing", { description: "The stored bytes fail the same way. See the timeline." });
      else toast.success("Reprocessed", { description: `Now ${statusOf(res.status).label.toLowerCase()}` });
    } catch (err) {
      toast.error("Not reprocessed", { description: err instanceof ApiError ? err.message : "The request failed." });
    }
  };

  return (
    <>
      <PageHead
        eyebrow={
          <>
            <span className={`pill t-${s.tincture}`}><Mark status={m.status} label="" />{s.label}</span>
            <span className="subtle text-sm">received {formatRelative(m.received_at)}, raw message stored</span>
            <LiveIndicator state={streamState} testId="inbound-detail-live" />
          </>
        }
        title={m.subject || "(no subject)"}
        sub={
          <div className="head-meta">
            <span>From <b>{m.from}</b></span>
            <span className="hide-sm">To <b>{m.to.join(", ")}</b></span>
          </div>
        }
        actions={
          <>
            <CurlButton path={`/v1/inbound/${m.id}`} />
            <Button variant="secondary" onClick={() => void download()} disabled={downloading} data-testid="download-eml">
              <Download />
              Download .eml
            </Button>
            {m.status === "failed" && (
              <Button onClick={() => void run()} disabled={reprocess.isPending} data-testid="reprocess">
                <RotateCw />
                {reprocess.isPending ? "Reprocessing" : "Reprocess"}
              </Button>
            )}
          </>
        }
      />
      {events.data && <Journey steps={inboundJourney(m, evs)} play={play} />}
      {m.error && <div className="mb-10"><Diagnosis m={m} /></div>}
      <div className="grid-2">
        <div className="min-w-0">
          <Tabs
            label="Message views"
            idPrefix="inbound-sections"
            value={tab}
            onChange={setTab}
            tabs={[
              { value: "parsed", label: "Parsed" },
              { value: "raw", label: "Raw MIME" },
              { value: "attachments", label: "Attachments", count: files.length },
              { value: "events", label: "Events", count: evs.length },
            ]}
          />
          <div role="tabpanel" id={`inbound-sections-panel-${tab}`} aria-labelledby={`inbound-sections-${tab}`}>
            {tab === "parsed" && (
              <div className="grid gap-10">
                <section>
                  <div className="section-head mb-3">
                    <h2 className="text-lg">Structure</h2>
                    <span className="meta">{m.parts.length} parts{m.error?.part ? ", the failing one marked" : ""}</span>
                  </div>
                  <Structure m={m} />
                </section>
                <section>
                  <div className="section-head mb-3"><h2 className="text-lg">Body</h2></div>
                  <BodyView m={m} />
                </section>
                <section>
                  <div className="section-head mb-2"><h2 className="text-lg">Headers</h2></div>
                  <Headers m={m} />
                </section>
              </div>
            )}
            {tab === "raw" && (raw.isError ? <ErrorState error={raw.error} retry={() => void raw.refetch()} /> : raw.data ? <RawView raw={raw.data} failingPart={m.error?.part ?? null} expected={m.sha256} /> : <Loading rows={6} />)}
            {tab === "attachments" &&
              (files.length === 0 ? (
                <p className="subtle py-6">This message has no attachments.</p>
              ) : (
                <>
                  <table className="table table-plain table-stack" aria-label="Attachments">
                    <thead><tr><th scope="col">File</th><th scope="col">Type</th><th scope="col" className="num">Size</th><th scope="col"><span className="sr-only">Download</span></th></tr></thead>
                    <tbody>
                      {files.map((f) => (
                        <tr key={f.path}>
                          <td className="break-all">{f.filename}</td>
                          <td className="mono subtle whitespace-nowrap" data-sm="hide">{f.content_type}</td>
                          <td className="num whitespace-nowrap" data-sm="hide">{formatBytes(f.size_bytes)}</td>
                          <td className="num whitespace-nowrap">
                            <Button variant="ghost" size="sm" disabled={!m.raw_present || downloadingFile !== null} onClick={() => void downloadFile(f.path, f.filename ?? f.path)}>
                              <Download />{downloadingFile === f.path ? "Saving" : "Download"}
                            </Button>
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                  {!m.raw_present && <p className="subtle mt-3 text-sm">The stored message was removed by the retention sweeper, so its attachments can no longer be downloaded.</p>}
                </>
              ))}
            {tab === "events" && (events.isError ? <ErrorState error={events.error} retry={() => void events.refetch()} /> : events.data ? <Timeline events={evs} /> : <Loading />)}
          </div>
        </div>
        <aside className="card card-sunken" aria-label="Details">
          <div className="card-head"><h2>Details</h2></div>
          <dl className="dl">
            <dt>ID</dt>
            <dd><span className="mono trunc">{m.id}</span><CopyButton value={m.id} label="Copy id" /></dd>
            <dt>Received</dt>
            <dd className="tabular">{formatDateTime(m.received_at)}</dd>
            <dt>Source</dt>
            <dd>{m.source}</dd>
            {m.processed_at && (<><dt>Processed</dt><dd className="tabular">{formatDateTime(m.processed_at)}</dd></>)}
            <dt>Size</dt>
            <dd>{formatBytes(m.size_bytes)}{files.length > 0 && `, ${files.length} ${files.length === 1 ? "file" : "files"}`}</dd>
            {m.pusher_api_key_id && (<><dt>Pusher</dt><dd>{m.pusher_api_key_name ? <span className="trunc">{m.pusher_api_key_name}</span> : <span className="mono trunc">{m.pusher_api_key_id}</span>}<CopyButton value={m.pusher_api_key_id} label="Copy pusher API key id" /></dd></>)}
            <dt>Route</dt>
            <dd>{m.route ?? <span className="subtle">none yet</span>}</dd>
            <dt>Raw retention</dt>
            <dd className="tabular">{formatRetention(m.raw_retention_days, m.raw_present)}</dd>
            <dt>Checks</dt>
            <dd>
              <Status status={m.auth.spf === "pass" && m.auth.dkim === "pass" && m.auth.dmarc === "pass" ? "pass" : "softfail"}>
                {m.auth.spf === "pass" && m.auth.dkim === "pass" && m.auth.dmarc === "pass" ? "All passed" : "See headers"}
              </Status>
            </dd>
            <dt>SHA-256</dt>
            <dd><span className="mono trunc">{m.sha256}</span><CopyButton value={m.sha256} label="Copy hash" /></dd>
            {allFields && m.duplicate_of && (
              <>
                <dt>Duplicate of</dt>
                <dd><span className="mono trunc">{m.duplicate_of}</span><CopyButton value={m.duplicate_of} label="Copy canonical id" /></dd>
              </>
            )}
            {allFields && (
              <>
                <dt>Envelope recipients</dt>
                <dd title={m.recipients.join(", ")}>{m.recipients.join(", ")}</dd>
                <dt>Message-ID</dt>
                <dd><span className="mono trunc">{m.message_id}</span><CopyButton value={m.message_id} label="Copy message id" /></dd>
                {m.pusher_ip && (
                  <>
                    <dt>Pusher IP</dt>
                    <dd><span className="mono trunc">{m.pusher_ip}</span><CopyButton value={m.pusher_ip} label="Copy pusher IP" /></dd>
                  </>
                )}
              </>
            )}
          </dl>
          <button type="button" className="more" onClick={() => setAllFields((v) => !v)} aria-expanded={allFields} data-testid="inbound-all-fields">
            {allFields ? "Fewer fields" : "All fields"}
          </button>
        </aside>
      </div>
    </>
  );
}
