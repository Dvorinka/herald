import { ArrowUp, Inbox, RotateCw } from "lucide-react";
import { useMemo, useRef, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router";
import { toast } from "sonner";

import { ApiError, type Schemas } from "@/api/client";
import { useLiveArrivals } from "@/api/queries/events";
import { useBulkReprocessInbound, useInboundList } from "@/api/queries/inbound";
import { Kbd, Mark } from "@/components/brand/marks";
import { Recent } from "@/components/brand/recent";
import { CurlButton, Empty, ErrorState, LiveIndicator, Loading, PageHead, TestModeEmpty } from "@/components/common";
import { QueryInput } from "@/components/query-input";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { splitArrivals } from "@/lib/arrivals";
import { useListKeys } from "@/lib/keyboard";
import { formatBytes, formatDateTime, formatFacetCount, formatHour, formatRelative } from "@/lib/format";
import { t, tn, tText, useLocale } from "@/lib/i18n";
import { inboundAuthChecks } from "@/lib/message-overview";
import { INBOUND_QUERY_KEYS, paramsToTokens } from "@/lib/query-syntax";
import { useMode } from "@/lib/mode";
import { useNow } from "@/lib/now";
import { useProject } from "@/lib/project";
import { statusOf } from "@/lib/status";

import { InboundAddressesDialog } from "./inbound-addresses-dialog";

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
  useLocale();
  const project = useProject();
  const mode = useMode();
  const navigate = useNavigate();
  const [params, setParams] = useSearchParams();
  const statusParam = params.get("status");
  const status = isStatus(statusParam) ? statusParam : undefined;
  const q = params.get("q") ?? "";
  const from = params.get("from") ?? "";
  const to = params.get("to") ?? "";
  const subject = params.get("subject") ?? "";
  const after = params.get("after") ?? "";
  const before = params.get("before") ?? "";
  const list = useInboundList({
    status,
    from: from || undefined,
    to: to || undefined,
    subject: subject || undefined,
    after: after || undefined,
    before: before || undefined,
    q: q || undefined,
  });
  const streamState = useLiveArrivals("inbound");
  const now = useNow(60_000);
  const rows = useMemo(() => list.data?.pages.flatMap((p) => p.data) ?? [], [list.data]);
  const statusCounts = list.data?.pages[0]?.status_counts ?? {};
  const facetCount = (value: Status | "") =>
    formatFacetCount(value === "" ? Object.values(statusCounts).reduce((a, b) => a + b, 0) : (statusCounts[value] ?? 0));
  const open = (id: string) => void navigate(`/p/${project}/inbound/${id}`);
  const [confirm, setConfirm] = useState(false);
  const [addressesOpen, setAddressesOpen] = useState(false);
  const bulk = useBulkReprocessInbound();
  const facetLabel = tText(FACETS.find((f) => f.value === status)?.label ?? "").toLowerCase();

  const runBulk = async () => {
    if (!status) return;
    try {
      const res = await bulk.mutateAsync(status);
      const stillFailed = status === "failed" ? res.reprocessed.filter((r) => r.status === "failed").length : 0;
      const notes = [
        stillFailed > 0 ? tn(stillFailed, "{count} still fails on the same bytes.") : "",
        res.skipped_raw_expired ? tn(res.skipped_raw_expired, "{count} skipped (raw expired).") : "",
        res.next_after ? t("Oldest 100 first; run again for the rest.") : "",
      ].filter(Boolean);
      toast.success(tn(res.reprocessed.length, "Reprocessed {count} {status} message", { status: facetLabel }), notes.length ? { description: notes.join(" ") } : undefined);
      setConfirm(false);
    } catch (err) {
      toast.error(t("Not reprocessed"), { description: err instanceof ApiError ? err.message : t("The request failed.") });
    }
  };

  // New arrivals wait behind a button so rows never move under the cursor,
  // mirroring the Emails list. Both reset when the filter changes (adjusted
  // during render, not in an effect).
  const filterKey = `${status ?? ""}\0${q}\0${from}\0${to}\0${subject}\0${after}\0${before}`;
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

  const setFilter = (k: string, v: string) => {
    const next = new URLSearchParams(params);
    if (v) next.set(k, v);
    else next.delete(k);
    setParams(next, { replace: true });
  };
  const query = new URLSearchParams({
    limit: "50",
    ...(status ? { status } : {}),
    ...(q ? { q } : {}),
    ...(from ? { from } : {}),
    ...(to ? { to } : {}),
    ...(subject ? { subject } : {}),
    ...(after ? { after } : {}),
    ...(before ? { before } : {}),
  });
  const activeTokens = paramsToTokens(params, INBOUND_QUERY_KEYS);
  const hasFilters = activeTokens.length > 0 || q !== "";
  const filterBits = [t("Nothing")];
  if (status) filterBits.push(t("with status {status}", { status }));
  if (from) filterBits.push(t("from “{from}”", { from }));
  if (to) filterBits.push(t("to “{to}”", { to }));
  if (q) filterBits.push(t("matching “{q}”", { q }));
  for (const token of activeTokens.filter((x) => !["status", "from", "to"].includes(x.key))) {
    filterBits.push(`${token.key} “${token.value}”`);
  }
  const filterSentence = `${filterBits.join(" ")}. ${t("herald keeps every message it received, so widen the filter to see more.")}`;
  const onlyFailed = status === "failed" && !from && !to && !subject && !after && !before && !q;

  const searchRef = useRef<HTMLInputElement>(null);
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
    searchRef,
    copyId: shown[sel]?.id,
  });

  if (mode === "test") {
    return (
      <>
        <PageHead title={t("Inbound")} sub={t("Every message pushed to herald. Each is stored byte for byte before the sender gets its 202.")} />
        <TestModeEmpty channel={t("inbound mail")} onSwitchLive={() => void navigate(`/p/${project}/inbound`)} />
      </>
    );
  }

  return (
    <>
      <PageHead
        title={t("Inbound")}
        sub={t("Every message pushed to herald. Each is stored byte for byte before the sender gets its 202.")}
        actions={
          <>
            <CurlButton path={`/v1/inbound?${query.toString()}`} />
            <Button variant="secondary" size="sm" onClick={() => setAddressesOpen(true)} data-testid="open-inbound-addresses">
              <Inbox />
              {t("Inbox addresses")}
            </Button>
          </>
        }
      />
      <Recent label={t("Recent messages")} items={rows.map((r) => ({ id: r.id, status: r.status, title: `${r.subject || r.id}: ${statusOf(r.status).label}`, to: `/p/${project}/inbound/${r.id}` }))} />
      <div className="filterbar">
        <QueryInput
          key={q}
          keys={INBOUND_QUERY_KEYS}
          placeholder={t("Search, or filter like from:morgan.diaz@example.net subject:invoice")}
          ariaLabel={t("Search inbound messages")}
          testId="inbound-search"
          shortcut
          inputRef={searchRef}
        />
        <div className="facets basis-full" role="group" aria-label={t("Status")}>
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
              {tText(f.label)}
              <span className="n">{facetCount(f.value)}</span>
            </button>
          ))}
        </div>
        <LiveIndicator state={streamState} testId="inbound-live" />
        {status && rows.length > 0 && (
          <Button variant="secondary" className="ms-auto" onClick={() => setConfirm(true)} data-testid="reprocess-all">
            <RotateCw />
            {t("Reprocess all")}
          </Button>
        )}
      </div>

      {fresh.length > 0 && (
        <div className="newbar">
          <Button variant="secondary" size="sm" onClick={() => setSince(rows[0]?.received_at ?? null)} data-testid="show-new-inbound">
            <ArrowUp />
            {tn(fresh.length, "{count} new message")}
          </Button>
        </div>
      )}

      <Dialog open={confirm} onOpenChange={setConfirm}>
        <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md">
          <DialogHeader>
            <DialogTitle className="text-lg font-semibold">{t("Reprocess all {status} messages?", { status: facetLabel })}</DialogTitle>
            <DialogDescription>
              {t("Every {status} message in this project is reparsed from its stored bytes, oldest first, at most 100 per run. Run it again for the rest.", { status: facetLabel })}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
            <Button variant="secondary" onClick={() => setConfirm(false)}>{t("Cancel")}</Button>
            <Button onClick={() => void runBulk()} disabled={bulk.isPending} data-testid="bulk-reprocess-confirm">{bulk.isPending ? t("Reprocessing") : t("Reprocess")}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <InboundAddressesDialog open={addressesOpen} onClose={() => setAddressesOpen(false)} />

      {list.isError ? (
        <ErrorState error={list.error} retry={() => void list.refetch()} />
      ) : !list.data ? (
        <Loading rows={6} />
      ) : rows.length === 0 ? (
        hasFilters ? (
          <Empty title={onlyFailed ? t("Nothing failed") : q && !status && !from && !to && !subject && !after && !before ? t("No inbound matches") : t("No {status} messages", { status: status ?? t("matching") })} action={<Button variant="secondary" onClick={() => setParams({}, { replace: true })}>{t("Show all")}</Button>}>
            {onlyFailed ? t("Every message herald received was parsed and routed.") : filterSentence}
          </Empty>
        ) : (
          <Empty
            title={t("No inbound mail yet")}
            action={
              <div className="flex flex-wrap gap-2">
                <Button onClick={() => setAddressesOpen(true)} data-testid="inbound-empty-setup">
                  <Inbox />
                  {t("Set up inbound")}
                </Button>
                <Link className="link inline-flex items-center px-2 text-sm" to={`/p/${project}/setup?role=receiving`}>
                  {t("Add receiving domain")}
                </Link>
              </div>
            }
          >
            {t("Point your MX record or mail worker at POST /v1/inbound. Messages show up here the moment they are stored.")}
          </Empty>
        )
      ) : (
        <div className="list" style={{ opacity: list.isPlaceholderData ? 0.6 : 1 }}>
          <table className="table table-stack" aria-label={t("Inbound messages")} data-testid="inbound-table">
            <colgroup>
              <col style={{ width: 56 }} />
              <col />
              <col style={{ width: 230 }} className="hide-sm" />
              <col style={{ width: "22%" }} className="hide-sm" />
              <col style={{ width: 96 }} className="hide-sm" />
              <col style={{ width: 96 }} />
            </colgroup>
            <thead>
              <tr>
                <th scope="col">{t("Status")}</th>
                <th scope="col">{t("Sender and subject")}</th>
                <th scope="col" className="hide-sm">{t("Overview")}</th>
                <th scope="col" className="hide-sm">{t("To")}</th>
                <th scope="col" className="num hide-sm">{t("Size")}</th>
                <th scope="col" className="num">{t("Received")}</th>
              </tr>
            </thead>
            <tbody>
              {shown.map((m, i) => {
                const auth = inboundAuthChecks(m.auth);
                const allPass = auth.length > 0 && auth.every((c) => c.result === "pass");
                const authText = allPass ? t("SPF/DKIM/DMARC pass") : auth.map((c) => t("{method} {result}", { method: c.method, result: c.result })).join(" · ");
                return (
                <tr key={m.id} aria-selected={i === sel} onClick={() => open(m.id)} onMouseEnter={() => setSel(i)} data-testid="inbound-row">
                  <td><Mark status={m.status} /></td>
                  <td>
                    <a className="two" href={`/p/${project}/inbound/${m.id}`} onClick={(e) => { e.preventDefault(); e.stopPropagation(); open(m.id); }}>
                      <span>{nameOf(m.from)}</span>
                      <span className="s">{m.subject}</span>
                      <span className="overview-sm">
                        {[t("via {provider}", { provider: m.source }), authText, m.route_rule_id ?? ""].filter(Boolean).join(" · ")}
                      </span>
                    </a>
                  </td>
                  <td data-sm="hide" data-testid="inbound-overview">
                    <div className="grid gap-0.5 text-xs leading-4 text-fg-muted">
                      <span>
                        {t("via {provider}", { provider: m.source })}
                        {m.route_rule_id && <><span aria-hidden="true"> · </span><span className="font-mono" title={t("Route")}>{m.route_rule_id}</span></>}
                      </span>
                      {authText && <span>{authText}</span>}
                    </div>
                  </td>
                  <td data-sm="hide" className="subtle">{m.to.join(", ")}</td>
                  <td data-sm="hide" className="num subtle">{formatBytes(m.size_bytes)}</td>
                  <td className="num subtle" data-sm="end" title={formatDateTime(m.received_at)}>
                    {now - new Date(m.received_at).getTime() < 86_400_000 ? formatHour(m.received_at) : formatRelative(m.received_at, now)}
                  </td>
                </tr>
                );
              })}
            </tbody>
          </table>
          <div className="list-foot">
            <span>
              {tn(shown.length, "{count} shown")}
              {list.hasNextPage && (
                <>
                  {" - "}
                  <button type="button" className="link underline decoration-border-strong underline-offset-3" onClick={() => void list.fetchNextPage()} disabled={list.isFetchingNextPage}>
                    {list.isFetchingNextPage ? t("Loading") : t("Load more")}
                  </button>
                </>
              )}
            </span>
            <span className="keys hide-sm">
              <span><Kbd>J</Kbd><Kbd>K</Kbd> {t("Move")}</span>
              <span><Kbd>Enter</Kbd> {t("Open")}</span>
              <span><Kbd>R</Kbd> {t("Refresh")}</span>
              <span><Kbd>?</Kbd> {t("Shortcuts")}</span>
            </span>
          </div>
        </div>
      )}
    </>
  );
}
