import { Select } from "@/components/ui/select";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowLeft, MessageSquareText, Plus, Search, Send } from "lucide-react";
import { useState, type FormEvent } from "react";
import { Link } from "react-router";
import { toast } from "sonner";

import { CurlButton, Empty, ErrorState, Loading, PageHead } from "@/components/common";
import { Status } from "@/components/brand/marks";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { formatDateTime, formatRelative } from "@/lib/format";
import { t, tn, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";
import { createSmsMessage, getSmsConversation, listSmsConversations, measureSmsBody, type SmsConversationItem, type SmsConversationSummary } from "@/lib/sms";
import { SendSmsDialog, SmsInboundActionWord, SmsStatusWord, canSendSms, errorText, senderName, useProjectRole, useSmsSenders } from "./sms-shared";

function SegmentCounter({ body }: { body: string }) {
  useLocale();
  const stats = measureSmsBody(body);
  return (
    <span className={`text-xs tabular-nums ${stats.overLimit ? "text-gules-text" : "text-fg-subtle"}`} data-testid="sms-segment-counter">
      {t("{encoding} · {chars} chars · {segments} segment(s)", {
        encoding: stats.encoding,
        chars: stats.chars,
        segments: stats.segments,
      })}
      {stats.units > 0 && !stats.overLimit ? ` (${stats.remaining} ${t("left")})` : ""}
      {stats.overLimit ? ` · ${t("Max 1,600 characters")}` : ""}
    </span>
  );
}

function ConversationBubble({
  item,
  project,
  senders,
}: {
  item: SmsConversationItem;
  project: string;
  senders: ReturnType<typeof useSmsSenders>["data"];
}) {
  useLocale();
  const outbound = item.direction === "outbound";
  return (
    <li className={`flex ${outbound ? "justify-end" : "justify-start"}`} data-testid="sms-conv-message" data-direction={item.direction}>
      <div
        className={`grid max-w-[85%] gap-1.5 rounded-2xl border px-4 py-3 text-sm ${
          outbound ? "border-border-strong bg-bg-raised" : "border-border bg-bg-sunken"
        }`}
      >
        <div className="flex flex-wrap items-center gap-2 text-xs text-fg-subtle">
          <span className="font-medium text-fg">{outbound ? t("Outbound") : t("Inbound")}</span>
          <span>{senderName(senders?.data ?? [], item.sender_id)}</span>
          <span title={formatDateTime(item.created_at)}>{formatRelative(item.created_at)}</span>
        </div>
        <p className="whitespace-pre-wrap break-words text-fg">{item.body}</p>
        {item.media_urls.length > 0 && (
          <div className="grid gap-0.5 text-xs">
            {item.media_urls.map((u) => (
              <a key={u} className="link break-all font-mono" href={u} target="_blank" rel="noreferrer">{u}</a>
            ))}
          </div>
        )}
        {item.last_error && <p className="text-xs text-gules-text">{item.last_error}</p>}
        <div className="flex flex-wrap items-center justify-between gap-2 pt-0.5 text-xs">
          {outbound && item.status ? (
            <SmsStatusWord status={item.status} />
          ) : item.action ? (
            <SmsInboundActionWord action={item.action} />
          ) : (
            <span />
          )}
          {outbound ? (
            <Link className="link font-mono" to={`/p/${project}/sms/${item.id}`}>{item.id}</Link>
          ) : item.keyword ? (
            <span className="chip">{item.keyword}</span>
          ) : null}
        </div>
      </div>
    </li>
  );
}

export default function SmsConversations() {
  useLocale();
  const project = useProject();
  const qc = useQueryClient();
  const role = useProjectRole();
  const canSend = canSendSms(role);
  const senders = useSmsSenders();
  const senderRows = senders.data?.data ?? [];
  const enabledSenders = senderRows.filter((s) => s.enabled);

  const [senderFilter, setSenderFilter] = useState("");
  const [searchDraft, setSearchDraft] = useState("");
  const [search, setSearch] = useState("");
  const [selectedPeer, setSelectedPeer] = useState<string | null>(null);
  const [composeOpen, setComposeOpen] = useState(false);

  const [replyBody, setReplyBody] = useState("");
  const [replySenderId, setReplySenderId] = useState("");
  const [sending, setSending] = useState(false);
  const [replyError, setReplyError] = useState<string | null>(null);

  const listQuery = useQuery({
    queryKey: ["sms-conversations", project, senderFilter, search],
    queryFn: () => listSmsConversations(project, { sender_id: senderFilter || undefined, q: search || undefined, limit: 100 }),
    staleTime: 5_000,
  });
  const conversations: SmsConversationSummary[] = listQuery.data?.data ?? [];
  const activePeer = selectedPeer ?? conversations[0]?.peer_number ?? null;

  const detailQuery = useQuery({
    queryKey: ["sms-conversation", project, activePeer ?? ""],
    queryFn: () => getSmsConversation(project, activePeer ?? "", 100),
    enabled: activePeer !== null,
    staleTime: 5_000,
  });

  const activeSummary = conversations.find((c) => c.peer_number === activePeer) ?? null;
  const stats = measureSmsBody(replyBody);
  const defaultReplySender =
    replySenderId ||
    enabledSenders.find((s) => s.id === activeSummary?.sender_id)?.id ||
    enabledSenders[0]?.id ||
    "";

  const submitReply = async (e: FormEvent) => {
    e.preventDefault();
    if (!activePeer || !replyBody.trim() || stats.overLimit) return;
    setSending(true);
    setReplyError(null);
    try {
      const created = await createSmsMessage(project, {
        to: activePeer,
        body: replyBody,
        ...(defaultReplySender ? { senderId: defaultReplySender } : {}),
      });
      setReplyBody("");
      void qc.invalidateQueries({ queryKey: ["sms-conversations", project] });
      void qc.invalidateQueries({ queryKey: ["sms-conversation", project, activePeer] });
      void qc.invalidateQueries({ queryKey: ["sms-messages", project] });
      toast.success(t("SMS queued"), { description: `${created.to} · ${created.status}` });
    } catch (err) {
      setReplyError(errorText(err));
    } finally {
      setSending(false);
    }
  };

  return (
    <div className="grid gap-5">
      <PageHead
        title={t("SMS conversations")}
        sub={t("Two-way SMS threads grouped by phone number, with suppression status and inline reply.")}
        actions={
          <>
            <CurlButton method="GET" path="/v1/sms/conversations" />
            <Button disabled={!canSend} onClick={() => setComposeOpen(true)} data-testid="sms-conv-new">
              <Plus className="size-4" /> {t("New SMS")}
            </Button>
          </>
        }
      />

      <div className="flex flex-wrap items-center gap-2">
        <Select
          className="h-9 rounded-md border border-border bg-bg px-3 text-sm"
          value={senderFilter}
          onChange={(e) => setSenderFilter(e.target.value)}
          aria-label={t("Sender")}
          data-testid="sms-conv-sender-filter"
        >
          <option value="">{t("All senders")}</option>
          {senderRows.map((s) => (
            <option key={s.id} value={s.id}>{s.name}</option>
          ))}
        </Select>
        <form
          className="relative w-full sm:ms-auto sm:w-auto"
          onSubmit={(e) => {
            e.preventDefault();
            setSearch(searchDraft.trim());
          }}
        >
          <Search className="pointer-events-none absolute start-3 top-1/2 size-4 -translate-y-1/2 text-fg-subtle" />
          <Input
            value={searchDraft}
            onChange={(e) => setSearchDraft(e.target.value)}
            placeholder={t("Search by number or message")}
            aria-label={t("Search by number or message")}
            className="w-full ps-9 sm:w-64"
            data-testid="sms-conv-search"
          />
        </form>
      </div>

      {listQuery.isError ? (
        <ErrorState error={listQuery.error} retry={() => void listQuery.refetch()} />
      ) : listQuery.isPending ? (
        <Loading rows={5} />
      ) : conversations.length === 0 ? (
        <Empty
          title={t("No SMS conversations yet")}
          action={
            canSend ? (
              <Button onClick={() => setComposeOpen(true)}>
                <Plus className="size-4" /> {t("New SMS")}
              </Button>
            ) : undefined
          }
        >
          {t("Send a message or receive an inbound SMS reply to start a conversation thread.")}
        </Empty>
      ) : (
        <div className="grid gap-4 lg:grid-cols-[340px_1fr]" data-testid="sms-conversations-layout">
          <div className={`card card-flush overflow-hidden ${selectedPeer ? "hidden lg:block" : "block"}`}>
            <ul className="divide-y divide-border" aria-label={t("Conversations")} data-testid="sms-conversations-list">
              {conversations.map((conv) => {
                const active = conv.peer_number === activePeer;
                return (
                  <li key={conv.peer_number}>
                    <button
                      type="button"
                      className={`grid w-full gap-1 px-4 py-3 text-left transition-colors hover:bg-bg-hover ${
                        active ? "bg-bg-selected shadow-[inset_3px_0_0_var(--fg)]" : ""
                      }`}
                      onClick={() => setSelectedPeer(conv.peer_number)}
                      aria-current={active ? "true" : undefined}
                      data-testid="sms-conv-row"
                    >
                      <div className="flex items-center justify-between gap-2">
                        <span className="truncate font-mono text-sm font-medium text-fg">{conv.peer_number}</span>
                        <span className="shrink-0 text-xs text-fg-subtle">{formatRelative(conv.last_at)}</span>
                      </div>
                      <p className="truncate text-xs text-fg-muted">
                        <span className="font-medium text-fg-subtle">{conv.last_direction === "inbound" ? t("In") : t("Out")}:</span>{" "}
                        {conv.last_body}
                      </p>
                      <div className="flex items-center justify-between gap-2 text-xs text-fg-subtle">
                        <span className="tabular-nums">{tn(conv.message_count, "{count} message")}</span>
                        {conv.suppressed ? (
                          <Status status="suppressed">{t("Opted out")}</Status>
                        ) : (
                          <span>{senderName(senderRows, conv.sender_id)}</span>
                        )}
                      </div>
                    </button>
                  </li>
                );
              })}
            </ul>
          </div>

          <div className={`card flex min-w-0 flex-col gap-4 ${selectedPeer ? "flex" : "hidden lg:flex"}`} data-testid="sms-conversation-pane">
            {activePeer ? (
              <>
                <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border pb-3">
                  <div className="flex min-w-0 items-center gap-2">
                    <Button
                      variant="ghost"
                      size="sm"
                      className="lg:hidden"
                      onClick={() => setSelectedPeer(null)}
                      data-testid="sms-conv-back"
                    >
                      <ArrowLeft className="size-4" /> {t("Back")}
                    </Button>
                    <MessageSquareText className="size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
                    <h2 className="truncate font-mono text-base font-semibold">{activePeer}</h2>
                    {(detailQuery.data?.suppressed ?? activeSummary?.suppressed) && (
                      <Status status="suppressed">{t("Opted out")}</Status>
                    )}
                  </div>
                  <Link className="link text-xs" to={`/p/${project}/suppressions`}>
                    {t("Manage suppressions")}
                  </Link>
                </div>

                {(detailQuery.data?.suppressed ?? activeSummary?.suppressed) && (
                  <div className="notice t-argent" data-testid="sms-conv-suppressed-notice">
                    <div className="title">{t("This number is suppressed")}</div>
                    <div className="text">{t("Outbound replies will be recorded as suppressed and never handed to a provider until the number opts back in.")}</div>
                  </div>
                )}

                {detailQuery.isError ? (
                  <ErrorState error={detailQuery.error} retry={() => void detailQuery.refetch()} />
                ) : detailQuery.isPending ? (
                  <Loading rows={4} />
                ) : (
                  <ol className="grid max-h-[520px] gap-3 overflow-y-auto pe-1" aria-label={t("Conversation messages")} data-testid="sms-conv-thread">
                    {detailQuery.data.messages.map((item) => (
                      <ConversationBubble key={item.id} item={item} project={project} senders={senders.data} />
                    ))}
                  </ol>
                )}

                <form className="grid gap-3 border-t border-border pt-3" onSubmit={(e) => void submitReply(e)}>
                  <Textarea
                    value={replyBody}
                    onChange={(e) => setReplyBody(e.target.value)}
                    placeholder={t("Write a reply...")}
                    aria-label={t("Reply message")}
                    rows={3}
                    disabled={!canSend || enabledSenders.length === 0}
                    data-testid="sms-conv-reply-input"
                  />
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex flex-wrap items-center gap-3">
                      <Select
                        className="h-9 rounded-md border border-border bg-bg px-3 text-sm"
                        value={defaultReplySender}
                        onChange={(e) => setReplySenderId(e.target.value)}
                        aria-label={t("Reply sender")}
                        disabled={!canSend || enabledSenders.length === 0}
                        data-testid="sms-conv-reply-sender"
                      >
                        {enabledSenders.map((s) => (
                          <option key={s.id} value={s.id}>{s.name}</option>
                        ))}
                      </Select>
                      <SegmentCounter body={replyBody} />
                    </div>
                    <Button
                      type="submit"
                      disabled={!canSend || sending || !replyBody.trim() || stats.overLimit || enabledSenders.length === 0}
                      data-testid="sms-conv-reply-send"
                    >
                      <Send className="size-4" /> {sending ? t("Sending…") : t("Send reply")}
                    </Button>
                  </div>
                  {replyError && <p className="text-sm text-gules-text" role="alert">{replyError}</p>}
                </form>
              </>
            ) : (
              <Empty title={t("Select a conversation")}>{t("Pick a phone number on the left to inspect its history and reply.")}</Empty>
            )}
          </div>
        </div>
      )}

      <SendSmsDialog
        open={composeOpen}
        onOpenChange={setComposeOpen}
        senders={senderRows}
        onSent={(created) => {
          setSelectedPeer(created.to);
          void qc.invalidateQueries({ queryKey: ["sms-conversations", project] });
          void qc.invalidateQueries({ queryKey: ["sms-conversation", project, created.to] });
        }}
      />
    </div>
  );
}
