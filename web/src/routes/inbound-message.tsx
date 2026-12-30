import { useQueryClient } from "@tanstack/react-query";
import { Download, Plug, RotateCw } from "lucide-react";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { toast } from "sonner";

import { ApiError, type Schemas } from "@/api/client";
import { useDomains } from "@/api/queries/domains";
import { useEvents, useLiveDetail } from "@/api/queries/events";
import { inboundAttachmentQuery, inboundRawQuery, useCreateInboundAddress, useInbound, useInboundAddresses, useInboundList, useInboundRaw, useReprocessInbound, type RawMessage } from "@/api/queries/inbound";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { CopyButton } from "@/components/brand/copy-button";
import { Journey, Notice, type JourneyStep } from "@/components/brand/devices";
import { Mark, Status } from "@/components/brand/marks";
import { CurlButton, ErrorState, LiveIndicator, Loading, PageHead, Seg, Tabs } from "@/components/common";
import { Timeline } from "@/components/timeline";
import { Button } from "@/components/ui/button";
import { formatBytes, formatDateTime, formatNumber, formatRelative, formatRetention, formatTime } from "@/lib/format";
import { t, tn, useLocale } from "@/lib/i18n";
import { useDetailKeys } from "@/lib/keyboard";
import { mimeLines } from "@/lib/mime";
import { buildLineOffsets, visibleLineRange } from "@/lib/raw-window";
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
  const time = (evType: Ev["type"]) => {
    const x = events.find((e) => e.type === evType);
    return x ? formatTime(x.created_at) : undefined;
  };
  const received = m.status === "duplicate"
    ? step("rcv", t("Duplicate copy"), "done", "duplicate", time("inbound.duplicate"), "argent")
    : step("rcv", t("Received"), "done", "ok", time("inbound.received"));
  const stored = step("sto", t("Stored, 202 sent"), "done", "ok", time("inbound.stored"));
  const parseFailed = m.error?.code === "parse_failed";
  const routeFailed = m.error?.code === "route_failed";
  const parsed = parseFailed
    ? step("prs", t("Parse failed"), "terminal", "failed", m.error?.part ? t("part {part}", { part: m.error.part }) : undefined, "gules")
    : m.status === "received"
      ? step("prs", t("Parsed"), "pending", "pending", t("waiting"))
      : step("prs", t("Parsed"), "done", "ok", tn(m.parts.length, "{count} part"));
  const routed = routeFailed
    ? step("rte", t("Route failed"), "terminal", "failed", m.route ?? t("no answer"), "gules")
    : m.status === "duplicate"
      ? step("rte", t("Not routed"), "terminal", "duplicate", t("duplicate copy"), "argent")
      : m.status === "routed"
        ? step("rte", t("Routed"), "terminal", "routed", m.route ?? undefined, "vert")
        : step("rte", t("Route"), "pending", "pending", t("not reached"));
  return [received, stored, parsed, routed];
}

const ROW_HEIGHT = 21;
const RAW_OVERSCAN = 8;

function RawView({ raw, failingPart, expected }: { raw: RawMessage; failingPart: string | null; expected: string }) {
  useLocale();
  const lines = useMemo(() => mimeLines(raw.text), [raw.text]);
  const [wrap, setWrap] = useState(false);
  const [gotoText, setGotoText] = useState("");
  const [gotoLine, setGotoLine] = useState<number | null>(null);
  const [scrollTop, setScrollTop] = useState(0);
  const [viewport, setViewport] = useState(480);
  const [measured, setMeasured] = useState<Map<number, number>>(() => new Map());
  const scrollerRef = useRef<HTMLDivElement>(null);
  const initialisedRef = useRef(false);
  const anchorRef = useRef<number | null>(null);

  const match = raw.sha256 === null ? null : raw.sha256 === expected;
  const isBad = (l: (typeof lines)[number]) => failingPart !== null && l.kind === "header" && l.part === failingPart;
  const firstBad = useMemo(
    () => lines.findIndex((l) => failingPart !== null && l.kind === "header" && l.part === failingPart),
    [lines, failingPart],
  );

  // Unwrapped rows are fixed height; wrapped rows report their laid-out height
  // after render and the offset table is rebuilt from the measurements.
  const offsets = useMemo(
    () => buildLineOffsets(lines.length, ROW_HEIGHT, wrap ? measured : undefined),
    [lines.length, wrap, measured],
  );
  const { start, end } = visibleLineRange(offsets, scrollTop, viewport, RAW_OVERSCAN);

  useLayoutEffect(() => {
    const el = scrollerRef.current;
    if (!el || initialisedRef.current) return;
    initialisedRef.current = true;
    const h = el.clientHeight;
    if (h > 0) setViewport(h);
    if (firstBad >= 0) {
      const height = h > 0 ? h : 480;
      const top = Math.max(0, (offsets[firstBad] ?? 0) - Math.max(0, height - ROW_HEIGHT) / 2);
      el.scrollTop = top;
      setScrollTop(top);
    }
  }, [firstBad, offsets]);

  useLayoutEffect(() => {
    if (!wrap || end <= start) return;
    const el = scrollerRef.current;
    if (!el) return;
    let next: Map<number, number> | null = null;
    for (const row of el.querySelectorAll<HTMLElement>(".raw-row")) {
      const idx = Number(row.dataset["lineIndex"]);
      if (!Number.isInteger(idx)) continue;
      const h = row.getBoundingClientRect().height;
      if (h > 0 && Math.abs((measured.get(idx) ?? 0) - h) > 0.01) {
        next ??= new Map(measured);
        next.set(idx, h);
      }
    }
    // Wrapped rows only report their height after layout; the offset table
    // rebuilds from the measurements on the next commit.
    // oxlint-disable-next-line react/set-state-in-effect
    if (next) setMeasured(next);
  }, [wrap, start, end, measured]);

  useEffect(() => {
    const idx = anchorRef.current;
    if (idx === null) return;
    anchorRef.current = null;
    const el = scrollerRef.current;
    if (!el) return;
    const top = offsets[idx] ?? 0;
    el.scrollTop = top;
    setScrollTop(top);
  }, [offsets]);

  const toggleWrap = () => {
    const el = scrollerRef.current;
    const top = el ? el.scrollTop : scrollTop;
    anchorRef.current = visibleLineRange(offsets, top, viewport, 0).start;
    setMeasured(new Map());
    setWrap((v) => !v);
  };

  const go = () => {
    const n = Number.parseInt(gotoText, 10);
    if (!Number.isFinite(n) || n < 1 || n > lines.length) return;
    setGotoLine(n);
    const el = scrollerRef.current;
    const maxTop = Math.max(0, (offsets[lines.length] ?? 0) - viewport);
    const top = Math.min(maxTop, Math.max(0, (offsets[n - 1] ?? 0) - Math.max(0, viewport - ROW_HEIGHT) / 2));
    if (el) el.scrollTop = top;
    setScrollTop(top);
  };

  const gutter = `${Math.max(3, String(lines.length).length) * 8 + 24}px`;

  return (
    <div>
      <div className="rawbar">
        {match === true && <span className="pill t-vert" data-testid="byte-identical"><Mark status="ok" label="" />{t("Byte-identical")}</span>}
        {match === false && <span className="pill t-gules"><Mark status="failed" label="" />{t("Hash differs")}</span>}
        <span className="mono subtle" title={expected}>sha256 {expected.slice(0, 6)}...{expected.slice(-4)}</span>
        <Button variant="ghost" size="sm" onClick={toggleWrap} aria-pressed={wrap} data-testid="raw-wrap">{t("Wrap")}</Button>
        <span className="flex items-center gap-2">
          <label className="subtle" htmlFor="raw-goto">{t("Line")}</label>
          <input id="raw-goto" className="raw-goto" inputMode="numeric" value={gotoText} onChange={(e) => setGotoText(e.target.value)} onKeyDown={(e) => { if (e.key === "Enter") go(); }} data-testid="raw-goto-input" />
          <Button variant="ghost" size="sm" onClick={go} data-testid="raw-goto">{t("Go")}</Button>
        </span>
        <div className="right">{t("{lines} lines, {size}", { lines: formatNumber(lines.length), size: formatBytes(raw.bytes.byteLength) })}</div>
      </div>
      {match === null && <p className="subtle mb-3 text-sm">{t("This browser cannot hash the download over plain http, so the stored hash is shown unchecked.")}</p>}
      <div className={`raw${wrap ? " wrap" : ""}`} data-testid="raw" style={{ "--ln-w": gutter }}>
        <div
          ref={scrollerRef}
          className="raw-scroll"
          // oxlint-disable-next-line jsx-a11y/no-noninteractive-tabindex -- the scrollable raw viewer must be keyboard reachable (WCAG 2.1.1).
          tabIndex={0}
          role="region"
          aria-label={t("Raw MIME")}
          onScroll={(e) => setScrollTop(e.currentTarget.scrollTop)}
        >
          <div className="raw-window" style={{ height: offsets[lines.length] ?? 0 }}>
            {Array.from({ length: Math.max(0, end - start) }, (_, k) => {
              const i = start + k;
              const l = lines[i];
              if (!l) return null;
              const hl = isBad(l) || gotoLine === i + 1;
              const colon = l.kind === "header" ? /^([\w-]+:)(.*)$/.exec(l.text) : null;
              const body = colon ? <><span className="hk">{colon[1]}</span>{colon[2]}</> : l.kind === "boundary" ? <span className="bd">{l.text}</span> : l.text;
              return (
                <div
                  key={i}
                  className="raw-row"
                  data-line-index={i}
                  style={wrap ? { top: offsets[i] ?? 0 } : { top: offsets[i] ?? 0, height: ROW_HEIGHT }}
                >
                  <span className="ln-no" aria-hidden="true">{i + 1}</span>
                  <span id={`raw-line-${i + 1}`} className="src-line">
                    {hl ? <span className="hl">{body}</span> : body}
                  </span>
                </div>
              );
            })}
          </div>
        </div>
      </div>
    </div>
  );
}

function Structure({ m }: { m: Msg }) {
  useLocale();
  const bad = m.error?.part ?? null;
  return (
    <ol className="mime" aria-label={t("MIME structure")}>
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
            {note ? <Mark status={note} label={note === "failed" ? t("Failed") : note === "ok" ? t("Parsed") : t("Attachment")} /> : <span />}
          </li>
        );
      })}
    </ol>
  );
}

function Headers({ m }: { m: Msg }) {
  useLocale();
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
        <dt>{t("Checks")}</dt>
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
        {all ? t("Fewer headers") : tn(m.headers.length, "All {count} header") }
      </button>
    </>
  );
}

function BodyView({ m }: { m: Msg }) {
  useLocale();
  const [part, setPart] = useState<"html" | "text">(m.html ? "html" : "text");
  if (!m.html && !m.text) {
    return (
      <p className="subtle py-6" data-testid="inbound-body-notice">
        {m.raw_present ? t("This message has no plain-text or HTML part.") : t("Content removed by the retention policy. Metadata and events are kept.")}
      </p>
    );
  }
  // Same sandbox rules as the email preview: no scripts, remote images off.
  const csp = `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; img-src data:">`;
  return (
    <div>
      <div className="row mb-3 flex-wrap">
        <Seg label={t("Part")} value={part} onChange={setPart} options={[{ value: "html", label: t("HTML") }, { value: "text", label: t("Plain text") }]} />
        <span className="ml-auto text-xs text-fg-subtle">{t("Sandboxed. Scripts blocked; remote images off.")}</span>
      </div>
      {part === "html" && m.html ? (
        <iframe title={t("Inbound preview")} sandbox="" srcDoc={csp + m.html} className="mail-frame" data-testid="inbound-preview" />
      ) : (
        <pre className="code whitespace-pre-wrap" data-testid="inbound-text">{m.text || t("This message has no plain-text part.")}</pre>
      )}
    </div>
  );
}

function Diagnosis({ m }: { m: Msg }) {
  useLocale();
  if (!m.error) return null;
  const tail =
    m.error.code === "parse_failed"
      ? t("The message is stored byte for byte and the sender got its 202. Reprocess replays it from those bytes.")
      : t("The message is stored and parsed. Reprocess runs the route again.");
  return (
    <Notice tincture="gules" status="failed" title={t("Nothing was lost")}>
      {m.error.message} {tail}
    </Notice>
  );
}

export default function InboundMessage() {
  useLocale();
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
  const [connectOpen, setConnectOpen] = useState(false);
  const domains = useDomains();
  const addresses = useInboundAddresses();
  const createAddress = useCreateInboundAddress();

  if (msg.isError) return <ErrorState error={msg.error} retry={() => void msg.refetch()} />;
  if (!msg.data) return <Loading rows={4} />;
  const m = msg.data;
  const evs = events.data?.data ?? [];
  const s = statusOf(m.status);
  const files = m.parts.filter((p) => p.filename);
  const targetAddress = (m.recipients[0] ?? m.to[0] ?? "").toLowerCase();
  const targetDomain = targetAddress.includes("@") ? targetAddress.slice(targetAddress.lastIndexOf("@") + 1) : "";
  const matchedDomain = (domains.data?.data ?? []).find((d) => d.name.toLowerCase() === targetDomain);
  const addressRegistered = (addresses.data?.data ?? []).some((a) => a.address.toLowerCase() === targetAddress);

  const registerTargetAddress = async () => {
    if (!targetAddress) return;
    try {
      await createAddress.mutateAsync({ address: targetAddress });
      toast.success(t("Inbound address registered"), { description: targetAddress });
    } catch (err) {
      toast.error(t("Could not register address"), { description: err instanceof ApiError ? err.message : t("The request failed.") });
    }
  };

  const download = async () => {
    setDownloading(true);
    try {
      const r = await qc.fetchQuery(inboundRawQuery(project, id));
      const url = URL.createObjectURL(new Blob([r.bytes], { type: "message/rfc822" }));
      const a = Object.assign(document.createElement("a"), { href: url, download: `${id}.eml` });
      a.click();
      URL.revokeObjectURL(url);
    } catch (err) {
      toast.error(t("Download failed"), { description: err instanceof ApiError ? err.message : t("The request failed.") });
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
      toast.error(t("Download failed"), { description: err instanceof ApiError ? err.message : t("The request failed.") });
    } finally {
      setDownloadingFile(null);
    }
  };

  const run = async () => {
    try {
      const res = await reprocess.mutateAsync(id);
      if (res.status === "failed") toast.error(t("Reprocessed, still failing"), { description: t("The stored bytes fail the same way. See the timeline.") });
      else toast.success(t("Reprocessed"), { description: t("Now {status}", { status: statusOf(res.status).label.toLowerCase() }) });
    } catch (err) {
      toast.error(t("Not reprocessed"), { description: err instanceof ApiError ? err.message : t("The request failed.") });
    }
  };

  return (
    <>
      <PageHead
        eyebrow={
          <>
            <span className={`pill t-${s.tincture}`}><Mark status={m.status} label="" />{s.label}</span>
            <span className="subtle text-sm">{t("received {when}, raw message stored", { when: formatRelative(m.received_at) })}</span>
            <LiveIndicator state={streamState} testId="inbound-detail-live" />
          </>
        }
        title={m.subject || t("(no subject)")}
        sub={
          <div className="head-meta">
            <span>{t("From")} <b>{m.from}</b></span>
            <span className="hide-sm">{t("To")} <b>{m.to.join(", ")}</b></span>
          </div>
        }
        actions={
          <>
            <CurlButton path={`/v1/inbound/${m.id}`} />
            <Button variant="secondary" onClick={() => setConnectOpen(true)} data-testid="inbound-connect-action">
              <Plug />
              {t("Connect & route")}
            </Button>
            <Button variant="secondary" onClick={() => void download()} disabled={downloading || !m.raw_present} title={!m.raw_present ? t("Raw message removed by retention policy.") : undefined} data-testid="download-eml">
              <Download />
              {t("Download .eml")}
            </Button>
            {m.status === "failed" && (
              <Button onClick={() => void run()} disabled={reprocess.isPending} data-testid="reprocess">
                <RotateCw />
                {reprocess.isPending ? t("Reprocessing") : t("Reprocess")}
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
            label={t("Message views")}
            idPrefix="inbound-sections"
            value={tab}
            onChange={setTab}
            tabs={[
              { value: "parsed", label: t("Parsed") },
              { value: "raw", label: t("Raw MIME") },
              { value: "attachments", label: t("Attachments"), count: files.length },
              { value: "events", label: t("Events"), count: evs.length },
            ]}
          />
          <div role="tabpanel" id={`inbound-sections-panel-${tab}`} aria-labelledby={`inbound-sections-${tab}`}>
            {tab === "parsed" && (
              <div className="grid gap-10">
                <section>
                  <div className="section-head mb-3">
                    <h2 className="text-lg">{t("Structure")}</h2>
                    <span className="meta">{tn(m.parts.length, "{count} part")}{m.error?.part ? t(", the failing one marked") : ""}</span>
                  </div>
                  <Structure m={m} />
                </section>
                <section>
                  <div className="section-head mb-3"><h2 className="text-lg">{t("Body")}</h2></div>
                  <BodyView m={m} />
                </section>
                <section>
                  <div className="section-head mb-2"><h2 className="text-lg">{t("Headers")}</h2></div>
                  <Headers m={m} />
                </section>
              </div>
            )}
            {tab === "raw" && (raw.isError ? <ErrorState error={raw.error} retry={() => void raw.refetch()} /> : raw.data ? <RawView raw={raw.data} failingPart={m.error?.part ?? null} expected={m.sha256} /> : <Loading rows={6} />)}
            {tab === "attachments" &&
              (files.length === 0 ? (
                <p className="subtle py-6">{t("This message has no attachments.")}</p>
              ) : (
                <>
                  <table className="table table-plain table-stack" aria-label={t("Attachments")}>
                    <thead><tr><th scope="col">{t("File")}</th><th scope="col">{t("Type")}</th><th scope="col" className="num">{t("Size")}</th><th scope="col"><span className="sr-only">{t("Download")}</span></th></tr></thead>
                    <tbody>
                      {files.map((f) => (
                        <tr key={f.path}>
                          <td className="break-all">{f.filename}</td>
                          <td className="mono subtle whitespace-nowrap" data-sm="hide">{f.content_type}</td>
                          <td className="num whitespace-nowrap" data-sm="hide">{formatBytes(f.size_bytes)}</td>
                          <td className="num whitespace-nowrap">
                            <Button variant="ghost" size="sm" disabled={!m.raw_present || downloadingFile !== null} onClick={() => void downloadFile(f.path, f.filename ?? f.path)}>
                              <Download />{downloadingFile === f.path ? t("Saving") : t("Download")}
                            </Button>
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                  {!m.raw_present && <p className="subtle mt-3 text-sm">{t("The stored message was removed by the retention sweeper, so its attachments can no longer be downloaded.")}</p>}
                </>
              ))}
            {tab === "events" && (events.isError ? <ErrorState error={events.error} retry={() => void events.refetch()} /> : events.data ? <Timeline events={evs} /> : <Loading />)}
          </div>
        </div>
        <aside className="card card-sunken" aria-label={t("Details")}>
          <div className="card-head"><h2>{t("Details")}</h2></div>
          <dl className="dl">
            <dt>{t("ID")}</dt>
            <dd><span className="mono trunc">{m.id}</span><CopyButton value={m.id} label={t("Copy id")} /></dd>
            <dt>{t("Received")}</dt>
            <dd className="tabular">{formatDateTime(m.received_at)}</dd>
            <dt>{t("Source")}</dt>
            <dd>{m.source}</dd>
            {m.processed_at && (<><dt>{t("Processed")}</dt><dd className="tabular">{formatDateTime(m.processed_at)}</dd></>)}
            <dt>{t("Size")}</dt>
            <dd>{formatBytes(m.size_bytes)}{files.length > 0 ? t(", {files}", { files: tn(files.length, "{count} file") }) : ""}</dd>
            {m.pusher_api_key_id && (<><dt>{t("Pusher")}</dt><dd>{m.pusher_api_key_name ? <span className="trunc">{m.pusher_api_key_name}</span> : <span className="mono trunc">{m.pusher_api_key_id}</span>}<CopyButton value={m.pusher_api_key_id} label={t("Copy pusher API key id")} /></dd></>)}
            <dt>{t("Route")}</dt>
            <dd>
              {m.route ?? (
                <button type="button" className="link text-left" onClick={() => setConnectOpen(true)}>
                  {t("Set up route")}
                </button>
              )}
            </dd>
            <dt>{t("Raw retention")}</dt>
            <dd className="tabular">{formatRetention(m.raw_retention_days, m.raw_present)}</dd>
            <dt>{t("Checks")}</dt>
            <dd>
              <Status status={m.auth.spf === "pass" && m.auth.dkim === "pass" && m.auth.dmarc === "pass" ? "pass" : "softfail"}>
                {m.auth.spf === "pass" && m.auth.dkim === "pass" && m.auth.dmarc === "pass" ? t("All passed") : t("See headers")}
              </Status>
            </dd>
            <dt>{t("SHA-256")}</dt>
            <dd><span className="mono trunc">{m.sha256}</span><CopyButton value={m.sha256} label={t("Copy hash")} /></dd>
            {allFields && m.duplicate_of && (
              <>
                <dt>{t("Duplicate of")}</dt>
                <dd><span className="mono trunc">{m.duplicate_of}</span><CopyButton value={m.duplicate_of} label={t("Copy canonical id")} /></dd>
              </>
            )}
            {allFields && (
              <>
                <dt>{t("Envelope recipients")}</dt>
                <dd title={m.recipients.join(", ")}>{m.recipients.join(", ")}</dd>
                <dt>{t("Message-ID")}</dt>
                <dd><span className="mono trunc">{m.message_id}</span><CopyButton value={m.message_id} label={t("Copy message id")} /></dd>
                {m.pusher_ip && (
                  <>
                    <dt>{t("Pusher IP")}</dt>
                    <dd><span className="mono trunc">{m.pusher_ip}</span><CopyButton value={m.pusher_ip} label={t("Copy pusher IP")} /></dd>
                  </>
                )}
              </>
            )}
          </dl>
          <button type="button" className="more" onClick={() => setAllFields((v) => !v)} aria-expanded={allFields} data-testid="inbound-all-fields">
            {allFields ? t("Fewer fields") : t("All fields")}
          </button>
        </aside>
      </div>
      <Dialog open={connectOpen} onOpenChange={setConnectOpen}>
        <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-lg" data-testid="inbound-connect-dialog">
          <DialogHeader>
            <DialogTitle className="text-lg font-semibold">{t("Connect & route this email")}</DialogTitle>
            <DialogDescription>
              {targetAddress
                ? t("Turn {address} into a managed inbound address, verify its domain, and route future messages to a webhook or mailbox.", { address: targetAddress })
                : t("Connect this message's recipient address to a domain, route, or webhook.")}
            </DialogDescription>
          </DialogHeader>
          <div className="grid gap-3">
            {targetAddress && (
              <div className="card flex flex-wrap items-center justify-between gap-2 p-3">
                <div className="min-w-0">
                  <div className="text-xs text-fg-subtle">{t("Recipient address")}</div>
                  <div className="mono text-sm break-all">{targetAddress}</div>
                </div>
                <Button
                  size="sm"
                  disabled={addressRegistered || createAddress.isPending}
                  onClick={() => void registerTargetAddress()}
                  data-testid="inbound-connect-register"
                >
                  {addressRegistered ? t("Registered") : createAddress.isPending ? t("Registering") : t("Register address")}
                </Button>
              </div>
            )}
            <div className="flex flex-wrap gap-2">
              <Link className="link text-sm" to={`/p/${project}/routes?new=1${targetAddress ? `&recipient=${encodeURIComponent(targetAddress)}` : ""}`} onClick={() => setConnectOpen(false)}>
                {t("Create routing rule")}
              </Link>
              <Link className="link text-sm" to={matchedDomain ? `/p/${project}/domains/${matchedDomain.id}` : `/p/${project}/setup?role=receiving${targetDomain ? `&domainName=${encodeURIComponent(targetDomain)}` : ""}`} onClick={() => setConnectOpen(false)}>
                {matchedDomain ? t("Verify domain & MX") : t("Add receiving domain")}
              </Link>
              <Link className="link text-sm" to={`/p/${project}/providers?tab=inbound`} onClick={() => setConnectOpen(false)}>
                {t("Inbound sources")}
              </Link>
              <Link className="link text-sm" to={`/p/${project}/webhooks?new=1`} onClick={() => setConnectOpen(false)}>
                {t("Add webhook")}
              </Link>
            </div>
          </div>
          <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
            <Button variant="secondary" onClick={() => setConnectOpen(false)}>{t("Close")}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
