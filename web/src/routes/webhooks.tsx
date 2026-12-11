import { Clock, RotateCw, Send } from "lucide-react";
import { Fragment, useState } from "react";
import { Link, Navigate, useNavigate, useParams, useSearchParams } from "react-router";
import { toast } from "sonner";

import { ApiError, type Schemas } from "@/api/client";
import { useDeliveries, useReplayDelivery, useTestWebhook, useWebhookEndpoints } from "@/api/queries";
import { Swatch, TickStrip } from "@/components/brand/devices";
import { Kbd, Mark } from "@/components/brand/marks";
import { CurlButton, Empty, ErrorState, Loading, PageHead, Seg, Tabs } from "@/components/common";
import { Button } from "@/components/ui/button";
import { formatCountdown, formatHour, formatPercent, formatTime } from "@/lib/format";
import { useListKeys } from "@/lib/keyboard";
import { useNow } from "@/lib/now";
import { useProject } from "@/lib/project";
import { statusOf, type Tincture } from "@/lib/status";

type Endpoint = Schemas["WebhookEndpoint"];
type Delivery = Schemas["WebhookDelivery"];

const DAY = 86_400_000;
const SLOT = 15 * 60_000;
const ok = (code: number | null | undefined) => code != null && code >= 200 && code < 300;
const due = (iso: string, now: number) => (new Date(iso).getTime() <= now ? "due now" : `in ${formatCountdown(iso, now)}`);
const dur = (n: number) => (n >= 1000 ? `${(n / 1000).toFixed(n >= 10_000 ? 0 : 1)} s` : `${n} ms`);

/** The disable window as day cells, each filled by how much of it has burned. */
export function fuseDays(since: string, until: string, now: number) {
  const start = new Date(since).getTime();
  const end = new Date(until).getTime();
  const days = Math.max(1, Math.ceil((end - start) / DAY));
  return Array.from({ length: days }, (_, i) => ({
    label: new Date(start + i * DAY).toLocaleDateString("en-US", { weekday: "short", day: "numeric" }),
    used: Math.min(1, Math.max(0, (now - start - i * DAY) / DAY)),
  }));
}

/** 96 fifteen-minute slots: red if anything in it is still failing, green if it all got through. */
export function slots(deliveries: Delivery[], now: number) {
  const out: { key: string; tincture: Tincture | "none"; title: string }[] = [];
  for (let i = 95; i >= 0; i--) {
    const from = now - (i + 1) * SLOT;
    const inSlot = deliveries.filter((d) => {
      const t = new Date(d.created_at).getTime();
      return t > from && t <= from + SLOT;
    });
    const failing = inSlot.filter((d) => d.status !== "delivered").length;
    out.push({
      key: String(i),
      tincture: inSlot.length === 0 ? "none" : failing > 0 ? "gules" : "vert",
      title: `${formatHour(new Date(from).toISOString())}: ${inSlot.length === 0 ? "nothing to send" : `${inSlot.length - failing} delivered${failing ? `, ${failing} failing` : ""}`}`,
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
    if ("email_id" in data && typeof data.email_id === "string") return { kind: "emails", id: data.email_id };
    if ("inbound_id" in data && typeof data.inbound_id === "string") return { kind: "inbound", id: data.inbound_id };
  } catch {
    // not JSON: show the event id only
  }
  return null;
}

function Countdown({ ep }: { ep: Endpoint }) {
  const now = useNow(60_000);
  if (!ep.failing_since || !ep.disable_at) return null;
  const left = formatCountdown(ep.disable_at, now);
  const days = fuseDays(ep.failing_since, ep.disable_at, now);
  const date = new Date(ep.disable_at).toLocaleDateString("en-US", { month: "short", day: "numeric" });
  return (
    <div className="notice t-or" data-testid="fuse-notice">
      <div className="countdown">
        <div>
          <div className="title"><Mark status="failing" label="" />herald will switch this endpoint off on {date}</div>
          <p className="text mt-2">
            It keeps retrying on schedule until then and drops nothing. Fix the endpoint and the {ep.waiting ?? 0} waiting {(ep.waiting ?? 0) === 1 ? "delivery goes" : "deliveries go"} out on their next attempt, or replay one now.
          </p>
        </div>
        <div className="clock">
          <div className="figure">{left.split(" ").map((part) => <Fragment key={part}>{part.slice(0, -1)}<small>{part.slice(-1)}</small></Fragment>)}</div>
          <div className="figure-l">left to fix it</div>
        </div>
        <div className="fuse t-or" role="img" aria-label={`${days.length} day disable window, ${left} left`}>
          <div className="days" style={{ gridTemplateColumns: `repeat(${days.length}, minmax(0, 1fr)) auto` }}>
            {days.map((x) => <span key={x.label} className="day"><i style={{ width: `${x.used * 100}%` }} /></span>)}
            <span className="end">Off</span>
          </div>
          <div className="labels" style={{ gridTemplateColumns: `repeat(${days.length}, minmax(0, 1fr)) auto` }}>
            {days.map((x) => <span key={x.label}>{x.label}</span>)}
            <span>Off</span>
          </div>
        </div>
      </div>
    </div>
  );
}

function Strip({ ep, deliveries }: { ep: Endpoint; deliveries: Delivery[] }) {
  const now = useNow(60_000);
  const recent = deliveries.filter((d) => now - new Date(d.created_at).getTime() < DAY);
  const ticks = slots(recent, now);
  const delivered = recent.filter((d) => d.status === "delivered").length;
  const lastOk = deliveries.flatMap((d) => d.attempts).filter((a) => ok(a.status_code)).map((a) => a.at).toSorted().at(-1);
  const axis = [0, 6, 12, 18].map((h) => formatHour(new Date(now - DAY + h * 3_600_000).toISOString()));
  return (
    <section className="section strip" aria-labelledby="h-24">
      <div className="section-head"><h2 id="h-24">Last 24 hours</h2><span className="meta">each mark is 15 minutes</span></div>
      <TickStrip ticks={ticks} label={`Deliveries per 15 minutes: ${delivered} of ${recent.length} delivered`} />
      <div className="strip-axis">{axis.map((a) => <span key={a}>{a}</span>)}<span>Now</span></div>
      <div className="legend mt-5">
        <span><Swatch tincture="vert" />Delivered <b>{recent.length ? `${formatPercent(delivered / recent.length)}%` : "-"}</b></span>
        {(ep.waiting ?? 0) > 0 && <span><Swatch tincture="gules" />Failing <b>{ep.waiting}</b> waiting to retry</span>}
        <span><i className="swatch" style={{ background: "var(--bg-selected)" }} />Nothing to send</span>
        {lastOk && <span>Last success <b>{formatTime(lastOk)}</b></span>}
      </div>
    </section>
  );
}

const gap = (t: number) => (t < 60_000 ? `+${Math.round(t / 1000)} s` : t < 3_600_000 ? `+${Math.round(t / 60_000)} m` : `+${Math.round(t / 3_600_000)} h`);

function Ladder({ d, now }: { d: Delivery; now: number }) {
  const max = d.max_attempts ?? 8;
  return (
    <ol className="ladder" style={{ gridTemplateColumns: `repeat(${max}, minmax(0, 1fr))` }} aria-label={`Attempts, ${d.attempts.length} of ${max} used`}>
      {Array.from({ length: max }, (_, i) => {
        const a = d.attempts[i];
        const isNext = !a && i === d.attempts.length && d.next_attempt_at;
        const prev = d.attempts[i - 1];
        const cls = a ? (ok(a.status_code) ? "good" : "") : isNext ? "next" : "later";
        const when = a ? (i === 0 ? formatTime(a.at) : prev ? gap(new Date(a.at).getTime() - new Date(prev.at).getTime()) : "") : isNext && d.next_attempt_at ? due(d.next_attempt_at, now) : "";
        return (
          <li key={i} className={cls}>
            <span className="node"><Mark status={a ? (ok(a.status_code) ? "delivered" : "failed") : isNext ? "next" : "neutral"} label={a ? `Attempt ${i + 1}: ${a.status_code ?? "no answer"}` : isNext ? "Next attempt" : "Not used"} /></span>
            <span className="n">{i + 1}</span>
            <span className="w" title={a?.at}>{when}</span>
          </li>
        );
      })}
    </ol>
  );
}

function Inspector({ d }: { d: Delivery }) {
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
        if (r.status === "delivered") toast.success("Replayed and delivered", { description: `${a?.status_code ?? ""} in ${dur(a?.duration_ms ?? 0)}` });
        else toast.error("Replayed, still failing", { description: a?.error ?? `HTTP ${a?.status_code ?? "no answer"}` });
      },
      onError: (err) => toast.error("Not replayed", { description: err instanceof ApiError ? err.message : "The request failed." }),
    });
  return (
    <section className="card insp" aria-label="Delivery inspector" data-testid="inspector">
      <div className="t"><Mark status={d.status} label={s.label} /><span className="mono text-[15px]">{d.event_type}</span></div>
      <div className="s">
        {subject ? <>For <Link className="link" to={`/p/${project}/${subject.kind}/${subject.id}`}>{subject.id}</Link>, </> : null}
        event <span className="mono">{d.event_id}</span>
      </div>
      <Ladder d={d} now={now} />
      <div className="nextline">
        <Clock size={16} />
        {d.next_attempt_at ? (
          <span>Attempt {d.attempts.length + 1} at <b>{formatTime(d.next_attempt_at)}</b>, {due(d.next_attempt_at, now)}</span>
        ) : d.status === "delivered" ? (
          <span>Delivered on attempt <b>{d.attempts.length}</b></span>
        ) : (
          <span>No more attempts scheduled</span>
        )}
        <Button variant="secondary" size="sm" className="ml-auto" onClick={go} disabled={replay.isPending} data-testid="replay">
          <RotateCw className={replay.isPending ? "animate-spin" : ""} />
          {replay.isPending ? "Replaying" : d.status === "delivered" ? "Replay" : "Replay now"}
        </Button>
      </div>
      <Tabs label={`Attempt ${d.attempts.length}`} value={tab} onChange={setTab} tabs={[{ value: "response", label: "Response" }, { value: "request", label: "Request" }]} />
      <div role="tabpanel">
        {tab === "response" ? (
          <>
            <dl className="kv">
              <dt>status</dt>
              <dd>{last ? `${last.error ?? last.status_code ?? "no answer"}, ${dur(last.duration_ms)}` : "not attempted yet"}</dd>
            </dl>
            <pre className="code">{d.response_body ?? "No response body."}</pre>
          </>
        ) : (
          <>
            <dl className="kv">
              <dt>event</dt><dd>{d.event_id}</dd>
              <dt>created</dt><dd>{d.created_at}</dd>
            </dl>
            <pre className="code">{d.request_body}</pre>
          </>
        )}
      </div>
    </section>
  );
}

function EndpointView({ ep }: { ep: Endpoint }) {
  const deliveries = useDeliveries(ep.id);
  const test = useTestWebhook();
  const [params, setParams] = useSearchParams();
  const [filter, setFilter] = useState<"all" | "failed">(ep.status === "failing" ? "failed" : "all");
  const list = deliveries.data?.data ?? [];
  const rows = filter === "failed" ? list.filter((d) => d.status !== "delivered") : list;
  const selected = list.find((d) => d.id === params.get("d")) ?? rows[0];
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
        if (d.status === "delivered") toast.success("Test event delivered", { description: `${a?.status_code ?? ""} in ${dur(a?.duration_ms ?? 0)}` });
        else toast.error("Test event failed", { description: a?.error ?? `HTTP ${a?.status_code ?? "no answer"}` });
        setParams({ d: d.id }, { replace: true });
        setFilter("all");
      },
      onError: (err) => toast.error("Not sent", { description: err instanceof ApiError ? err.message : "The request failed." }),
    });

  return (
    <>
      <PageHead
        eyebrow={
          <>
            <span className={`pill t-${s.tincture}`}><Mark status={ep.status} label="" />{s.label}</span>
            {ep.failing_since && <span className="subtle text-sm">every delivery since {formatTime(ep.failing_since)}</span>}
          </>
        }
        title={ep.description || ep.url}
        sub={
          <div className="ep-sub">
            <span className="mono trunc">{ep.url}</span>
            <span className="tags">{ep.events.map((e) => <span key={e} className="tag">{e}</span>)}</span>
          </div>
        }
        actions={
          <>
            <CurlButton method="POST" path={`/v1/webhook-endpoints/${ep.id}/test`} />
            <Button variant="secondary" onClick={sendTest} disabled={test.isPending} data-testid="send-test-event">
              <Send />
              {test.isPending ? "Sending" : "Send test event"}
            </Button>
          </>
        }
      />
      {ep.status === "failing" && <Countdown ep={ep} />}
      {deliveries.isError ? (
        <ErrorState error={deliveries.error} retry={() => void deliveries.refetch()} />
      ) : !deliveries.data ? (
        <Loading rows={5} />
      ) : list.length === 0 ? (
        <Empty title="No deliveries yet" action={<Button variant="secondary" onClick={sendTest}><Send />Send test event</Button>}>
          herald posts here when one of the subscribed events happens. Send a test event to see the request and your endpoint's answer.
        </Empty>
      ) : (
        <>
          <Strip ep={ep} deliveries={list} />
          <section className="section wh-split" aria-label="Deliveries">
            <div className="min-w-0">
              <div className="section-head">
                <h2>Deliveries</h2>
                <div className="actions">
                  <Seg label="Filter" value={filter} onChange={setFilter} options={[{ value: "all", label: "All" }, { value: "failed", label: "Failed" }]} />
                </div>
              </div>
              {rows.length === 0 ? (
                <p className="subtle py-6">Nothing failing. Every delivery got through.</p>
              ) : (
                <table className="table table-stack" aria-label="Deliveries" data-testid="deliveries">
                  <colgroup><col style={{ width: 44 }} /><col /><col style={{ width: 100 }} /><col style={{ width: 64 }} /></colgroup>
                  <thead><tr><th><span className="sr-only">Status</span></th><th>Event</th><th className="num">Time</th><th className="num">Code</th></tr></thead>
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
                <span>{rows.length > 50 ? `Showing the latest 50 of ${rows.length}.` : `${rows.length} shown`}</span>
                <span className="keys hide-sm">
                  <span><Kbd>J</Kbd><Kbd>K</Kbd> Move</span>
                  <span><Kbd>R</Kbd> Refresh</span>
                  <span><Kbd>?</Kbd> Shortcuts</span>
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
  const { id } = useParams();
  const project = useProject();
  const navigate = useNavigate();
  const endpoints = useWebhookEndpoints();
  const list = endpoints.data?.data ?? [];
  if (endpoints.isError) return <ErrorState error={endpoints.error} retry={() => void endpoints.refetch()} />;
  if (!endpoints.data) return <Loading rows={4} />;
  if (list.length === 0) {
    return (
      <>
        <PageHead title="Webhooks" sub="Where herald tells your app what happened." />
        <Empty title="No webhook endpoints yet">
          herald posts signed events to the endpoints registered for this project, and none are registered yet. Deliveries and retries show up here once one is.
        </Empty>
      </>
    );
  }
  if (!id) {
    const first = list.find((e) => e.status === "failing") ?? list[0];
    if (first) return <Navigate to={first.id} replace />;
  }
  const ep = list.find((e) => e.id === id);
  return (
    <>
      {list.length > 1 && (
        <nav className="switcher" aria-label="Endpoints">
          {list.map((e) => (
            <button key={e.id} type="button" className="chip" aria-pressed={e.id === id} onClick={() => void navigate(`/p/${project}/webhooks/${e.id}`, { replace: true })} data-testid="endpoint-chip">
              <Mark status={e.status} label="" />
              {e.description || new URL(e.url).host}
            </button>
          ))}
        </nav>
      )}
      {ep ? <EndpointView key={ep.id} ep={ep} /> : <ErrorState error={new Error("This endpoint is not in this project.")} />}
    </>
  );
}
