import { ArrowUp, Send } from "lucide-react";
import { AnimatePresence, m } from "motion/react";
import { useMemo, useRef, useState } from "react";
import { useNavigate, useSearchParams } from "react-router";

import type { Schemas } from "@/api/client";
import { useEmailPulse, useEmails } from "@/api/queries/emails";
import { useLiveArrivals } from "@/api/queries/events";
import { Kbd, Mark, Pennant } from "@/components/brand/marks";
import { Recent } from "@/components/brand/recent";
import { CurlButton, Empty, ErrorState, LiveIndicator, Loading, PageHead } from "@/components/common";
import { QueryInput } from "@/components/query-input";
import { Button } from "@/components/ui/button";
import { splitArrivals } from "@/lib/arrivals";
import { formatUsd, formatUsdRate, loadCostPreferences } from "@/lib/cost";
import { useListKeys } from "@/lib/keyboard";
import { formatDateTime, formatFacetCount, formatHour, formatNumber, formatRelative } from "@/lib/format";
import { t, tn, tText, useLocale } from "@/lib/i18n";
import { estimatedEmailCost } from "@/lib/message-overview";
import { modeSuffix, useMode } from "@/lib/mode";
import { useUIPrefs } from "@/lib/theme";
import { EMAIL_QUERY_KEYS, paramsToTokens } from "@/lib/query-syntax";
import { statusOf } from "@/lib/status";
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

function Pulse() {
  useLocale();
  const project = useProject();
  const mode = useMode();
  const list = useEmailPulse().data?.data ?? [];
  return (
    <Recent
      label={t("Last {count} emails", { count: formatNumber(list.length) })}
      items={list.map((e) => ({ id: e.id, status: e.status, title: `${e.to[0] ?? e.id}: ${statusOf(e.status).label}`, to: `/p/${project}/emails/${e.id}${modeSuffix(mode)}` }))}
    />
  );
}

export default function Emails() {
  useLocale();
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
  const apiKeyId = tokenParam("api_key_id");
  const subject = tokenParam("subject");
  const id = tokenParam("id");
  const after = tokenParam("after");
  const before = tokenParam("before");
  const mode = useMode();
  const isTest = mode === "test";
  const { prefs, update: updatePrefs } = useUIPrefs();
  const savedFilters = prefs.saved_email_filters ?? [];
  const search = useRef<HTMLInputElement>(null);
  const emails = useEmails({
    status,
    q,
    tag: tag || undefined,
    to: to || undefined,
    from: from || undefined,
    domain: domain || undefined,
    provider: provider || undefined,
    apiKeyId: apiKeyId || undefined,
    subject: subject || undefined,
    id: id || undefined,
    after: after || undefined,
    before: before || undefined,
    mode,
  });
  const streamState = useLiveArrivals("emails");
  const now = useNow(60_000);
  const rates = useMemo(() => loadCostPreferences().rates, []);
  const rows = useMemo(() => emails.data?.pages.flatMap((p) => p.data) ?? [], [emails.data]);
  const statusCounts = emails.data?.pages[0]?.status_counts ?? {};
  const facetCount = (value: FacetValue) =>
    // The derived in_flight key must not double-count into All.
    formatFacetCount(value === "" ? Object.entries(statusCounts).reduce((a, [k, c]) => a + (k === "in_flight" ? 0 : c), 0) : (statusCounts[value] ?? 0));

  // New arrivals wait behind a button so rows never move under the cursor.
  // Both reset when the filter changes (adjusted during render, not in an effect).
  const filterKey = `${status ?? ""}|${q}|${from}|${domain}|${tag}|${to}|${provider}|${apiKeyId}|${subject}|${id}|${after}|${before}|${mode}`;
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
    ...(apiKeyId ? { api_key_id: apiKeyId } : {}),
    ...(subject ? { subject } : {}),
    ...(id ? { id } : {}),
    ...(after ? { after } : {}),
    ...(before ? { before } : {}),
    ...(isTest ? { mode: "test" } : {}),
  });
  const activeTokens = paramsToTokens(params, EMAIL_QUERY_KEYS);
  const hasFilters = activeTokens.length > 0 || q !== "";
  const filterBits = [t("Nothing")];
  if (status) filterBits.push(t("with status {status}", { status }));
  if (q) filterBits.push(t("matching “{q}”", { q }));
  if (from) filterBits.push(t("from “{from}”", { from }));
  if (domain) filterBits.push(t("at domain “{domain}”", { domain }));
  for (const token of activeTokens.filter((x) => !["status", "from", "domain"].includes(x.key))) {
    filterBits.push(`${token.key} “${token.value}”`);
  }
  const filterSentence = `${filterBits.join(" ")}. ${isTest ? t("herald keeps every test-mode send it recorded, so widen the filter to see more.") : t("herald keeps every email it sent, so widen the filter to see more.")}`;

  return (
    <>
      <PageHead
        title={t("Emails")}
        sub={isTest ? t("Test-mode sends herald recorded but never delivered. Nothing here reached a provider.") : t("Every message herald sent for you, and where it is now.")}
        actions={
          <>
            <CurlButton path={`/v1/emails?${query.toString()}`} />
            <Button onClick={openSendTest}><Send />{t("Send test email")}</Button>
          </>
        }
      />
      {!isTest && <Pulse />}
      <div className="filterbar">
        {hasFilters && (
          <Button
            variant="secondary"
            size="sm"
            onClick={() => {
              const name = q || status || "Filter";
              const queryStr = params.toString();
              if (!savedFilters.some((f) => f.query === queryStr)) {
                updatePrefs({ saved_email_filters: [...savedFilters.slice(-9), { name, query: queryStr }] });
              }
            }}
            data-testid="save-email-filter"
          >
            {t("Save filter")}
          </Button>
        )}
        {savedFilters.map((f) => (
          <span key={f.query} className="inline-flex items-center gap-1 rounded-full border border-border bg-bg-sunken px-2.5 py-1 text-xs">
            <button type="button" className="hover:underline" onClick={() => setParams(new URLSearchParams(f.query), { replace: true })}>
              {f.name}
            </button>
            <button
              type="button"
              className="text-fg-subtle hover:text-fg"
              aria-label={t("Remove saved filter")}
              onClick={() => updatePrefs({ saved_email_filters: savedFilters.filter((x) => x.query !== f.query) })}
            >
              x
            </button>
          </span>
        ))}
        <QueryInput
          key={q}
          keys={EMAIL_QUERY_KEYS}
          placeholder={t("Search, or filter like status:bounced domain:mail.acme.test")}
          ariaLabel={t("Search emails")}
          testId="email-search"
          shortcut
          inputRef={search}
        />
        <div className="facets basis-full" role="group" aria-label={t("Status")}>
          {FACETS.map((f) => (
            <button key={f.label} type="button" className="chip" aria-pressed={(status ?? "") === f.value} onClick={() => setFilter("status", f.value)} data-testid={`facet-${f.value || "all"}`}>
              {f.value && <Mark status={f.value} label="" />}
              {tText(f.label)}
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
            {tn(fresh, "{count} new email")}
          </Button>
        </div>
      )}

      {emails.isError ? (
        <ErrorState error={emails.error} retry={() => void emails.refetch()} />
      ) : !emails.data ? (
        <Loading rows={6} />
      ) : shown.length === 0 ? (
        hasFilters ? (
          <Empty title={t("No emails match")} action={<Button variant="secondary" onClick={() => setParams(isTest ? { mode: "test" } : {}, { replace: true })}>{t("Clear filters")}</Button>}>
            {filterSentence}
          </Empty>
        ) : isTest ? (
          <Empty title={t("Nothing in the sandbox yet")}>
            {t("Sends made with a test-mode key (")}<span className="mono">hk_test_…</span>{t(") show up here instead of reaching a provider. The Sandbox screen holds the same mail as an inbox.")}
          </Empty>
        ) : (
          <Empty title={t("No emails yet")} action={<Button onClick={openSendTest}><Send />{t("Send test email")}</Button>}>
            {t("Emails show up here the moment your code calls POST /v1/emails, with every step after.")}
          </Empty>
        )
      ) : (
        <div className="list" style={{ opacity: emails.isPlaceholderData ? 0.6 : 1 }}>
          <table className="table table-stack" aria-label={t("Emails")} data-testid="emails-table">
            <colgroup>
              <col style={{ width: 56 }} />
              <col />
              <col style={{ width: 220 }} className="hide-sm" />
              <col style={{ width: "24%" }} className="hide-sm" />
              <col style={{ width: 96 }} />
            </colgroup>
            <thead>
              <tr>
                <th scope="col">{t("Status")}</th>
                <th scope="col">{t("Recipient and subject")}</th>
                <th scope="col" className="hide-sm">{t("Overview")}</th>
                <th scope="col" className="hide-sm">{t("Tag")}</th>
                <th scope="col" className="num">{t("Sent")}</th>
              </tr>
            </thead>
            <tbody>
              <AnimatePresence initial={false}>
                {shown.map((e, i) => {
                  const [tk, tv] = Object.entries(e.tags)[0] ?? [];
                  const cost = estimatedEmailCost(e.provider, rates);
                  const attempts = e.attempts ?? 0;
                  return (
                    <m.tr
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
                        <a className="two" href={`/p/${project}/emails/${e.id}${isTest ? "?mode=test" : ""}`} onClick={(ev) => ev.preventDefault()}>
                          <span>{e.to[0]}{e.to.length > 1 ? ` +${e.to.length - 1}` : ""}</span>
                          <span className="s">{e.subject}</span>
                          <span className="overview-sm">
                            {[
                              e.provider ? t("via {provider}", { provider: e.provider.toUpperCase() }) : t("Not handed off"),
                              attempts > 0 ? tn(attempts, "{count} attempt") : "",
                              cost ? formatUsd(cost.perMessageUsd) : "",
                            ].filter(Boolean).join(" · ")}
                          </span>
                        </a>
                      </td>
                      <td data-sm="hide" data-testid="email-overview">
                        <div className="row flex-wrap gap-x-2 gap-y-1 text-xs text-fg-muted">
                          <span>{e.provider ? t("via {provider}", { provider: e.provider.toUpperCase() }) : t("Not handed off")}</span>
                          {attempts > 0 && <><span aria-hidden="true">·</span><span>{tn(attempts, "{count} attempt")}</span></>}
                          {cost && (
                            <>
                              <span aria-hidden="true">·</span>
                              <span className="tabular-nums" title={t("Estimated at {rate} per 1,000 emails", { rate: formatUsdRate(cost.ratePerThousandUsd) })}>
                                {formatUsd(cost.perMessageUsd)}
                              </span>
                            </>
                          )}
                        </div>
                      </td>
                      <td data-sm="hide">{tk && tv !== undefined && <Pennant k={tk} v={tv} />}</td>
                      <td className="num subtle" data-sm="end" title={formatDateTime(e.created_at)}>
                        {now - new Date(e.created_at).getTime() < 86_400_000 ? formatHour(e.created_at) : formatRelative(e.created_at, now)}
                      </td>
                    </m.tr>
                  );
                })}
              </AnimatePresence>
            </tbody>
          </table>
          <div className="list-foot">
            <span>
              {tn(shown.length, "{count} shown")}
              {emails.hasNextPage && (
                <>
                  {" - "}
                  <button type="button" className="link inline-flex min-h-6 items-center underline decoration-border-strong underline-offset-3" onClick={() => void emails.fetchNextPage()} disabled={emails.isFetchingNextPage} data-testid="load-more">
                    {emails.isFetchingNextPage ? t("Loading") : t("Load more")}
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
