import { Radio, Search } from "lucide-react";
import { useRef, useState, type FormEvent } from "react";
import { Link, useSearchParams } from "react-router";

import type { Schemas } from "@/api/client";
import { useEvent, useEventDeliveries, useEventLog, useWebhookEndpoints } from "@/api/queries";
import { Kbd, Mark } from "@/components/brand/marks";
import { CurlButton, Empty, ErrorState, Loading, PageHead } from "@/components/common";
import { actorLabel } from "@/components/timeline";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { formatRelative } from "@/lib/format";
import { useListKeys } from "@/lib/keyboard";
import { useProject } from "@/lib/project";
import { statusOf } from "@/lib/status";
import { routeForId } from "@/shell/nav";

type EventRow = Schemas["Event"];
type Delivery = Schemas["WebhookDelivery"];

/** ui.md 3.19: the deliveries this event caused, each linking to its inspector. */
function EventDeliveries({ eventId, onOpen }: { eventId: string; onOpen: () => void }) {
  const project = useProject();
  const deliveries = useEventDeliveries(eventId);
  const endpoints = useWebhookEndpoints();
  const label = (d: Delivery) => {
    const ep = endpoints.data?.data.find((e) => e.id === d.endpoint_id);
    return ep?.description || ep?.url || d.endpoint_id;
  };
  return (
    <section aria-label="Webhook deliveries" data-testid="event-deliveries">
      <h3 className="mb-2 text-sm font-semibold">Webhook deliveries</h3>
      {deliveries.isError ? (
        <p className="subtle text-sm">
          Could not load deliveries. <button type="button" className="link" onClick={() => void deliveries.refetch()}>Retry</button>
        </p>
      ) : !deliveries.data ? (
        <p className="subtle text-sm">Loading deliveries…</p>
      ) : deliveries.data.data.length === 0 ? (
        <p className="subtle text-sm">No webhook deliveries. No endpoint matched this event.</p>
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

/** The `type` URL param, narrowed to a facet the screen offers. */
export function eventTypeParam(v: string | null): string {
  return TYPES.some((t) => t.value === v) ? (v ?? "") : "";
}

export default function EventLog() {
  const project = useProject();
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
  const { query: q, streamState } = useEventLog(type, subject, live);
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
        title="Event log"
        sub={subject ? `Events for ${subject}, oldest first.` : "Every event in this project, newest first. The stream behind timelines and webhooks."}
        actions={
          <>
            <CurlButton path={`/v1/events?${query.toString()}`} />
            <Button variant={live ? "primary" : "secondary"} aria-pressed={live} data-testid="event-live" onClick={() => setLive((v) => !v)}>
              <Radio />{live ? (streamState === "live" ? "Live tail on" : streamState === "reconnecting" ? "Reconnecting…" : "Connecting…") : "Live tail"}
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
            placeholder="Subject id, e.g. em_…"
            aria-label="Filter by subject id"
            className="h-full min-w-0 flex-1 bg-transparent outline-none placeholder:text-fg-subtle"
            data-testid="event-subject"
          />
        </form>
        <div className="facets basis-full" role="group" aria-label="Event type">
          {TYPES.map((t) => (
            <button key={t.label} type="button" className="chip" aria-pressed={type === t.value} onClick={() => setFilter("type", t.value)}>
              {t.label}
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
          title="No events match"
          action={type || subject ? <Button variant="secondary" onClick={() => setParams({}, { replace: true })}>Clear filters</Button> : undefined}
        >
          <p>Nothing has happened{subject ? ` for ${subject}` : ""}{type ? ` matching ${type}` : ""} in this project.</p>
        </Empty>
      ) : (
        <>
          <table className="table table-stack event-log" aria-label="Event log" data-testid="event-table">
            <thead>
              <tr><th scope="col">When</th><th scope="col">Event</th><th scope="col">Subject</th><th scope="col">Summary</th><th scope="col">Actor</th><th scope="col"><span className="sr-only">Inspect</span></th></tr>
            </thead>
            <tbody>
              {events.map((e, i) => {
                const route = routeForId(e.subject_id);
                return (
                  <tr key={e.id} aria-selected={i === rowSel} onMouseEnter={() => setRowSel(i)}>
                    <td data-label="When" className="whitespace-nowrap"><time title={e.created_at}>{formatRelative(e.created_at)}</time></td>
                    <td data-label="Event" className="mono break-all">{e.type}</td>
                    <td data-label="Subject" className="mono break-all">
                      {route ? <Link className="link" to={`/p/${project}/${route}`}>{e.subject_id}</Link> : e.subject_id}
                    </td>
                    <td data-label="Summary">{e.detail ?? ""}</td>
                    <td data-label="Actor">{actorLabel(e) ?? "—"}</td>
                    <td data-label="Inspect">
                      <Button variant="ghost" size="sm" onClick={() => setSelected(e)}>Inspect</Button>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
          <div className="list-foot">
            <span>{events.length} shown</span>
            <span className="keys hide-sm">
              <span><Kbd>J</Kbd><Kbd>K</Kbd> Move</span>
              <span><Kbd>Enter</Kbd> Inspect</span>
              <span><Kbd>R</Kbd> Refresh</span>
              <span><Kbd>?</Kbd> Shortcuts</span>
            </span>
          </div>
          {q.hasNextPage && (
            <div className="actions">
              <Button variant="secondary" data-testid="event-more" disabled={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()}>
                {q.isFetchingNextPage ? "Loading…" : "Load more events"}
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
                  <span className="mono">{picked.subject_id}</span> · <time title={picked.created_at}>{formatRelative(picked.created_at)}</time>
                  {actorLabel(picked) && <> · {actorLabel(picked)}</>}
                  {subjectRoute && (
                    <> · <Link className="link" to={`/p/${project}/${subjectRoute}`} onClick={closeInspector}>Open subject</Link></>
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
