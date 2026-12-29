import { Select } from "@/components/ui/select";
import { Plus, Search } from "lucide-react";
import { useState } from "react";
import { useNavigate, useSearchParams } from "react-router";

import { CurlButton, Empty, ErrorState, Loading, PageHead } from "@/components/common";
import { Recent } from "@/components/brand/recent";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { formatRelative } from "@/lib/format";
import { t, tText, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";
import { statusOf } from "@/lib/status";
import { SMS_STATUSES, SendSmsDialog, SmsStatusWord, canSendSms, senderName, useProjectRole, useSmsMessages, useSmsSenders } from "./sms-shared";

export default function SmsMessages() {
  useLocale();
  const project = useProject();
  const navigate = useNavigate();
  const role = useProjectRole();
  const canSend = canSendSms(role);
  const [params, setParams] = useSearchParams();
  const status = params.get("status") ?? "";
  const senderId = params.get("sender_id") ?? "";
  const q = params.get("q") ?? params.get("to") ?? "";
  const [search, setSearch] = useState(q);
  const [sendOpen, setSendOpen] = useState(false);
  const senders = useSmsSenders();
  const messages = useSmsMessages({
    status: status || undefined,
    senderId: senderId || undefined,
    q: q || undefined,
  });
  const rows = messages.rows;
  const senderRows = senders.data?.data ?? [];

  const setFilter = (k: string, v: string) => {
    const next = new URLSearchParams(params);
    if (v) next.set(k, v);
    else next.delete(k);
    if (k === "q") next.delete("to");
    setParams(next, { replace: true });
  };

  return (
    <div className="grid gap-5">
      <PageHead
        title={t("SMS")}
        sub={t("Outbound text messages across carriers and Android gateways, checked against opt-out lists before handoff.")}
        actions={
          <>
            <CurlButton method="POST" path="/v1/sms/messages" body={{ to: "+420 777 000 111", body: "hello" }} />
            <Button disabled={!canSend} onClick={() => setSendOpen(true)} data-testid="open-send-sms">
              <Plus className="size-4" /> {t("Send SMS")}
            </Button>
          </>
        }
      />
      {!canSend && (
        <p className="text-sm text-fg-subtle" data-testid="sms-send-scope-note">
          {t("Sending SMS needs the sms:send scope (or a non-viewer project role).")}
        </p>
      )}

      <Recent label={t("Recent messages")} items={rows.map((r) => ({ id: r.id, status: r.status, title: `${r.to}: ${statusOf(r.status).label}`, to: `/p/${project}/sms/${r.id}` }))} />
      <div className="flex flex-wrap items-center gap-2">
        <div className="flex flex-wrap gap-1" role="group" aria-label={t("Status")}>
          <button type="button" className="chip" aria-pressed={status === ""} onClick={() => setFilter("status", "")} data-testid="sms-facet-all">
            {t("All")}
          </button>
          {SMS_STATUSES.map((s) => (
            <button
              key={s.value}
              type="button"
              className="chip"
              aria-pressed={status === s.value}
              onClick={() => setFilter("status", s.value)}
              data-testid={`sms-facet-${s.value}`}
            >
              {tText(s.label)}
            </button>
          ))}
        </div>
        <Select
          className="h-9 rounded-md border border-border bg-bg px-3 text-sm"
          value={senderId}
          onChange={(e) => setFilter("sender_id", e.target.value)}
          aria-label={t("Sender")}
          data-testid="sms-sender-filter"
        >
          <option value="">{t("All senders")}</option>
          {senderRows.map((s) => (
            <option key={s.id} value={s.id}>{s.name}</option>
          ))}
        </Select>
        <form
          className="relative ms-auto"
          onSubmit={(e) => {
            e.preventDefault();
            setFilter("q", search.trim());
          }}
        >
          <Search className="pointer-events-none absolute start-3 top-1/2 size-4 -translate-y-1/2 text-fg-subtle" />
          <Input
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder={t("Search by number or message")}
            aria-label={t("Search by number or message")}
            className="w-64 ps-9"
            data-testid="sms-search-to"
          />
        </form>
      </div>

      {messages.isError ? (
        <ErrorState error={messages.error} retry={() => void messages.refetch()} />
      ) : messages.isPending ? (
        <Loading rows={5} />
      ) : rows.length === 0 ? (
        <Empty
          title={t("No SMS messages match")}
          action={
            canSend ? (
              <Button onClick={() => setSendOpen(true)} data-testid="open-send-sms-empty">
                <Plus className="size-4" /> {t("Send SMS")}
              </Button>
            ) : undefined
          }
        >
          {t("Messages herald accepts appear here with their sender, attempts and outcome.")}
        </Empty>
      ) : (
        <div className="card card-flush overflow-x-auto">
          <table className="table table-stack sms-table" aria-label={t("SMS messages")} data-testid="sms-messages-table">
            <colgroup>
              <col style={{ width: 130 }} />
              <col style={{ width: 170 }} />
              <col />
              <col style={{ width: 170 }} />
              <col style={{ width: 100 }} />
              <col style={{ width: 130 }} />
            </colgroup>
            <thead>
              <tr>
                <th scope="col">{t("Status")}</th>
                <th scope="col">{t("To")}</th>
                <th scope="col">{t("Message")}</th>
                <th scope="col" data-sm="hide">{t("Sender")}</th>
                <th scope="col" className="num" data-sm="hide">{t("Attempts")}</th>
                <th scope="col" data-sm="end">{t("Created")}</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((m) => (
                <tr
                  key={m.id}
                  data-testid="sms-row"
                  tabIndex={0}
                  onClick={() => void navigate(`/p/${project}/sms/${m.id}`)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") void navigate(`/p/${project}/sms/${m.id}`);
                  }}
                >
                  <td><SmsStatusWord status={m.status} /></td>
                  <td className="font-mono text-sm">{m.to}</td>
                  <td>
                    <span className="two">
                      <span>{m.body}</span>
                      {m.last_error && <span className="s">{m.last_error}</span>}
                    </span>
                  </td>
                  <td data-sm="hide">{senderName(senderRows, m.sender_id)}</td>
                  <td className="num" data-sm="hide">{m.attempts}</td>
                  <td data-sm="end" title={m.created_at}>{formatRelative(m.created_at)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {messages.hasNextPage && (
        <div className="flex justify-center">
          <Button variant="secondary" onClick={() => void messages.fetchNextPage()} disabled={messages.isFetchingNextPage} data-testid="sms-load-more">
            {messages.isFetchingNextPage ? t("Loading") : t("Load more")}
          </Button>
        </div>
      )}

      <SendSmsDialog open={sendOpen} onOpenChange={setSendOpen} senders={senderRows} />
    </div>
  );
}
