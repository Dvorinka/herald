import { useMemo, useState } from "react";
import { useNavigate, useSearchParams } from "react-router";

import type { Schemas } from "@/api/client";
import { useInboundList } from "@/api/queries";
import { Mark } from "@/components/brand/marks";
import { CurlButton, Empty, ErrorState, Loading, PageHead } from "@/components/common";
import { Button } from "@/components/ui/button";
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
  const from = params.get("from") ?? "";
  const to = params.get("to") ?? "";
  const [fromDraft, setFromDraft] = useState(from);
  const [toDraft, setToDraft] = useState(to);
  const list = useInboundList({ status, from: from || undefined, to: to || undefined });
  const now = useNow(60_000);
  const rows = useMemo(() => list.data?.pages.flatMap((p) => p.data) ?? [], [list.data]);
  const open = (id: string) => void navigate(`/p/${project}/inbound/${id}`);

  const setFilter = (k: string, v: string) => {
    const next = new URLSearchParams(params);
    if (v) next.set(k, v);
    else next.delete(k);
    setParams(next, { replace: true });
  };
  const query = new URLSearchParams({
    limit: "50",
    ...(status ? { status } : {}),
    ...(from ? { from } : {}),
    ...(to ? { to } : {}),
  });

  return (
    <>
      <PageHead
        title="Inbound"
        sub="Every message pushed to herald. Each is stored byte for byte before the sender gets its 202."
        actions={<CurlButton path={`/v1/inbound?${query.toString()}`} />}
      />
      <div className="filterbar">
        <form
          className="input"
          style={{ width: 260 }}
          role="search"
          onSubmit={(e) => {
            e.preventDefault();
            setFilter("from", fromDraft.trim());
          }}
        >
          <input
            value={fromDraft}
            onChange={(e) => setFromDraft(e.target.value)}
            onBlur={() => fromDraft.trim() !== from && setFilter("from", fromDraft.trim())}
            placeholder="From morgan.diaz@example.net"
            aria-label="From address"
            className="min-w-0 flex-1 bg-transparent outline-none placeholder:text-fg-subtle"
            data-testid="inbound-from"
          />
        </form>
        <form
          className="input"
          style={{ width: 240 }}
          role="search"
          onSubmit={(e) => {
            e.preventDefault();
            setFilter("to", toDraft.trim());
          }}
        >
          <input
            value={toDraft}
            onChange={(e) => setToDraft(e.target.value)}
            onBlur={() => toDraft.trim() !== to && setFilter("to", toDraft.trim())}
            placeholder="To billing@in.acme.test"
            aria-label="To address"
            className="min-w-0 flex-1 bg-transparent outline-none placeholder:text-fg-subtle"
            data-testid="inbound-to"
          />
        </form>
        <div className="facets" role="group" aria-label="Status">
          {FACETS.map((f) => (
            <button
              key={f.label}
              type="button"
              className="chip"
              aria-pressed={(status ?? "") === f.value}
              onClick={() => setFilter("status", f.value)}
              data-testid={`facet-${f.value || "all"}`}
            >
              {f.value && <Mark status={f.value} label="" />}
              {f.label}
            </button>
          ))}
        </div>
      </div>

      {list.isError ? (
        <ErrorState error={list.error} retry={() => void list.refetch()} />
      ) : !list.data ? (
        <Loading rows={6} />
      ) : rows.length === 0 ? (
        status || from || to ? (
          <Empty title={status === "failed" && !from && !to ? "Nothing failed" : `No ${status ?? "matching"} messages`} action={<Button variant="secondary" onClick={() => setParams({}, { replace: true })}>Show all</Button>}>
            {status === "failed" && !from && !to
              ? "Every message herald received was parsed and routed."
              : `Nothing ${status ? `with status ${status}` : ""} ${from ? `from “${from}”` : ""} ${to ? `to “${to}”` : ""}. Widen the filter to see every message herald received.`}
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
              {rows.map((m) => (
                <tr key={m.id} onClick={() => open(m.id)} data-testid="inbound-row">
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
              {rows.length} shown
              {list.hasNextPage && (
                <>
                  {" - "}
                  <button type="button" className="link underline decoration-border-strong underline-offset-3" onClick={() => void list.fetchNextPage()} disabled={list.isFetchingNextPage}>
                    {list.isFetchingNextPage ? "Loading" : "Load more"}
                  </button>
                </>
              )}
            </span>
          </div>
        </div>
      )}
    </>
  );
}
