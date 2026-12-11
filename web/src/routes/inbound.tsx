import { ArrowUp } from "lucide-react";
import { useMemo, useState } from "react";
import { useNavigate, useSearchParams } from "react-router";

import type { Schemas } from "@/api/client";
import { useInboundList, useLiveArrivals } from "@/api/queries";
import { Kbd, Mark } from "@/components/brand/marks";
import { CurlButton, Empty, ErrorState, LiveIndicator, Loading, PageHead } from "@/components/common";
import { Button } from "@/components/ui/button";
import { splitArrivals } from "@/lib/arrivals";
import { useListKeys } from "@/lib/keyboard";
import { formatBytes, formatHour, formatRelative } from "@/lib/format";
import { useNow } from "@/lib/now";
import { useProject } from "@/lib/project";

type Status = Schemas["InboundStatus"];
const FACETS: { value: Status | ""; label: string }[] = [
  { value: "", label: "All" },
  { value: "routed", label: "Routed" },
  { value: "parsed", label: "Parsed" },
  { value: "duplicate", label: "Duplicates" },
  { value: "failed", label: "Failed" },
];
const isStatus = (v: string | null): v is Status => FACETS.some((f) => f.value !== "" && f.value === v);

/** "Morgan Diaz <morgan@example.net>" reads as "Morgan Diaz". */
const nameOf = (from: string) => /^\s*"?([^"<]+?)"?\s*</.exec(from)?.[1] ?? from;

export default function Inbound() {
  const project = useProject();
  const navigate = useNavigate();
  const [params, setParams] = useSearchParams();
  const statusParam = params.get("status");
  const status = isStatus(statusParam) ? statusParam : undefined;
  const list = useInboundList(status);
  const streamState = useLiveArrivals("inbound");
  const now = useNow(60_000);
  const rows = useMemo(() => list.data?.pages.flatMap((p) => p.data) ?? [], [list.data]);
  const open = (id: string) => void navigate(`/p/${project}/inbound/${id}`);

  // New arrivals wait behind a button so rows never move under the cursor,
  // mirroring the Emails list. Both reset when the filter changes (adjusted
  // during render, not in an effect).
  const filterKey = status ?? "";
  const [seen, setSeen] = useState(filterKey);
  const [since, setSince] = useState<string | null>(null);
  const [sel, setSel] = useState(0);
  if (seen !== filterKey) {
    setSeen(filterKey);
    setSince(null);
    setSel(0);
  }
  if (since === null && rows[0] && !list.isPlaceholderData) setSince(rows[0].received_at);
  const { fresh, shown } = splitArrivals(rows, (m) => m.received_at, since);

  // Esc from a detail lands back here with its row selected (?sel=, ui.md 1.5).
  // This list has no filter field, so `/` has no target here.
  const focusId = params.get("sel");
  const [focusSeen, setFocusSeen] = useState<string | null>(null);
  if (focusId && focusId !== focusSeen && shown.length > 0) {
    const i = shown.findIndex((r) => r.id === focusId);
    if (i >= 0 || !list.isPlaceholderData) {
      if (i >= 0) setSel(i);
      setFocusSeen(focusId);
    }
  }

  useListKeys({
    sel,
    count: shown.length,
    onSel: setSel,
    onOpen: () => {
      const row = shown[sel];
      if (row) open(row.id);
    },
    onRefresh: () => {
      if (fresh.length > 0) setSince(rows[0]?.received_at ?? null);
      else void list.refetch();
    },
    copyId: shown[sel]?.id,
  });

  return (
    <>
      <PageHead
        title="Inbound"
        sub="Every message pushed to herald. Each is stored byte for byte before the sender gets its 202."
        actions={<CurlButton path={`/v1/inbound?limit=50${status ? `&status=${status}` : ""}`} />}
      />
      <div className="filterbar">
        <div className="facets" role="group" aria-label="Status">
          {FACETS.map((f) => (
            <button
              key={f.label}
              type="button"
              className="chip"
              aria-pressed={(status ?? "") === f.value}
              onClick={() => setParams(f.value ? { status: f.value } : {}, { replace: true })}
              data-testid={`facet-${f.value || "all"}`}
            >
              {f.value && <Mark status={f.value} label="" />}
              {f.label}
            </button>
          ))}
        </div>
        <LiveIndicator state={streamState} testId="inbound-live" />
      </div>

      {fresh.length > 0 && (
        <div className="newbar">
          <Button variant="secondary" size="sm" onClick={() => setSince(rows[0]?.received_at ?? null)} data-testid="show-new-inbound">
            <ArrowUp />
            {fresh.length} new {fresh.length === 1 ? "message" : "messages"}
          </Button>
        </div>
      )}

      {list.isError ? (
        <ErrorState error={list.error} retry={() => void list.refetch()} />
      ) : !list.data ? (
        <Loading rows={6} />
      ) : rows.length === 0 ? (
        status ? (
          <Empty title={status === "failed" ? "Nothing failed" : `No ${status} messages`} action={<Button variant="secondary" onClick={() => setParams({}, { replace: true })}>Show all</Button>}>
            {status === "failed" ? "Every message herald received was parsed and routed." : "Widen the filter to see every message herald received."}
          </Empty>
        ) : (
          <Empty title="No inbound mail yet">
            Point your MX record or mail worker at POST /v1/inbound. Messages show up here the moment they are stored.
          </Empty>
        )
      ) : (
        <div className="list" style={{ opacity: list.isPlaceholderData ? 0.6 : 1 }}>
          <table className="table table-stack" aria-label="Inbound messages" data-testid="inbound-table">
            <colgroup>
              <col style={{ width: 56 }} />
              <col />
              <col style={{ width: "24%" }} className="hide-sm" />
              <col style={{ width: 96 }} className="hide-sm" />
              <col style={{ width: 96 }} />
            </colgroup>
            <thead>
              <tr>
                <th>Status</th>
                <th>Sender and subject</th>
                <th>To</th>
                <th className="num">Size</th>
                <th className="num">Received</th>
              </tr>
            </thead>
            <tbody>
              {shown.map((m, i) => (
                <tr key={m.id} aria-selected={i === sel} onClick={() => open(m.id)} onMouseEnter={() => setSel(i)} data-testid="inbound-row">
                  <td><Mark status={m.status} /></td>
                  <td>
                    <a className="two" href={`/p/${project}/inbound/${m.id}`} onClick={(e) => { e.preventDefault(); e.stopPropagation(); open(m.id); }}>
                      <span>{nameOf(m.from)}</span>
                      <span className="s">{m.subject}</span>
                    </a>
                  </td>
                  <td data-sm="hide" className="subtle">{m.to.join(", ")}</td>
                  <td data-sm="hide" className="num subtle">{formatBytes(m.size_bytes)}</td>
                  <td className="num subtle" data-sm="end" title={new Date(m.received_at).toLocaleString()}>
                    {now - new Date(m.received_at).getTime() < 86_400_000 ? formatHour(m.received_at) : formatRelative(m.received_at, now)}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          <div className="list-foot">
            <span>
              {shown.length} shown
              {list.hasNextPage && (
                <>
                  {" - "}
                  <button type="button" className="link underline decoration-border-strong underline-offset-3" onClick={() => void list.fetchNextPage()} disabled={list.isFetchingNextPage}>
                    {list.isFetchingNextPage ? "Loading" : "Load more"}
                  </button>
                </>
              )}
            </span>
            <span className="keys hide-sm">
              <span><Kbd>J</Kbd><Kbd>K</Kbd> Move</span>
              <span><Kbd>Enter</Kbd> Open</span>
              <span><Kbd>R</Kbd> Refresh</span>
              <span><Kbd>?</Kbd> Shortcuts</span>
            </span>
          </div>
        </div>
      )}
    </>
  );
}
