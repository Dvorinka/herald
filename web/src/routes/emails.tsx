import { ArrowUp, Send } from "lucide-react";
import { AnimatePresence, motion } from "motion/react";
import { useMemo, useRef, useState } from "react";
import { useNavigate, useSearchParams } from "react-router";

import type { Schemas } from "@/api/client";
import { useEmailPulse, useEmails, useLiveArrivals, useStats } from "@/api/queries";
import { TickStrip } from "@/components/brand/devices";
import { Kbd, Mark, Pennant } from "@/components/brand/marks";
import { CurlButton, Empty, ErrorState, LiveIndicator, Loading, PageHead } from "@/components/common";
import { QueryInput } from "@/components/query-input";
import { Button } from "@/components/ui/button";
import { splitArrivals } from "@/lib/arrivals";
import { useListKeys } from "@/lib/keyboard";
import { formatFacetCount, formatHour, formatNumber, formatRelative } from "@/lib/format";
import { useMode } from "@/lib/mode";
import { EMAIL_QUERY_KEYS, paramsToTokens } from "@/lib/query-syntax";
import type { Tincture } from "@/lib/status";
import { useNow } from "@/lib/now";
import { useProject } from "@/lib/project";
import { useShell } from "@/shell/shell-context";

type Status = Schemas["EmailStatus"];
// "in_flight" is the grouped filter value (scheduled + queued + sending), not a stored status.
type FacetValue = Status | "in_flight" | "";
const FACETS: { value: FacetValue; label: string }[] = [
  { value: "", label: "All" },
  { value: "delivered", label: "Delivered" },
  { value: "in_flight", label: "In flight" },
  { value: "sent", label: "Sent" },
  { value: "delayed", label: "Delayed" },
  { value: "bounced", label: "Bounced" },
  { value: "complained", label: "Complained" },
  { value: "failed", label: "Failed" },
  { value: "suppressed", label: "Suppressed" },
];
const isStatus = (v: string | null): v is Exclude<FacetValue, ""> => FACETS.some((f) => f.value !== "" && f.value === v);

const TICK: Partial<Record<Status, Tincture>> = { delivered: "argent", delayed: "or", bounced: "gules", complained: "purpure", failed: "sable", suppressed: "sable" };

function Pulse() {
  const pulse = useEmailPulse();
  const stats = useStats("24h");
  const list = pulse.data?.data ?? [];
  if (list.length === 0) return null;
  const counts = list.reduce<Record<string, number>>((m, e) => ({ ...m, [e.status]: (m[e.status] ?? 0) + 1 }), {});
  const ticks = list.toReversed().map((e) => ({ key: e.id, tincture: TICK[e.status] ?? ("none" as const), title: `${e.status}: ${e.to[0] ?? ""}` }));
  const summary = Object.entries(counts).map(([k, n]) => `${n} ${k}`).join(", ");
  return (
    <section className="pulse" aria-label={`Last ${list.length} emails`}>
      <div className="k">
        <b>{stats.data ? formatNumber(stats.data.totals.sent) : "-"}</b>last 24 hours
      </div>
      <div className="min-w-0">
        <TickStrip ticks={ticks} label={`Last ${list.length} emails, oldest on the left: ${summary}`} />
        <div className="row subtle mt-2 justify-between text-sm">
          <span>{list.length} emails ago</span>
          <span className="live">Now</span>
        </div>
      </div>
    </section>
  );
}

export default function Emails() {
  const project = useProject();
  const navigate = useNavigate();
  const { openSendTest } = useShell();
  const [params, setParams] = useSearchParams();
  const statusParam = params.get("status");
  const status = isStatus(statusParam) ? statusParam : undefined;
  const q = params.get("q") ?? "";
  const from = params.get("from") ?? "";
  const domain = params.get("domain") ?? "";
  const tokenParam = (key: string) => params.get(key) ?? "";
  const tag = tokenParam("tag");
  const to = tokenParam("to");
  const provider = tokenParam("provider");
  const subject = tokenParam("subject");
  const id = tokenParam("id");
  const after = tokenParam("after");
  const before = tokenParam("before");
  const mode = useMode();
  const isTest = mode === "test";
  const search = useRef<HTMLInputElement>(null);
  const emails = useEmails({
    status,
    q,
    tag: tag || undefined,
    to: to || undefined,
    from: from || undefined,
    domain: domain || undefined,
    provider: provider || undefined,
    subject: subject || undefined,
    id: id || undefined,
    after: after || undefined,
    before: before || undefined,
    mode,
  });
  const streamState = useLiveArrivals("emails");
  const now = useNow(60_000);
  const rows = useMemo(() => emails.data?.pages.flatMap((p) => p.data) ?? [], [emails.data]);
  const statusCounts = emails.data?.pages[0]?.status_counts ?? {};
  const facetCount = (value: FacetValue) =>
    // The derived in_flight key must not double-count into All.
    formatFacetCount(value === "" ? Object.entries(statusCounts).reduce((a, [k, c]) => a + (k === "in_flight" ? 0 : c), 0) : (statusCounts[value] ?? 0));

  // New arrivals wait behind a button so rows never move under the cursor.
  // Both reset when the filter changes (adjusted during render, not in an effect).
  const filterKey = `${status ?? ""}|${q}|${from}|${domain}|${tag}|${to}|${provider}|${subject}|${id}|${after}|${before}|${mode}`;
  const [seen, setSeen] = useState(filterKey);
  const [since, setSince] = useState<string | null>(null);
  const [sel, setSel] = useState(0);
  if (seen !== filterKey) {
    setSeen(filterKey);
    setSince(null);
    setSel(0);
  }
  if (since === null && rows[0] && !emails.isPlaceholderData) setSince(rows[0].created_at);
  const { fresh: freshRows, shown } = splitArrivals(rows, (r) => r.created_at, since);
  const fresh = freshRows.length;

  // Esc from a detail lands back here with its row selected (?sel=, ui.md 1.5).
  const focusId = params.get("sel");
  const [focusSeen, setFocusSeen] = useState<string | null>(null);
  if (focusId && focusId !== focusSeen && shown.length > 0) {
    const i = shown.findIndex((r) => r.id === focusId);
    if (i >= 0 || !emails.isPlaceholderData) {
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
      if (row) void navigate(`/p/${project}/emails/${row.id}${isTest ? "?mode=test" : ""}`);
    },
    onRefresh: () => {
      if (fresh > 0) setSince(rows[0]?.created_at ?? null);
      else void emails.refetch();
    },
    searchRef: search,
    copyId: shown[sel]?.id,
  });

  const setFilter = (k: string, v: string) => {
    const next = new URLSearchParams(params);
    if (v) next.set(k, v);
    else next.delete(k);
    next.delete("sel");
    setParams(next, { replace: true });
  };

  const query = new URLSearchParams({
    limit: "50",
    ...(status ? { status } : {}),
    ...(q ? { q } : {}),
    ...(tag ? { tag } : {}),
    ...(to ? { to } : {}),
    ...(from ? { from } : {}),
    ...(domain ? { domain } : {}),
    ...(provider ? { provider } : {}),
    ...(subject ? { subject } : {}),
    ...(id ? { id } : {}),
    ...(after ? { after } : {}),
    ...(before ? { before } : {}),
    ...(isTest ? { mode: "test" } : {}),
  });
  const activeTokens = paramsToTokens(params, EMAIL_QUERY_KEYS);
  const hasFilters = activeTokens.length > 0 || q !== "";

  return (
    <>
      <PageHead
        title="Emails"
        sub={isTest ? "Test-mode sends herald recorded but never delivered. Nothing here reached a provider." : "Every message herald sent for you, and where it is now."}
        actions={
          <>
            <CurlButton path={`/v1/emails?${query.toString()}`} />
            <Button onClick={openSendTest}><Send />Send test email</Button>
          </>
        }
      />
      {!isTest && <Pulse />}
      <div className="filterbar">
        <QueryInput
          key={q}
          keys={EMAIL_QUERY_KEYS}
          placeholder="Search, or filter like status:bounced domain:mail.acme.test"
          ariaLabel="Search emails"
          testId="email-search"
          shortcut
          inputRef={search}
        />
        <div className="facets basis-full" role="group" aria-label="Status">
          {FACETS.map((f) => (
            <button key={f.label} type="button" className="chip" aria-pressed={(status ?? "") === f.value} onClick={() => setFilter("status", f.value)} data-testid={`facet-${f.value || "all"}`}>
              {f.value && <Mark status={f.value} label="" />}
              {f.label}
              <span className="n">{facetCount(f.value)}</span>
            </button>
          ))}
        </div>
        <LiveIndicator state={streamState} testId="emails-live" />
      </div>

      {fresh > 0 && (
        <div className="newbar">
          <Button variant="secondary" size="sm" onClick={() => setSince(rows[0]?.created_at ?? null)} data-testid="show-new">
            <ArrowUp />
            {fresh} new {fresh === 1 ? "email" : "emails"}
          </Button>
        </div>
      )}

      {emails.isError ? (
        <ErrorState error={emails.error} retry={() => void emails.refetch()} />
      ) : !emails.data ? (
        <Loading rows={6} />
      ) : shown.length === 0 ? (
        hasFilters ? (
          <Empty title="No emails match" action={<Button variant="secondary" onClick={() => setParams(isTest ? { mode: "test" } : {}, { replace: true })}>Clear filters</Button>}>
            Nothing {status ? `with status ${status}` : ""} {q ? `matching “${q}”` : ""} {from ? `from “${from}”` : ""} {domain ? `at domain “${domain}”` : ""} {activeTokens.filter((t) => !["status", "from", "domain"].includes(t.key)).map((t) => `${t.key} “${t.value}”`).join(" ")}. {isTest ? "herald keeps every test-mode send it recorded, so widen the filter to see more." : "herald keeps every email it sent, so widen the filter to see more."}
          </Empty>
        ) : isTest ? (
          <Empty title="Nothing in the sandbox yet">
            Sends made with a test-mode key (<span className="mono">hk_test_…</span>) show up here instead of reaching a provider. The Sandbox screen holds the same mail as an inbox.
          </Empty>
        ) : (
          <Empty title="No emails yet" action={<Button onClick={openSendTest}><Send />Send test email</Button>}>
            Emails show up here the moment your code calls POST /v1/emails, with every step after.
          </Empty>
        )
      ) : (
        <div className="list" style={{ opacity: emails.isPlaceholderData ? 0.6 : 1 }}>
          <table className="table table-stack" aria-label="Emails" data-testid="emails-table">
            <colgroup>
              <col style={{ width: 56 }} />
              <col />
              <col style={{ width: "28%" }} className="hide-sm" />
              <col style={{ width: 96 }} />
            </colgroup>
            <thead>
              <tr>
                <th scope="col">Status</th>
                <th scope="col">Recipient and subject</th>
                <th scope="col">Tag</th>
                <th scope="col" className="num">Sent</th>
              </tr>
            </thead>
            <tbody>
              <AnimatePresence initial={false}>
                {shown.map((e, i) => {
                  const [tk, tv] = Object.entries(e.tags)[0] ?? [];
                  return (
                    <motion.tr
                      key={e.id}
                      layout="position"
                      initial={{ opacity: 0, y: -8 }}
                      animate={{ opacity: 1, y: 0 }}
                      exit={{ opacity: 0 }}
                      transition={{ type: "spring", duration: 0.3, bounce: 0 }}
                      aria-selected={i === sel}
                      onClick={() => void navigate(`/p/${project}/emails/${e.id}${isTest ? "?mode=test" : ""}`)}
                      onMouseEnter={() => setSel(i)}
                      data-testid="email-row"
                    >
                      <td><Mark status={e.status} /></td>
                      <td>
                        <a className="two" href={`/p/${project}/emails/${e.id}${isTest ? "?mode=test" : ""}`} onClick={(ev) => ev.preventDefault()} tabIndex={-1}>
                          <span>{e.to[0]}{e.to.length > 1 ? ` +${e.to.length - 1}` : ""}</span>
                          <span className="s">{e.subject}</span>
                        </a>
                      </td>
                      <td data-sm="hide">{tk && tv !== undefined && <Pennant k={tk} v={tv} />}</td>
                      <td className="num subtle" data-sm="end" title={new Date(e.created_at).toLocaleString()}>
                        {now - new Date(e.created_at).getTime() < 86_400_000 ? formatHour(e.created_at) : formatRelative(e.created_at, now)}
                      </td>
                    </motion.tr>
                  );
                })}
              </AnimatePresence>
            </tbody>
          </table>
          <div className="list-foot">
            <span>
              {shown.length} shown
              {emails.hasNextPage && (
                <>
                  {" - "}
                  <button type="button" className="link inline-flex min-h-6 items-center underline decoration-border-strong underline-offset-3" onClick={() => void emails.fetchNextPage()} disabled={emails.isFetchingNextPage} data-testid="load-more">
                    {emails.isFetchingNextPage ? "Loading" : "Load more"}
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
