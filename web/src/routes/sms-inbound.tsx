import { Select } from "@/components/ui/select";
import { Reply, Search } from "lucide-react";
import { Fragment, useState } from "react";
import { useNavigate, useSearchParams } from "react-router";

import { Recent } from "@/components/brand/recent";
import { CurlButton, Empty, ErrorState, Loading, PageHead, TestModeEmpty } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { formatRelative } from "@/lib/format";
import { t, tText, useLocale } from "@/lib/i18n";
import { getSmsInbound, type SmsInboundMessage } from "@/lib/sms";
import { useMode } from "@/lib/mode";
import { useProject } from "@/lib/project";
import { SMS_INBOUND_ACTIONS, SendSmsDialog, SmsInboundActionWord, canSendSms, senderName, useProjectRole, useSmsInbound, useSmsSenders } from "./sms-shared";

function MediaLinks({ urls }: { urls?: string[] }) {
  useLocale();
  if (!urls || urls.length === 0) return null;
  return (
    <div className="grid gap-1" data-testid="sms-media-links">
      <span className="text-fg-subtle">{t("Attachments")}</span>
      {urls.map((u) => (
        <a key={u} className="link font-mono text-xs break-all" href={u} target="_blank" rel="noreferrer">{u}</a>
      ))}
    </div>
  );
}

function InboundDetail({ message, canReply, onReply }: { message: SmsInboundMessage; canReply: boolean; onReply: (m: SmsInboundMessage) => void }) {
  useLocale();
  return (
    <div className="grid gap-2 py-1 text-sm" data-testid="sms-inbound-detail">
      <p className="whitespace-pre-wrap">{message.body}</p>
      <MediaLinks urls={message.media_urls} />
      <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-fg-subtle">
        <dt>{t("From")}</dt>
        <dd className="font-mono">{message.from_number}</dd>
        <dt>{t("To number")}</dt>
        <dd className="font-mono">{message.to_number ?? "-"}</dd>
        <dt>{t("Keyword")}</dt>
        <dd>{message.keyword ?? "-"}</dd>
        <dt>{t("Provider message id")}</dt>
        <dd className="font-mono">{message.provider_message_id ?? "-"}</dd>
        <dt>{t("Suppressions")}</dt>
        <dd className="font-mono">{message.suppression_id ?? "-"}</dd>
        <dt>{t("Received")}</dt>
        <dd title={message.received_at}>{formatRelative(message.received_at)}</dd>
      </dl>
      {canReply && (
        <div>
          <Button size="sm" onClick={() => onReply(message)} data-testid="sms-inbound-reply">
            <Reply className="size-4" /> {t("Reply")}
          </Button>
        </div>
      )}
    </div>
  );
}

export default function SmsInbound() {
  useLocale();
  const project = useProject();
  const mode = useMode();
  const navigate = useNavigate();
  const role = useProjectRole();
  const canReply = canSendSms(role);
  const [replyTarget, setReplyTarget] = useState<SmsInboundMessage | null>(null);
  const [replyOpen, setReplyOpen] = useState(false);
  const [replyNonce, setReplyNonce] = useState(0);
  const startReply = (msg: SmsInboundMessage) => { setReplyTarget(msg); setReplyNonce((n) => n + 1); setReplyOpen(true); };
  const [params, setParams] = useSearchParams();
  const action = params.get("action") ?? "";
  const senderId = params.get("sender_id") ?? "";
  const q = params.get("q") ?? params.get("from_number") ?? "";
  const [search, setSearch] = useState(q);
  const [expanded, setExpanded] = useState<string | null>(null);
  const [detail, setDetail] = useState<SmsInboundMessage | null>(null);
  const senders = useSmsSenders();
  const inbound = useSmsInbound({
    action: action || undefined,
    senderId: senderId || undefined,
    q: q || undefined,
  });
  const rows = inbound.rows;
  const senderRows = senders.data?.data ?? [];

  const setFilter = (k: string, v: string) => {
    const next = new URLSearchParams(params);
    if (v) next.set(k, v);
    else next.delete(k);
    if (k === "q") next.delete("from_number");
    setParams(next, { replace: true });
  };

  const toggle = (id: string) => {
    if (expanded === id) {
      setExpanded(null);
      setDetail(null);
      return;
    }
    setExpanded(id);
    setDetail(null);
    void getSmsInbound(project, id).then(setDetail).catch(() => undefined);
  };

  if (mode === "test") {
    return (
      <div className="grid gap-5">
        <PageHead title={t("Inbound SMS")} sub={t("Replies and keyword actions received from your SMS senders.")} />
        <TestModeEmpty channel={t("inbound SMS")} onSwitchLive={() => void navigate(`/p/${project}/sms/inbound`)} />
      </div>
    );
  }

  return (
    <div className="grid gap-5">
      <PageHead
        title={t("Inbound SMS")}
        sub={t("Text messages received on your senders. Opt-out keywords automatically suppress the sender number before future sends.")}
        actions={<CurlButton path="/v1/sms/inbound" />}
      />
      <Recent label={t("Recent messages")} items={rows.map((r) => {
          const a = SMS_INBOUND_ACTIONS.find((x) => x.value === r.action);
          return { id: r.id, status: a?.status ?? "received", title: r.from_number, ...(a ? { word: tText(a.label) } : {}) };
        })} />

      <div className="flex flex-wrap items-center gap-2">
        <div className="flex flex-wrap gap-1" role="group" aria-label={t("Action")}>
          <button type="button" className="chip" aria-pressed={action === ""} onClick={() => setFilter("action", "")} data-testid="sms-inbound-facet-all">
            {t("All actions")}
          </button>
          {SMS_INBOUND_ACTIONS.map((a) => (
            <button
              key={a.value}
              type="button"
              className="chip"
              aria-pressed={action === a.value}
              onClick={() => setFilter("action", a.value)}
              data-testid={`sms-inbound-facet-${a.value}`}
            >
              {tText(a.label)}
            </button>
          ))}
        </div>
        <Select
          className="h-9 rounded-md border border-border bg-bg px-3 text-sm"
          value={senderId}
          onChange={(e) => setFilter("sender_id", e.target.value)}
          aria-label={t("Sender")}
          data-testid="sms-inbound-sender-filter"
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
            data-testid="sms-inbound-search-from"
          />
        </form>
      </div>

      {inbound.isError ? (
        <ErrorState error={inbound.error} retry={() => void inbound.refetch()} />
      ) : inbound.isPending ? (
        <Loading rows={5} />
      ) : rows.length === 0 ? (
        <Empty title={t("No inbound SMS match")}>
          {t("Messages received on your senders appear here. An opt-out keyword suppresses that number.")}
        </Empty>
      ) : (
        <div className="card card-flush overflow-hidden">
          <table className="table table-stack" aria-label={t("Inbound SMS")} data-testid="sms-inbound-table">
            <colgroup>
              <col style={{ width: 150 }} />
              <col style={{ width: 170 }} />
              <col />
              <col style={{ width: 120 }} />
              <col style={{ width: 160 }} />
              <col style={{ width: 130 }} />
            </colgroup>
            <thead>
              <tr>
                <th scope="col">{t("Action")}</th>
                <th scope="col">{t("From")}</th>
                <th scope="col">{t("Message")}</th>
                <th scope="col">{t("Keyword")}</th>
                <th scope="col">{t("Sender")}</th>
                <th scope="col">{t("Received")}</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((m) => (
                <Fragment key={m.id}>
                  <tr
                    data-testid="sms-inbound-row"
                    tabIndex={0}
                    aria-expanded={expanded === m.id}
                    onClick={() => toggle(m.id)}
                    onKeyDown={(e) => {
                      if (e.key === "Enter") toggle(m.id);
                    }}
                  >
                    <td><SmsInboundActionWord action={m.action} /></td>
                    <td className="font-mono text-sm">{m.from_number}</td>
                    <td>
                      <span className="two">
                        <span>{m.body}</span>
                        {m.to_number && <span className="s font-mono">→ {m.to_number}</span>}
                      </span>
                    </td>
                    <td>{m.keyword ? <span className="chip" data-testid="sms-inbound-keyword">{m.keyword}</span> : "-"}</td>
                    <td>{senderName(senderRows, m.sender_id)}</td>
                    <td title={m.received_at}>{formatRelative(m.received_at)}</td>
                  </tr>
                  {expanded === m.id && (
                    <tr key={`${m.id}-detail`}>
                      <td colSpan={6}>
                        {detail && detail.id === m.id ? (
                          <InboundDetail message={detail} canReply={canReply} onReply={startReply} />
                        ) : (
                          <InboundDetail message={m} canReply={canReply} onReply={startReply} />
                        )}
                      </td>
                    </tr>
                  )}
                </Fragment>
              ))}
            </tbody>
          </table>
          <div className="list-foot">
            <span>{t("Ignored means no STOP or START keyword matched; the message stays available in Conversations for manual reply.")}</span>
          </div>
        </div>
      )}
      {inbound.hasNextPage && (
        <div className="flex justify-center">
          <Button variant="secondary" onClick={() => void inbound.fetchNextPage()} disabled={inbound.isFetchingNextPage} data-testid="sms-inbound-load-more">
            {inbound.isFetchingNextPage ? t("Loading") : t("Load more")}
          </Button>
        </div>
      )}

      <SendSmsDialog
        key={replyTarget ? `reply-${replyNonce}` : "plain"}
        open={replyOpen}
        onOpenChange={(next) => { setReplyOpen(next); if (!next) setReplyTarget(null); }}
        senders={senderRows}
        replyTo={replyTarget}
        onSent={(created) => void navigate(`/p/${project}/sms/${created.id}`)}
      />
    </div>
  );
}
