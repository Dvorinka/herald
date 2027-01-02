import { Braces, Radio, Search } from "lucide-react";
import { useRef, useState, type FormEvent } from "react";
import { Link, useSearchParams } from "react-router";

import type { Schemas } from "@/api/client";
import { useEvent, useEventDeliveries, useEventLog } from "@/api/queries/events";
import { useWebhookEndpoints } from "@/api/queries/webhooks";
import { Kbd, Mark } from "@/components/brand/marks";
import { Score } from "@/components/brand/score";
import { CurlButton, Empty, ErrorState, Loading, PageHead } from "@/components/common";
import { actorLabel, eventWords } from "@/components/timeline";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { formatRelative } from "@/lib/format";
import { t, tn, tText, useLocale } from "@/lib/i18n";
import { useListKeys } from "@/lib/keyboard";
import { useMode } from "@/lib/mode";
import { useProject } from "@/lib/project";
import { statusOf } from "@/lib/status";
import { routeForId } from "@/shell/nav";

type EventRow = Schemas["Event"];
type Delivery = Schemas["WebhookDelivery"];

/** ui.md 3.19: the deliveries this event caused, each linking to its inspector. */
function EventDeliveries({ eventId, onOpen }: { eventId: string; onOpen: () => void }) {
  useLocale();
  const project = useProject();
  const deliveries = useEventDeliveries(eventId);
  const endpoints = useWebhookEndpoints();
  const label = (d: Delivery) => {
    const ep = endpoints.data?.data.find((e) => e.id === d.endpoint_id);
    return ep?.description || ep?.url || d.endpoint_id;
  };
  return (
    <section aria-label={t("Webhook deliveries")} data-testid="event-deliveries">
      <h3 className="mb-2 text-sm font-semibold">{t("Webhook deliveries")}</h3>
      {deliveries.isError ? (
        <p className="subtle text-sm">
          {t("Could not load deliveries.")} <button type="button" className="link" onClick={() => void deliveries.refetch()}>{t("Retry")}</button>
        </p>
      ) : !deliveries.data ? (
        <p className="subtle text-sm">{t("Loading deliveries…")}</p>
      ) : deliveries.data.data.length === 0 ? (
        <p className="subtle text-sm">{t("No webhook deliveries. No endpoint matched this event.")}</p>
      ) : (
        <ul className="flex flex-col gap-2">
          {deliveries.data.data.map((d) => {
            const last = d.attempts.at(-1);
            return (
              <li key={d.id}>
                <Link
                  className="link flex items-center gap-2 text-sm"
                  to={`/p/${project}/webhooks/${d.endpoint_id}?d=${d.id}`}
                  onClick={onOpen}
                >
                  <Mark status={d.status} label="" />
                  <span className="min-w-0 break-all">{label(d)}</span>
                  <span className="subtle shrink-0">
                    {statusOf(d.status).label} · {last?.status_code ?? "-"} · {formatRelative(d.created_at)}
                  </span>
                </Link>
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}

const TYPES: { value: string; label: string }[] = [
  { value: "", label: "All" },
  { value: "email.*", label: "Emails" },
  { value: "inbound.*", label: "Inbound" },
  { value: "webhook.*", label: "Webhooks" },
  { value: "domain.*", label: "Domains" },
];

const LANES = [
  { key: "email", label: "Emails" },
  { key: "inbound", label: "Inbound" },
  { key: "sms", label: "SMS" },
  { key: "voice", label: "Voice" },
  { key: "webhook", label: "Webhooks" },
  { key: "domain", label: "Domains" },
  { key: "other", label: "Other" },
];
const laneOf = (type: string) => {
  const source = type.split(/[._]/)[0] ?? "";
  return LANES.some((l) => l.key === source) ? source : "other";
};

/** The `type` URL param, narrowed to a facet the screen offers. */
export function eventTypeParam(v: string | null): string {
  return TYPES.some((x) => x.value === v) ? (v ?? "") : "";
}

export default function EventLog() {
  useLocale();
  const project = useProject();
  const mode = useMode();
  const [params, setParams] = useSearchParams();
  const type = eventTypeParam(params.get("type"));
  const subject = params.get("subject") ?? "";
  const [draft, setDraft] = useState(subject);
  const [seenSubject, setSeenSubject] = useState(subject);
  if (seenSubject !== subject) {
    setSeenSubject(subject);
    setDraft(subject);
  }
  const [live, setLive] = useState(false);
  const [selected, setSelected] = useState<EventRow | null>(null);
  const [rowSel, setRowSel] = useState(0);
  const search = useRef<HTMLInputElement>(null);
  const { query: q, streamState } = useEventLog(type, subject, live, mode);
  const events = q.data?.pages.flatMap((pg) => pg.data) ?? [];

  const filterKey = `${type}|${subject}`;
  const [filterSeen, setFilterSeen] = useState(filterKey);
  if (filterSeen !== filterKey) {
    setFilterSeen(filterKey);
    setRowSel(0);
  }

  useListKeys({
    sel: rowSel,
    count: events.length,
    onSel: setRowSel,
    onOpen: () => {
      const row = events[rowSel];
      if (row) setSelected(row);
    },
    onRefresh: () => void q.refetch(),
    searchRef: search,
    copyId: events[rowSel]?.id,
  });

  const setFilter = (k: string, v: string) => {
    const next = new URLSearchParams(params);
    if (v) next.set(k, v);
    else next.delete(k);
    setParams(next, { replace: true });
  };
  const onSearch = (e: FormEvent) => {
    e.preventDefault();
    setFilter("subject", draft.trim());
  };

  // Deep links (?sel=, e.g. from the command palette) can point past the
  // loaded pages; fetch that one event by id instead of silently staying
  // closed. A still-loading or 404 result leaves the inspector closed.
  const sel = params.get("sel") ?? "";
  const exact = useEvent(sel, sel !== "" && !events.some((e) => e.id === sel));
  const picked = selected ?? (sel ? events.find((e) => e.id === sel) ?? exact.data ?? null : null);
  const closeInspector = () => {
    setSelected(null);
    if (sel) setFilter("sel", "");
  };

  const query = new URLSearchParams({
    limit: "50",
    ...(type ? { type } : {}),
    ...(subject ? { subject_id: subject } : {}),
  });
  const subjectRoute = picked ? routeForId(picked.subject_id) : null;

  return (
    <>
      <PageHead
        title={t("Event log")}
        sub={subject ? t("Events for {subject}, oldest first.", { subject }) : t("Every event in this project, newest first. The stream behind timelines and webhooks.")}
        actions={
          <>
            <CurlButton path={`/v1/events?${query.toString()}`} />
            <Button variant={live ? "primary" : "secondary"} aria-pressed={live} data-testid="event-live" onClick={() => setLive((v) => !v)}>
              <Radio />{live ? (streamState === "live" ? t("Live tail on") : streamState === "reconnecting" ? t("Reconnecting…") : t("Connecting…")) : t("Live tail")}
            </Button>
          </>
        }
      />
      <div className="filterbar">
        <form className="input search" role="search" onSubmit={onSearch}>
          <Search size={18} className="text-fg-subtle" />
          <input
            ref={search}
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            onBlur={() => draft.trim() !== subject && setFilter("subject", draft.trim())}
            placeholder={t("Subject id, e.g. em_…")}
            aria-label={t("Filter by subject id")}
            className="h-full min-w-0 flex-1 bg-transparent outline-none placeholder:text-fg-subtle"
            data-testid="event-subject"
          />
        </form>
        <div className="facets basis-full" role="group" aria-label={t("Event type")}>
          {TYPES.map((x) => (
            <button key={x.label} type="button" className="chip" aria-pressed={type === x.value} onClick={() => setFilter("type", x.value)}>
              {tText(x.label)}
            </button>
          ))}
        </div>
      </div>

      {q.isError ? (
        <ErrorState error={q.error} retry={() => void q.refetch()} />
      ) : !q.data ? (
        <Loading rows={5} />
      ) : events.length === 0 ? (
        <Empty
          title={t("No events match")}
          action={type || subject ? <Button variant="secondary" onClick={() => setParams({}, { replace: true })}>{t("Clear filters")}</Button> : undefined}
        >
          <p>{[t("Nothing has happened"), ...(subject ? [t("for {subject}", { subject })] : []), ...(type ? [t("matching {type}", { type })] : [])].join(" ")}{t(" in this project.")}</p>
        </Empty>
      ) : (
        <>
          <Score
            lanes={LANES} at={rowSel} onAt={setRowSel}
            onOpen={(i) => { const row = events[i]; if (row) setSelected(row); }}
            // Followed from one subject the log runs oldest first, so its latest events are not on the first page.
            notes={subject ? [] : events.map((e) => ({ id: e.id, lane: laneOf(e.type), title: eventWords(e.type).summary, status: eventWords(e.type).status, at: e.created_at }))}
          />
          <table className="table table-stack event-log" aria-label={t("Event log")} data-testid="event-table">
            <colgroup>
              <col style={{ width: 112 }} />
              <col style={{ width: 280 }} />
              <col style={{ width: 192 }} />
              <col />
              <col style={{ width: 146 }} />
              <col style={{ width: 64 }} />
            </colgroup>
            <thead>
              <tr><th scope="col">{t("When")}</th><th scope="col">{t("Event")}</th><th scope="col">{t("Subject")}</th><th scope="col">{t("Summary")}</th><th scope="col">{t("Actor")}</th><th scope="col"><span className="sr-only">{t("Inspect")}</span></th></tr>
            </thead>
            <tbody>
              {events.map((e, i) => {
                const route = routeForId(e.subject_id);
                return (
                  <tr key={e.id} aria-selected={i === rowSel} onMouseEnter={() => setRowSel(i)}>
                    <td data-label={t("When")} className="whitespace-nowrap"><time title={e.created_at}>{formatRelative(e.created_at)}</time></td>
                    <td data-label={t("Event")} className="mono break-all"><span className="ev-type"><Mark status={eventWords(e.type).status} label="" />{e.type}</span></td>
                    <td data-label={t("Subject")} className="mono break-all">
                      {route ? <Link className="link" to={`/p/${project}/${route}`}>{e.subject_id}</Link> : e.subject_id}
                    </td>
                    <td data-label={t("Summary")}>{e.detail ?? ""}</td>
                    <td data-label={t("Actor")}>{actorLabel(e) ?? "-"}</td>
                    <td data-label={t("Inspect")}>
                      <Button variant="ghost" size="icon-sm" aria-label={t("Inspect")} onClick={() => setSelected(e)}><Braces /></Button>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
          <div className="list-foot">
            <span>{tn(events.length, "{count} shown")}</span>
            <span className="keys hide-sm">
              <span><Kbd>J</Kbd><Kbd>K</Kbd> {t("Move")}</span>
              <span><Kbd>Enter</Kbd> {t("Inspect")}</span>
              <span><Kbd>R</Kbd> {t("Refresh")}</span>
              <span><Kbd>?</Kbd> {t("Shortcuts")}</span>
            </span>
          </div>
          {q.hasNextPage && (
            <div className="actions">
              <Button variant="secondary" data-testid="event-more" disabled={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()}>
                {q.isFetchingNextPage ? t("Loading…") : t("Load more events")}
              </Button>
            </div>
          )}
        </>
      )}

      <Dialog open={picked !== null} onOpenChange={(o) => { if (!o) closeInspector(); }}>
        <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-lg">
          {picked && (
            <>
              <DialogHeader>
                <DialogTitle className="font-mono text-lg font-semibold">{picked.type}</DialogTitle>
                <DialogDescription>
                  <span className="mono">{picked.subject_id}</span> · <time title={picked.created_at}>{formatRelative(picked.created_at)}</time>
                  {actorLabel(picked) && <> · {actorLabel(picked)}</>}
                  {subjectRoute && (
                    <> · <Link className="link" to={`/p/${project}/${subjectRoute}`} onClick={closeInspector}>{t("Open subject")}</Link></>
                  )}
                </DialogDescription>
              </DialogHeader>
              <pre className="max-h-[50vh] overflow-auto rounded-md bg-bg-hover p-3 font-mono text-xs whitespace-pre-wrap break-all" data-testid="event-json">
                {JSON.stringify(picked, null, 2)}
              </pre>
              <EventDeliveries eventId={picked.id} onOpen={closeInspector} />
              <DialogFooter showCloseButton className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0" />
            </>
          )}
        </DialogContent>
      </Dialog>
    </>
  );
}
