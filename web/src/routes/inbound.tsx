import { useMemo } from "react";
import { useNavigate, useSearchParams } from "react-router";

import type { Schemas } from "@/api/client";
import { useInboundList } from "@/api/queries";
import { Mark } from "@/components/brand/marks";
import { CurlButton, Empty, ErrorState, Loading, PageHead } from "@/components/common";
import { QueryInput } from "@/components/query-input";
import { Button } from "@/components/ui/button";
import { formatBytes, formatFacetCount, formatHour, formatRelative } from "@/lib/format";
import { INBOUND_QUERY_KEYS, paramsToTokens } from "@/lib/query-syntax";
import { useNow } from "@/lib/now";
import { useProject } from "@/lib/project";

type Status = Schemas["InboundStatus"];
const FACETS: { value: Status | ""; label: string }[] = [
  { value: "", label: "All" },
  { value: "received", label: "Received" },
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
  const subject = params.get("subject") ?? "";
  const after = params.get("after") ?? "";
  const before = params.get("before") ?? "";
  const q = params.get("q") ?? "";
  const list = useInboundList({
    status,
    from: from || undefined,
    to: to || undefined,
    subject: subject || undefined,
    after: after || undefined,
    before: before || undefined,
    q: q || undefined,
  });
  const now = useNow(60_000);
  const rows = useMemo(() => list.data?.pages.flatMap((p) => p.data) ?? [], [list.data]);
  const statusCounts = list.data?.pages[0]?.status_counts ?? {};
  const facetCount = (value: Status | "") =>
    formatFacetCount(value === "" ? Object.values(statusCounts).reduce((a, b) => a + b, 0) : (statusCounts[value] ?? 0));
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
    ...(subject ? { subject } : {}),
    ...(after ? { after } : {}),
    ...(before ? { before } : {}),
    ...(q ? { q } : {}),
  });
  const activeTokens = paramsToTokens(params, INBOUND_QUERY_KEYS);
  const hasFilters = activeTokens.length > 0 || q !== "";
  const onlyFailed = status === "failed" && !from && !to && !subject && !after && !before && !q;

  return (
    <>
      <PageHead
        title="Inbound"
        sub="Every message pushed to herald. Each is stored byte for byte before the sender gets its 202."
        actions={<CurlButton path={`/v1/inbound?${query.toString()}`} />}
      />
      <div className="filterbar">
        <QueryInput
          key={q}
          keys={INBOUND_QUERY_KEYS}
          placeholder="Search, or filter like from:morgan.diaz@example.net subject:invoice"
          ariaLabel="Search inbound messages"
          testId="inbound-search"
        />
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
              <span className="n">{facetCount(f.value)}</span>
            </button>
          ))}
        </div>
      </div>

      {list.isError ? (
        <ErrorState error={list.error} retry={() => void list.refetch()} />
      ) : !list.data ? (
        <Loading rows={6} />
      ) : rows.length === 0 ? (
        hasFilters ? (
          <Empty title={onlyFailed ? "Nothing failed" : `No ${status ?? "matching"} messages`} action={<Button variant="secondary" onClick={() => setParams({}, { replace: true })}>Show all</Button>}>
            {onlyFailed
              ? "Every message herald received was parsed and routed."
              : `Nothing ${status ? `with status ${status}` : ""} ${from ? `from “${from}”` : ""} ${to ? `to “${to}”` : ""} ${q ? `matching “${q}”` : ""} ${activeTokens.filter((t) => !["status", "from", "to"].includes(t.key)).map((t) => `${t.key} “${t.value}”`).join(" ")}. Widen the filter to see every message herald received.`}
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
