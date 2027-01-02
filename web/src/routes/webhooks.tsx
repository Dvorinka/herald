import { Clock, KeyRound, Plus, RotateCw, Send, Trash2 } from "lucide-react";
import { Fragment, useEffect, useState, type ReactNode } from "react";
import { DateTimeField } from "@/components/ui/date-time-field";
import { Select } from "@/components/ui/select";
import { Link, Navigate, useNavigate, useParams, useSearchParams } from "react-router";
import { toast } from "sonner";

import { ApiError, type Schemas } from "@/api/client";
import { useBulkReplayDeliveries, useCreateWebhook, useDeleteWebhook, useDeliveries, useReplayDelivery, useRotateWebhookSecret, useTestWebhook, useUpdateWebhook, useWebhookDelivery, useWebhookEndpoints } from "@/api/queries/webhooks";
import { CopyButton } from "@/components/brand/copy-button";
import { Swatch, TickStrip } from "@/components/brand/devices";
import { Kbd, Mark } from "@/components/brand/marks";
import { CurlButton, Empty, ErrorState, Loading, PageHead, Seg, Tabs } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { formatCountdown, formatHour, formatNumber, formatPercent, formatTime } from "@/lib/format";
import { intlLocale, t, tn, useLocale } from "@/lib/i18n";
import { useListKeys } from "@/lib/keyboard";
import { useNow } from "@/lib/now";
import { useProject } from "@/lib/project";
import { statusOf, type Tincture } from "@/lib/status";

type Endpoint = Schemas["WebhookEndpoint"];
type Delivery = Schemas["WebhookDelivery"];

const DAY = 86_400_000;
const SLOT = 15 * 60_000;
const ok = (code: number | null | undefined) => code != null && code >= 200 && code < 300;
const due = (iso: string, now: number) => (new Date(iso).getTime() <= now ? t("due now") : t("in {when}", { when: formatCountdown(iso, now) }));
const dur = (n: number) => (n >= 1000 ? `${new Intl.NumberFormat(intlLocale(), { maximumFractionDigits: n >= 10_000 ? 0 : 1 }).format(n / 1000)} s` : `${formatNumber(n)} ms`);

/** The disable window as day cells, each filled by how much of it has burned. */
export function fuseDays(since: string, until: string, now: number) {
  const start = new Date(since).getTime();
  const end = new Date(until).getTime();
  const days = Math.max(1, Math.ceil((end - start) / DAY));
  return Array.from({ length: days }, (_, i) => ({
    label: new Date(start + i * DAY).toLocaleDateString(intlLocale(), { weekday: "short", day: "numeric" }),
    used: Math.min(1, Math.max(0, (now - start - i * DAY) / DAY)),
  }));
}

/** 96 fifteen-minute slots: red if anything in it is still failing, green if it all got through. */
export function slots(deliveries: Delivery[], now: number) {
  const out: { key: string; tincture: Tincture | "none"; title: string }[] = [];
  for (let i = 95; i >= 0; i--) {
    const from = now - (i + 1) * SLOT;
    const inSlot = deliveries.filter((d) => {
      const at = new Date(d.created_at).getTime();
      return at > from && at <= from + SLOT;
    });
    const failing = inSlot.filter((d) => d.status !== "delivered").length;
    out.push({
      key: String(i),
      tincture: inSlot.length === 0 ? "none" : failing > 0 ? "gules" : "vert",
      title: `${formatHour(new Date(from).toISOString())}: ${inSlot.length === 0 ? t("nothing to send") : `${formatNumber(inSlot.length - failing)} ${t("delivered")}${failing ? t(", {count} failing", { count: formatNumber(failing) }) : ""}`}`,
    });
  }
  return out;
}

/** The email or message a delivery is about, read from the signed body. */
function subjectOf(d: Delivery): { kind: "emails" | "inbound"; id: string } | null {
  try {
    const body: unknown = JSON.parse(d.request_body);
    if (typeof body !== "object" || body === null || !("data" in body)) return null;
    const data = body.data;
    if (typeof data !== "object" || data === null) return null;
    if ("subject_type" in data && "subject_id" in data && typeof data.subject_id === "string") {
      if (data.subject_type === "email") return { kind: "emails", id: data.subject_id };
      if (data.subject_type === "inbound") return { kind: "inbound", id: data.subject_id };
    }
    if ("email_id" in data && typeof data.email_id === "string") return { kind: "emails", id: data.email_id };
    if ("inbound_id" in data && typeof data.inbound_id === "string") return { kind: "inbound", id: data.inbound_id };
  } catch {
    // not JSON: show the event id only
  }
  return null;
}

function Countdown({ ep }: { ep: Endpoint }) {
  useLocale();
  const now = useNow(60_000);
  if (!ep.failing_since || !ep.disable_at) return null;
  const left = formatCountdown(ep.disable_at, now);
  const days = fuseDays(ep.failing_since, ep.disable_at, now);
  const date = new Date(ep.disable_at).toLocaleDateString(intlLocale(), { month: "short", day: "numeric" });
  return (
    <div className="notice t-or" data-testid="fuse-notice">
      <div className="countdown">
        <div>
          <div className="title"><Mark status="failing" label="" />{t("herald will switch this endpoint off on {date}", { date })}</div>
          <p className="text mt-2">
            {t("It keeps retrying on schedule until then and drops nothing. Fix the endpoint and the ")}{tn(ep.waiting ?? 0, "{count} waiting delivery goes out on their next attempt")}{t(", or replay one now.")}
          </p>
        </div>
        <div className="clock">
          <div className="figure">{left.split(" ").map((part) => <Fragment key={part}>{part.slice(0, -1)}<small>{part.slice(-1)}</small></Fragment>)}</div>
          <div className="figure-l">{t("left to fix it")}</div>
        </div>
        <div className="fuse t-or" role="img" aria-label={tn(days.length, "{count} day disable window, {left} left", { left })}>
          <div className="days" style={{ gridTemplateColumns: `repeat(${days.length}, minmax(0, 1fr)) auto` }}>
            {days.map((x) => <span key={x.label} className="day"><i style={{ width: `${x.used * 100}%` }} /></span>)}
            <span className="end">{t("Off")}</span>
          </div>
          <div className="labels" style={{ gridTemplateColumns: `repeat(${days.length}, minmax(0, 1fr)) auto` }}>
            {days.map((x) => <span key={x.label}>{x.label}</span>)}
            <span>{t("Off")}</span>
          </div>
        </div>
      </div>
    </div>
  );
}

function Strip({ ep, deliveries }: { ep: Endpoint; deliveries: Delivery[] }) {
  useLocale();
  const now = useNow(60_000);
  const recent = deliveries.filter((d) => now - new Date(d.created_at).getTime() < DAY);
  const ticks = slots(recent, now);
  const delivered = recent.filter((d) => d.status === "delivered").length;
  const lastOk = deliveries.flatMap((d) => d.attempts).filter((a) => ok(a.status_code)).map((a) => a.at).toSorted().at(-1);
  const axis = [0, 6, 12, 18].map((h) => formatHour(new Date(now - DAY + h * 3_600_000).toISOString()));
  return (
    <section className="section strip" aria-labelledby="h-24">
      <div className="section-head"><h2 id="h-24">{t("Last 24 hours")}</h2><span className="meta">{t("each mark is 15 minutes")}</span></div>
      <TickStrip ticks={ticks} label={t("Deliveries per 15 minutes: {delivered} of {total} delivered", { delivered: formatNumber(delivered), total: formatNumber(recent.length) })} />
      <div className="strip-axis">{axis.map((a) => <span key={a}>{a}</span>)}<span>{t("Now")}</span></div>
      <div className="legend mt-5">
        <span><Swatch tincture="vert" />{t("Delivered")} <b>{recent.length ? `${formatPercent(delivered / recent.length)}%` : "-"}</b></span>
        {(ep.waiting ?? 0) > 0 && <span><Swatch tincture="gules" />{t("Failing")} <b>{formatNumber(ep.waiting ?? 0)}</b> {t("waiting to retry")}</span>}
        <span><i className="swatch" style={{ background: "var(--bg-selected)" }} />{t("Nothing to send")}</span>
        {lastOk && <span>{t("Last success")} <b>{formatTime(lastOk)}</b></span>}
      </div>
    </section>
  );
}

const gap = (ms: number) => (ms < 60_000 ? `+${Math.round(ms / 1000)} s` : ms < 3_600_000 ? `+${Math.round(ms / 60_000)} m` : `+${Math.round(ms / 3_600_000)} h`);

function Ladder({ d, now }: { d: Delivery; now: number }) {
  useLocale();
  const max = d.max_attempts ?? 8;
  return (
    <ol className="ladder" style={{ gridTemplateColumns: `repeat(${max}, minmax(0, 1fr))` }} aria-label={t("Attempts, {done} of {max} used", { done: formatNumber(d.attempts.length), max: formatNumber(max) })}>
      {Array.from({ length: max }, (_, i) => {
        const a = d.attempts[i];
        const isNext = !a && i === d.attempts.length && d.next_attempt_at;
        const prev = d.attempts[i - 1];
        const cls = a ? (ok(a.status_code) ? "good" : "") : isNext ? "next" : "later";
        const when = a ? (i === 0 ? formatTime(a.at) : prev ? gap(new Date(a.at).getTime() - new Date(prev.at).getTime()) : "") : isNext && d.next_attempt_at ? due(d.next_attempt_at, now) : "";
        return (
          <li key={i} className={cls}>
            <span className="node"><Mark status={a ? (ok(a.status_code) ? "delivered" : "failed") : isNext ? "next" : "neutral"} label={a ? t("Attempt {index}: {code}", { index: i + 1, code: a.status_code ?? t("no answer") }) : isNext ? t("Next attempt") : t("Not used")} /></span>
            <span className="n">{i + 1}</span>
            <span className="w" title={a?.at}>{when}</span>
          </li>
        );
      })}
    </ol>
  );
}

function Inspector({ d }: { d: Delivery }) {
  useLocale();
  const project = useProject();
  const replay = useReplayDelivery();
  const now = useNow(1000);
  const [tab, setTab] = useState<"response" | "request">("response");
  const last = d.attempts.at(-1);
  const subject = subjectOf(d);
  const s = statusOf(d.status);
  const go = () =>
    replay.mutate(d.id, {
      onSuccess: (r) => {
        const a = r.attempts.at(-1);
        if (r.status === "delivered") toast.success(t("Replayed and delivered"), { description: t("{code} in {duration}", { code: a?.status_code ?? "", duration: dur(a?.duration_ms ?? 0) }) });
        else toast.error(t("Replayed, still failing"), { description: a?.error ?? t("HTTP {code}", { code: a?.status_code ?? t("no answer") }) });
      },
      onError: (err) => toast.error(t("Not replayed"), { description: err instanceof ApiError ? err.message : t("The request failed.") }),
    });
  return (
    <section className="card insp" aria-label={t("Delivery inspector")} data-testid="inspector">
      <div className="t"><Mark status={d.status} label={s.label} /><span className="mono text-[15px]">{d.event_type}</span></div>
      <div className="s">
        {subject ? <>{t("For")} <Link className="link" to={`/p/${project}/${subject.kind}/${subject.id}`}>{subject.id}</Link>{t(", event ")}<span className="mono">{d.event_id}</span></> : <>{t("event")} <span className="mono">{d.event_id}</span></>}
      </div>
      <Ladder d={d} now={now} />
      <div className="nextline">
        <Clock size={16} />
        {d.next_attempt_at ? (
          <span>{t("Attempt {index} at {when}", { index: formatNumber(d.attempts.length + 1), when: formatTime(d.next_attempt_at) })}, {due(d.next_attempt_at, now)}</span>
        ) : d.status === "delivered" ? (
          <span>{t("Delivered on attempt")} <b>{formatNumber(d.attempts.length)}</b></span>
        ) : (
          <span>{t("No more attempts scheduled")}</span>
        )}
        <Button variant="secondary" size="sm" className="ml-auto" onClick={go} disabled={replay.isPending} data-testid="replay">
          <RotateCw className={replay.isPending ? "animate-spin" : ""} />
          {replay.isPending ? t("Replaying") : d.status === "delivered" ? t("Replay") : t("Replay now")}
        </Button>
      </div>
      <Tabs label={t("Attempt {count}", { count: formatNumber(d.attempts.length) })} idPrefix="webhook-attempt" value={tab} onChange={setTab} tabs={[{ value: "response", label: t("Response") }, { value: "request", label: t("Request") }]} />
      <div role="tabpanel" id={`webhook-attempt-panel-${tab}`} aria-labelledby={`webhook-attempt-${tab}`}>
        {tab === "response" ? (
          <>
            <dl className="kv">
              <dt>{t("status")}</dt>
              <dd>{last ? `${last.error ?? last.status_code ?? t("no answer")}, ${dur(last.duration_ms)}` : t("not attempted yet")}</dd>
            </dl>
            <pre className="code">{d.response_body ?? t("No response body.")}</pre>
          </>
        ) : (
          <>
            <dl className="kv">
              <dt>{t("event")}</dt><dd>{d.event_id}</dd>
              <dt>{t("created")}</dt><dd>{d.created_at}</dd>
              <dt>{t("updated")}</dt><dd>{d.updated_at}</dd>
            </dl>
            <pre className="code">{d.request_body}</pre>
          </>
        )}
      </div>
    </section>
  );
}

const EVENT_PRESETS = ["email.*", "email.delivered", "email.bounced", "email.complained", "inbound.*", "inbound.received", "domain.*", "sms.*", "voice.*", "push.*", "webhook.test"];
const INBOUND_INCLUDE_OPTIONS = ["parsed", "attachments", "raw"] as const;
type InboundIncludeOption = (typeof INBOUND_INCLUDE_OPTIONS)[number];
const PAYLOAD_FORMATS = ["herald", "slack", "discord", "teams", "pagerduty"] as const;
type PayloadFormat = (typeof PAYLOAD_FORMATS)[number];
const isPayloadFormat = (v: string): v is PayloadFormat => PAYLOAD_FORMATS.some((f) => f === v);

const BULK_REPLAY_STATUSES = ["failed", "retrying", "delivered", "pending"] as const;

const selectCls = "h-10 w-full min-w-0 rounded-md border border-border-strong bg-bg px-3 text-md text-fg transition-[border-color] duration-[120ms] outline-none focus-visible:border-fg disabled:cursor-not-allowed disabled:opacity-50";

/** Bulk replay by filter: a dry-run preview counts the matches first (ui.md 3.7/4.4), then the replay resets the oldest 100 to pending. */
function BulkReplayDialog({ ep, open, onOpenChange }: { ep: Endpoint; open: boolean; onOpenChange: (v: boolean) => void }) {
  useLocale();
  const preview = useBulkReplayDeliveries();
  const replay = useBulkReplayDeliveries();
  const [status, setStatus] = useState("failed");
  const [since, setSince] = useState("");
  const filterBody = (dryRun: boolean): Schemas["BulkWebhookReplayRequest"] => {
    // SAFETY: the select below only offers these four statuses plus "" (any), so a non-empty value is a valid BulkWebhookReplayRequest status.
    const st = BULK_REPLAY_STATUSES.find((s) => s === status);
    return {
      ...(st ? { status: st } : {}),
      ...(since ? { after: new Date(since).toISOString() } : {}),
      dry_run: dryRun,
    };
  };
  const previewMutate = preview.mutate;
  useEffect(() => {
    if (!open) return;
    // SAFETY: as in filterBody, the select only offers the four statuses plus "" (any).
    const st = BULK_REPLAY_STATUSES.find((s) => s === status);
    previewMutate({
      id: ep.id,
      body: {
        ...(st ? { status: st } : {}),
        ...(since ? { after: new Date(since).toISOString() } : {}),
        dry_run: true,
      },
    });
  }, [open, status, since, previewMutate, ep.id]);
  const matched = preview.data?.matched ?? 0;
  const run = () =>
    replay.mutate(
      { id: ep.id, body: filterBody(false) },
      {
        onSuccess: (r) => {
          toast.success(tn(r.replayed, "Replayed {count} delivery"), {
            description: r.truncated ? t("{matched} matched in all - run it again to drain the rest.", { matched: formatNumber(r.matched) }) : undefined,
          });
          onOpenChange(false);
        },
        onError: (err) => toast.error(t("Not replayed"), { description: err instanceof ApiError ? err.message : t("The request failed.") }),
      },
    );
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Replay deliveries")}</DialogTitle>
          <DialogDescription>
            {t("Matching deliveries to this endpoint go back to pending and are sent again, oldest first, up to 100 at a time. Your app dedupes on webhook-id.")}
          </DialogDescription>
        </DialogHeader>
        <div className="grid gap-4">
          <div className="field">
            <Label htmlFor="bulk-replay-status">{t("Status")}</Label>
            <Select id="bulk-replay-status" className={selectCls} value={status} onChange={(e) => setStatus(e.target.value)} data-testid="bulk-replay-status">
              <option value="failed">{t("Failed")}</option>
              <option value="retrying">{t("Retrying")}</option>
              <option value="delivered">{t("Delivered")}</option>
              <option value="pending">{t("Pending")}</option>
              <option value="">{t("Any status")}</option>
            </Select>
          </div>
          <div className="field">
            <Label htmlFor="bulk-replay-since">{t("Created since")} <span className="subtle">{t("(optional)")}</span></Label>
            <DateTimeField id="bulk-replay-since" value={since} onChange={(e) => setSince(e.target.value)} data-testid="bulk-replay-since" />
          </div>
          <p className="text-sm subtle" role="status" data-testid="bulk-replay-preview">
            {preview.isPending
              ? t("Counting matching deliveries…")
              : preview.isError
                ? preview.error instanceof ApiError
                  ? preview.error.message
                  : t("Could not count matching deliveries.")
                : matched === 0
                  ? t("No deliveries match.")
                  : `${tn(matched, "{count} delivery matches")}${preview.data?.truncated ? t(" - the oldest 100 replay now; run it again for the rest.") : "."}`}
          </p>
        </div>
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={() => onOpenChange(false)}>{t("Cancel")}</Button>
          <Button onClick={run} disabled={replay.isPending || preview.isPending || matched === 0} data-testid="bulk-replay-confirm">
            <RotateCw className={replay.isPending ? "animate-spin" : ""} />
            {replay.isPending ? t("Replaying") : t("Replay deliveries")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** Create/edit form for a webhook endpoint. Event filters are preset globs, one per line of the catalog. */
function EndpointForm({ initial, onDone }: { initial?: Endpoint; onDone: (secret?: string) => void }) {
  useLocale();
  const create = useCreateWebhook();
  const update = useUpdateWebhook();
  const [url, setUrl] = useState(initial?.url ?? "");
  const [description, setDescription] = useState(initial?.description ?? "");
  const [events, setEvents] = useState<string[]>(initial?.events ?? ["email.*"]);
  const [inboundInclude, setInboundInclude] = useState<InboundIncludeOption[]>(() =>
    (initial?.inbound_include ?? []).filter((x): x is InboundIncludeOption => INBOUND_INCLUDE_OPTIONS.includes(x)),
  );
  const [payloadFormat, setPayloadFormat] = useState<PayloadFormat>(() =>
    initial?.payload_format && isPayloadFormat(initial.payload_format) ? initial.payload_format : "herald",
  );
  const [headerRows, setHeaderRows] = useState<{ id: number; name: string; value: string }[]>([]);
  const [nextRowId, setNextRowId] = useState(1);
  const [clearHeaders, setClearHeaders] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const toggle = (e: string) => setEvents((cur) => (cur.includes(e) ? cur.filter((x) => x !== e) : [...cur, e]));
  const toggleInclude = (item: InboundIncludeOption) =>
    setInboundInclude((cur) => (cur.includes(item) ? cur.filter((x) => x !== item) : [...cur, item]));
  const wantsInbound = events.some((e) => e === "*" || e.startsWith("inbound."));
  const addHeaderRow = () => {
    if (headerRows.length >= 20) return;
    setClearHeaders(false);
    setHeaderRows((cur) => [...cur, { id: nextRowId, name: "", value: "" }]);
    setNextRowId((n) => n + 1);
  };
  const submit = (ev: React.FormEvent) => {
    ev.preventDefault();
    setError(null);
    if (!/^https?:\/\//.test(url.trim())) return setError(t("Enter a public http(s) URL."));
    if (events.length === 0) return setError(t("Pick at least one event."));
    const entries = headerRows
      .map((row) => [row.name.trim(), row.value] as const)
      .filter(([name]) => name.length > 0);
    const customHeadersObj = entries.length > 0 ? Object.fromEntries(entries) : undefined;
    const fail = (err: unknown) => setError(err instanceof ApiError ? err.message : t("The request failed."));
    if (initial) {
      update.mutate(
        {
          id: initial.id,
          body: {
            url: url.trim(),
            description: description.trim(),
            events,
            inbound_include: inboundInclude,
            payload_format: payloadFormat,
            ...(clearHeaders ? { custom_headers: {} } : customHeadersObj ? { custom_headers: customHeadersObj } : {}),
          },
        },
        { onSuccess: () => { toast.success(t("Endpoint updated")); onDone(); }, onError: fail },
      );
    } else {
      create.mutate(
        {
          url: url.trim(),
          description: description.trim(),
          events,
          inbound_include: wantsInbound ? inboundInclude : [],
          payload_format: payloadFormat,
          ...(customHeadersObj ? { custom_headers: customHeadersObj } : {}),
        },
        { onSuccess: (r) => { toast.success(t("Endpoint created")); onDone(r.secret); }, onError: fail },
      );
    }
  };
  const busy = create.isPending || update.isPending;
  const existingHeaderNames = initial?.custom_header_names ?? [];
  return (
    <form onSubmit={submit} className="card grid gap-4 p-5" data-testid="endpoint-form">
      <div className="field">
        <Label htmlFor="ep-url">{t("URL")}</Label>
        <Input id="ep-url" type="url" required value={url} onChange={(e) => setUrl(e.target.value)} placeholder="https://your-app.example.com/herald/webhooks" data-testid="endpoint-url" />
      </div>
      <div className="field">
        <Label htmlFor="ep-desc">{t("Description")} <span className="subtle">{t("(optional)")}</span></Label>
        <Input id="ep-desc" value={description} onChange={(e) => setDescription(e.target.value)} maxLength={1024} placeholder="Production events" data-testid="endpoint-description" />
      </div>
      <div className="field">
        <Label htmlFor="ep-format">{t("Payload format")}</Label>
        <Select
          id="ep-format"
          className={selectCls}
          value={payloadFormat}
          onChange={(e) => {
            if (isPayloadFormat(e.target.value)) setPayloadFormat(e.target.value);
          }}
          data-testid="endpoint-payload-format"
        >
          <option value="herald">{t("Herald JSON (default)")}</option>
          <option value="slack">{t("Slack webhook")}</option>
          <option value="discord">{t("Discord webhook")}</option>
          <option value="teams">{t("Microsoft Teams")}</option>
          <option value="pagerduty">{t("PagerDuty Events v2")}</option>
        </Select>
        <p className="field-help">{t("Signatures are computed over the formatted payload bytes actually posted.")}</p>
      </div>
      <fieldset className="grid gap-2">
        <legend className="text-sm font-medium">{t("Custom headers")} <span className="subtle">{t("(write-only, max 20)")}</span></legend>
        {existingHeaderNames.length > 0 && !clearHeaders && (
          <div className="flex flex-wrap items-center gap-2 text-xs">
            <span className="subtle">{t("Stored headers:")}</span>
            {existingHeaderNames.map((n) => <span key={n} className="tag mono">{n}</span>)}
          </div>
        )}
        {initial && existingHeaderNames.length > 0 && (
          <div className="flex items-center gap-2 text-sm">
            <Checkbox
              id="ep-clear-headers"
              checked={clearHeaders}
              onCheckedChange={(v) => {
                const checked = v === true;
                setClearHeaders(checked);
                if (checked) setHeaderRows([]);
              }}
              data-testid="endpoint-clear-headers"
            />
            <label htmlFor="ep-clear-headers" className="cursor-pointer">{t("Clear stored custom headers")}</label>
          </div>
        )}
        {!clearHeaders && headerRows.map((row) => (
          <div key={row.id} className="grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto] gap-2">
            <Input
              aria-label={t("Header name")}
              placeholder="X-Connector-Token"
              value={row.name}
              onChange={(e) => setHeaderRows((cur) => cur.map((r) => (r.id === row.id ? { ...r, name: e.target.value } : r)))}
              data-testid="endpoint-header-name"
            />
            <Input
              aria-label={t("Header value")}
              type="password"
              autoComplete="off"
              placeholder={t("Value (sealed at rest)")}
              value={row.value}
              onChange={(e) => setHeaderRows((cur) => cur.map((r) => (r.id === row.id ? { ...r, value: e.target.value } : r)))}
              data-testid="endpoint-header-value"
            />
            <Button type="button" variant="secondary" size="sm" onClick={() => setHeaderRows((cur) => cur.filter((r) => r.id !== row.id))}>
              {t("Remove")}
            </Button>
          </div>
        ))}
        <div>
          <Button type="button" variant="secondary" size="sm" onClick={addHeaderRow} disabled={headerRows.length >= 20} data-testid="endpoint-add-header">
            <Plus />{t("Add header")}
          </Button>
        </div>
        <p className="field-help">{t("Values are encrypted at rest and never returned. Entering new headers replaces the stored set; leave empty to keep existing headers.")}</p>
      </fieldset>
      <fieldset className="grid gap-2">
        <legend className="text-sm font-medium">{t("Events")}</legend>
        {EVENT_PRESETS.map((e) => (
          <div key={e} className="flex items-center gap-2 text-sm">
            <Checkbox id={`endpoint-event-${e}`} checked={events.includes(e)} onCheckedChange={() => toggle(e)} data-testid={`endpoint-event-${e}`} />
            <label htmlFor={`endpoint-event-${e}`} className="mono cursor-pointer">{e}</label>
          </div>
        ))}
        {initial && initial.events.filter((e) => !EVENT_PRESETS.includes(e)).map((e) => (
          <div key={e} className="flex items-center gap-2 text-sm">
            <Checkbox id={`endpoint-event-custom-${e}`} checked={events.includes(e)} onCheckedChange={() => toggle(e)} />
            <label htmlFor={`endpoint-event-custom-${e}`} className="mono cursor-pointer">{e}</label>
          </div>
        ))}
      </fieldset>
      {wantsInbound && (
        <fieldset className="grid gap-2" data-testid="endpoint-inbound-include">
          <legend className="text-sm font-medium">{t("Inbound payload sections")}</legend>
          {INBOUND_INCLUDE_OPTIONS.map((item) => (
            <div key={item} className="flex items-center gap-2 text-sm">
              <Checkbox id={`endpoint-inbound-include-${item}`} checked={inboundInclude.includes(item)} onCheckedChange={() => toggleInclude(item)} data-testid={`endpoint-inbound-include-${item}`} />
              <label htmlFor={`endpoint-inbound-include-${item}`} className="mono cursor-pointer">{item}</label>
            </div>
          ))}
          <p className="field-help">
            {t("Leave unchecked and fetch GET /v1/inbound/{id}/raw with an inbound:read API key for lossless raw MIME.")}
          </p>
        </fieldset>
      )}
      {error && <p className="text-sm" role="alert" data-testid="endpoint-error">{error}</p>}
      <div><Button type="submit" disabled={busy} data-testid="endpoint-save">{busy ? t("Saving") : initial ? t("Save changes") : t("Create endpoint")}</Button></div>
    </form>
  );
}

/** A signing secret is shown exactly once, at creation or rotation. */
function SecretNotice({ secret }: { secret: string }) {
  useLocale();
  return (
    <div className="notice t-or" role="alert" data-testid="secret-notice">
      <div className="title"><KeyRound size={16} /> {t("Signing secret - copy it now, it will not be shown again")}</div>
      <div className="mt-2 flex items-center gap-2">
        <pre className="code min-w-0 flex-1 break-all">{secret}</pre>
        <CopyButton value={secret} label={t("Copy signing secret")} />
      </div>
      <p className="subtle mt-2">{t("Verify Standard Webhooks signatures with this secret. After a rotation the old secret keeps verifying for 24 hours.")}</p>
    </div>
  );
}

function EndpointView({ ep, switcher }: { ep: Endpoint; switcher: ReactNode }) {
  useLocale();
  const deliveries = useDeliveries(ep.id);
  const test = useTestWebhook();
  const [params, setParams] = useSearchParams();
  const [filter, setFilter] = useState<"all" | "failed">(ep.status === "failing" ? "failed" : "all");
  const [editing, setEditing] = useState(false);
  const [bulkReplay, setBulkReplay] = useState(false);
  const [secret, setSecret] = useState<string | null>(null);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const rotate = useRotateWebhookSecret();
  const remove = useDeleteWebhook();
  const project = useProject();
  const navigate = useNavigate();
  const rotateSecret = () =>
    rotate.mutate(ep.id, {
      onSuccess: (r) => setSecret(r.secret),
      onError: (err) => toast.error(t("Secret not rotated"), { description: err instanceof ApiError ? err.message : t("The request failed.") }),
    });
  const deleteEndpoint = () =>
    remove.mutate(ep.id, {
      onSuccess: () => { toast.success(t("Endpoint deleted")); void navigate(`/p/${project}/webhooks`); },
      onError: (err) => toast.error(t("Not deleted"), { description: err instanceof ApiError ? err.message : t("The request failed.") }),
    });
  const list = deliveries.data?.data ?? [];
  const rows = filter === "failed" ? list.filter((d) => d.status !== "delivered") : list;
  // Deep links (?d=, e.g. from the Event log inspector) can point past the
  // newest-200 list loaded above; fetch that one delivery by id instead of
  // silently selecting the first row. A still-loading, 404, or
  // other-endpoint result falls back to the first row, as before.
  const exact = useWebhookDelivery(
    params.get("d") ?? "",
    deliveries.data !== undefined && !list.some((d) => d.id === params.get("d")),
  );
  const selected = list.find((d) => d.id === params.get("d")) ?? (exact.data?.endpoint_id === ep.id ? exact.data : undefined) ?? rows[0];
  const s = statusOf(ep.status);
  const shownDeliveries = rows.slice(0, 50);
  const selIdx = Math.max(0, shownDeliveries.findIndex((d) => d.id === selected?.id));

  // J/K move the inspector selection (?d=); R refreshes the delivery log.
  // Replay stays a button click: a stray R must not redeliver mail.
  useListKeys({
    sel: selIdx,
    count: shownDeliveries.length,
    onSel: (next) => {
      const row = shownDeliveries[next];
      if (row) setParams({ d: row.id }, { replace: true });
    },
    onRefresh: () => void deliveries.refetch(),
    copyId: selected?.id,
  });
  const sendTest = () =>
    test.mutate(ep.id, {
      onSuccess: (d) => {
        const a = d.attempts.at(-1);
        if (d.status === "delivered") toast.success(t("Test event delivered"), { description: t("{code} in {duration}", { code: a?.status_code ?? "", duration: dur(a?.duration_ms ?? 0) }) });
        else toast.error(t("Test event failed"), { description: a?.error ?? t("HTTP {code}", { code: a?.status_code ?? t("no answer") }) });
        setParams({ d: d.id }, { replace: true });
        setFilter("all");
      },
      onError: (err) => toast.error(t("Not sent"), { description: err instanceof ApiError ? err.message : t("The request failed.") }),
    });

  return (
    <>
      <PageHead
        eyebrow={
          <>
            <span className={`pill t-${s.tincture}`}><Mark status={ep.status} label="" />{s.label}</span>
            {ep.failing_since && <span className="subtle text-sm">{t("every delivery since {when}", { when: formatTime(ep.failing_since) })}</span>}
          </>
        }
        title={ep.description || ep.url}
        sub={
          <div className="ep-sub">
            <span className="mono trunc">{ep.url}</span>
            <span className="tags">
              {ep.payload_format && ep.payload_format !== "herald" && <span className="tag" data-testid="endpoint-format-badge">{ep.payload_format}</span>}
              {ep.events.map((e) => <span key={e} className="tag">{e}</span>)}
              {(ep.inbound_include ?? []).map((item) => <span key={`inc-${item}`} className="tag">{`inbound:${item}`}</span>)}
              {(ep.custom_header_names ?? []).map((h) => <span key={`hdr-${h}`} className="tag mono">{h}</span>)}
            </span>
          </div>
        }
        actions={
          <>
            <CurlButton method="POST" path={`/v1/webhook-endpoints/${ep.id}/test`} />
            <Button variant="secondary" onClick={sendTest} disabled={test.isPending} data-testid="send-test-event">
              <Send />
              {test.isPending ? t("Sending") : t("Send test event")}
            </Button>
            <Button variant="secondary" onClick={() => setBulkReplay(true)} data-testid="replay-bulk">
              <RotateCw />
              {t("Replay deliveries")}
            </Button>
            <Button variant="secondary" onClick={() => setEditing((v) => !v)} aria-expanded={editing} data-testid="edit-endpoint">{t("Edit")}</Button>
            <Button variant="secondary" onClick={rotateSecret} disabled={rotate.isPending} data-testid="rotate-secret">
              <KeyRound />
              {rotate.isPending ? t("Rotating") : t("Rotate secret")}
            </Button>
            {confirmDelete ? (
              <Button variant="danger" onClick={deleteEndpoint} disabled={remove.isPending} data-testid="confirm-delete-endpoint">
                <Trash2 />
                {remove.isPending ? t("Deleting") : t("Confirm delete")}
              </Button>
            ) : (
              <Button variant="secondary" onClick={() => setConfirmDelete(true)} data-testid="delete-endpoint">
                <Trash2 />
                {t("Delete")}
              </Button>
            )}
          </>
        }
      />
      {switcher}
      {secret && <SecretNotice secret={secret} />}
      {ep.old_secret_expires_at && (
        <div className="notice t-or" data-testid="rotation-grace-notice">
          <div className="title"><KeyRound size={16} /> {t("Secret rotation in progress")}</div>
          <p className="text mt-1">{t("Deliveries are signed with both the current and previous secret until {when}.", { when: formatTime(ep.old_secret_expires_at) })}</p>
        </div>
      )}
      <BulkReplayDialog ep={ep} open={bulkReplay} onOpenChange={setBulkReplay} />
      {editing && <EndpointForm initial={ep} onDone={() => setEditing(false)} />}
      {ep.status === "failing" && <Countdown ep={ep} />}
      {deliveries.isError ? (
        <ErrorState error={deliveries.error} retry={() => void deliveries.refetch()} />
      ) : !deliveries.data ? (
        <Loading rows={5} />
      ) : list.length === 0 ? (
        <Empty title={t("No deliveries yet")} action={<Button variant="secondary" onClick={sendTest}><Send />{t("Send test event")}</Button>}>
          {t("herald posts here when one of the subscribed events happens. Send a test event to see the request and your endpoint's answer.")}
        </Empty>
      ) : (
        <>
          <Strip ep={ep} deliveries={list} />
          <section className="section wh-split" aria-label={t("Deliveries")}>
            <div className="min-w-0">
              <div className="section-head">
                <h2>{t("Deliveries")}</h2>
                <div className="actions">
                  <Seg label={t("Filter")} value={filter} onChange={setFilter} options={[{ value: "all", label: t("All") }, { value: "failed", label: t("Failed") }]} />
                </div>
              </div>
              {rows.length === 0 ? (
                <p className="subtle py-6">{t("Nothing failing. Every delivery got through.")}</p>
              ) : (
                <table className="table table-stack" aria-label={t("Deliveries")} data-testid="deliveries">
                  <colgroup><col style={{ width: 44 }} /><col /><col style={{ width: 100 }} /><col style={{ width: 64 }} /></colgroup>
                  <thead><tr><th scope="col"><span className="sr-only">{t("Status")}</span></th><th scope="col">{t("Event")}</th><th scope="col" className="num">{t("Time")}</th><th scope="col" className="num">{t("Code")}</th></tr></thead>
                  <tbody>
                    {rows.slice(0, 50).map((d) => {
                      const last = d.attempts.at(-1);
                      return (
                        <tr key={d.id} aria-selected={d.id === selected?.id} onClick={() => setParams({ d: d.id }, { replace: true })} data-testid="delivery-row">
                          <td><Mark status={d.status} /></td>
                          <td>
                            <button type="button" className="two w-full text-left" onClick={(e) => { e.stopPropagation(); setParams({ d: d.id }, { replace: true }); }}>
                              <span className="mono">{d.event_type}</span>
                              <span className="s">{subjectOf(d)?.id ?? d.event_id}</span>
                            </button>
                          </td>
                          <td className="num subtle" data-sm="hide">{formatTime(d.created_at)}</td>
                          <td className="num" data-sm="end">{last?.status_code ?? "-"}</td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              )}
              <div className="list-foot">
                <span>{rows.length > 50 ? t("Showing the latest 50 of {count}.", { count: formatNumber(rows.length) }) : tn(rows.length, "{count} shown")}</span>
                <span className="keys hide-sm">
                  <span><Kbd>J</Kbd><Kbd>K</Kbd> {t("Move")}</span>
                  <span><Kbd>R</Kbd> {t("Refresh")}</span>
                  <span><Kbd>?</Kbd> {t("Shortcuts")}</span>
                </span>
              </div>
            </div>
            {selected && <Inspector key={selected.id} d={selected} />}
          </section>
        </>
      )}
    </>
  );
}

export default function Webhooks() {
  useLocale();
  const { id } = useParams();
  const [params, setParams] = useSearchParams();
  const project = useProject();
  const navigate = useNavigate();
  const endpoints = useWebhookEndpoints();
  // ?new=1 (the palette's Add-webhook action) opens the create form on arrival.
  const [creating, setCreating] = useState(params.get("new") === "1");
  const [newSecret, setNewSecret] = useState<string | null>(null);
  // A delivery deep link (?d=, from the palette) names no endpoint; resolve
  // it here and land on its endpoint below. No retry: unknown id, dead link.
  const d = params.get("d") ?? "";
  const exact = useWebhookDelivery(d, d !== "" && !id);
  const clearNew = () => {
    if (!params.get("new")) return;
    const next = new URLSearchParams(params);
    next.delete("new");
    setParams(next, { replace: true });
  };
  const list = endpoints.data?.data ?? [];
  if (endpoints.isError) return <ErrorState error={endpoints.error} retry={() => void endpoints.refetch()} />;
  if (!endpoints.data) return <Loading rows={4} />;
  if (list.length === 0) {
    return (
      <>
        <PageHead title={t("Webhooks")} sub={t("Where herald tells your app what happened.")} />
        {newSecret && <SecretNotice secret={newSecret} />}
        <Empty title={t("No webhook endpoints yet")}>
          {t("herald posts signed events to the endpoints registered for this project, and none are registered yet. Deliveries and retries show up here once one is.")}
        </Empty>
        <EndpointForm onDone={(s) => setNewSecret(s ?? null)} />
      </>
    );
  }
  if (!id) {
    if (d && exact.data) return <Navigate to={`${exact.data.endpoint_id}?d=${d}`} replace />;
    if (d && !exact.isError) return <Loading rows={4} />;
    const first = list.find((e) => e.status === "failing") ?? list[0];
    // ?new=1 (palette Add webhook) must land on the form, not bounce to the
    // first endpoint; the form renders above the first endpoint's view, and
    // the shown-once secret stays until the user picks an endpoint.
    if (first && !creating && !newSecret) return <Navigate to={first.id} replace />;
  }
  const ep = list.find((e) => e.id === id) ?? (!id && (creating || newSecret) ? list[0] : undefined);
  const switcher = (
    <>
      <nav className="switcher" aria-label={t("Endpoints")}>
        {list.map((e) => (
          <button key={e.id} type="button" className="chip" aria-pressed={e.id === id} onClick={() => void navigate(`/p/${project}/webhooks/${e.id}`, { replace: true })} data-testid="endpoint-chip">
            <Mark status={e.status} label="" />
            {e.description || new URL(e.url).host}
          </button>
        ))}
        <button type="button" className="chip add" onClick={() => setCreating((v) => !v)} aria-expanded={creating} data-testid="new-endpoint"><Plus size={16} />{t("New endpoint")}</button>
      </nav>
      {newSecret && <SecretNotice secret={newSecret} />}
      {creating && <EndpointForm onDone={(s) => { setCreating(false); clearNew(); if (s) setNewSecret(s); }} />}
    </>
  );
  return (
    <>
      {ep ? <EndpointView key={ep.id} ep={ep} switcher={switcher} /> : <>{switcher}<ErrorState error={new Error(t("This endpoint is not in this project."))} /></>}
    </>
  );
}
