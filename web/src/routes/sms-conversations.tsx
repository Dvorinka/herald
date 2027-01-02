import { Select } from "@/components/ui/select";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowLeft, Plus, Search, Send } from "lucide-react";
import { m } from "motion/react";
import { Fragment, useEffect, useRef, useState, type FormEvent } from "react";
import { Link, useNavigate } from "react-router";
import { toast } from "sonner";

import { CurlButton, Empty, ErrorState, Loading, PageHead, TestModeEmpty } from "@/components/common";
import { Arms, Status } from "@/components/brand/marks";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { formatDateTime, formatRelative, isToday } from "@/lib/format";
import { t, tn, useLocale } from "@/lib/i18n";
import { springLayout } from "@/lib/motion";
import { useMode } from "@/lib/mode";
import { useProject } from "@/lib/project";
import { createSmsMessage, getSmsConversation, listSmsConversations, listSmsTemplates, markSmsConversationRead, measureSmsBody, type SmsConversationItem, type SmsConversationSummary } from "@/lib/sms";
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

const dayOf = (iso: string) => new Date(iso).toDateString();

/** "Today", else the date written out. */
function DayMark({ iso }: { iso: string }) {
  useLocale();
  return <li className="day">{isToday(iso) ? t("Today") : formatDateTime(iso).replace(/,?\s+\d{1,2}:\d{2}.*$/, "")}</li>;
}

function Message({ item, project, senders }: { item: SmsConversationItem; project: string; senders: ReturnType<typeof useSmsSenders>["data"] }) {
  useLocale();
  const out = item.direction === "outbound";
  const tone = item.last_error || item.status === "failed" ? " fail" : item.status === "canceled" || item.status === "suppressed" ? " dead" : "";
  return (
    <li className={`msg${out ? " out" : ""}${tone}`} data-testid="sms-conv-message" data-direction={item.direction}>
      <span className="sr-only">{out ? t("Outbound") : t("Inbound")}</span>
      <p className="say">{item.body}</p>
      {item.media_urls.map((u) => <a key={u} className="link mt-1 font-mono text-xs break-all" href={u} target="_blank" rel="noreferrer">{u}</a>)}
      <div className="under">
        {out && item.status ? <SmsStatusWord status={item.status} /> : item.action ? <SmsInboundActionWord action={item.action} /> : null}
        {item.last_error && <span className="text-gules-text">{item.last_error}</span>}
        <span title={formatDateTime(item.created_at)}>{formatRelative(item.created_at)}</span>
        {out ? <Link to={`/p/${project}/sms/${item.id}`} title={`${senderName(senders?.data ?? [], item.sender_id)}, ${item.id}`}>{t("Details")}</Link> : item.keyword ? <span className="val">{item.keyword}</span> : null}
      </div>
    </li>
  );
}

/** The messages under day marks, opened at the newest one. */
function Thread({ messages, project, senders }: { messages: SmsConversationItem[]; project: string; senders: ReturnType<typeof useSmsSenders>["data"] }) {
  useLocale();
  const box = useRef<HTMLDivElement>(null);
  const last = messages.at(-1)?.id;
  useEffect(() => { if (last) box.current?.scrollTo({ top: box.current.scrollHeight }); }, [last]);
  return (
    <div className="convo-body" ref={box}>
      <ol className="thread" aria-label={t("Conversation messages")} data-testid="sms-conv-thread">
        {messages.map((item, i) => {
          const prev = messages[i - 1];
          return (
            <Fragment key={item.id}>
              {(!prev || dayOf(prev.created_at) !== dayOf(item.created_at)) && <DayMark iso={item.created_at} />}
              <Message item={item} project={project} senders={senders} />
            </Fragment>
          );
        })}
      </ol>
    </div>
  );
}

export default function SmsConversations() {
  useLocale();
  const project = useProject();
  const mode = useMode();
  const navigate = useNavigate();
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
  const [olderMessages, setOlderMessages] = useState<SmsConversationItem[]>([]);
  const [olderCursor, setOlderCursor] = useState<string | null>(null);
  const [loadingOlder, setLoadingOlder] = useState(false);

  const templatesQuery = useQuery({
    queryKey: ["sms-templates", project],
    queryFn: () => listSmsTemplates(project),
    staleTime: 30_000,
  });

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
  const activeUnread = activeSummary?.unread_count ?? 0;

  useEffect(() => {
    if (!activePeer || activeUnread <= 0 || mode === "test") return;
    void markSmsConversationRead(project, activePeer)
      .then(() => {
        void qc.invalidateQueries({ queryKey: ["sms-conversations", project] });
        void qc.invalidateQueries({ queryKey: [project, "dashboard-bootstrap"] });
      })
      .catch(() => undefined);
  }, [activePeer, activeUnread, project, qc, mode]);

  const loadOlder = async () => {
    const cursor = olderCursor ?? detailQuery.data?.next_cursor ?? null;
    if (!activePeer || !cursor || loadingOlder) return;
    setLoadingOlder(true);
    try {
      const more = await getSmsConversation(project, activePeer, 100, cursor);
      setOlderMessages((prev) => [...more.messages, ...prev]);
      setOlderCursor(more.next_cursor ?? null);
    } catch {
      toast.error(t("Could not load older messages."));
    } finally {
      setLoadingOlder(false);
    }
  };

  const selectPeer = (peer: string) => {
    setSelectedPeer(peer);
    setOlderMessages([]);
    setOlderCursor(null);
  };
  const suppressed = detailQuery.data?.suppressed ?? activeSummary?.suppressed ?? false;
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

  if (mode === "test") {
    return (
      <div className="grid gap-5">
        <PageHead title={t("SMS conversations")} sub={t("Two-way SMS threads grouped by phone number, with suppression status and inline reply.")} />
        <TestModeEmpty channel={t("SMS conversations")} onSwitchLive={() => void navigate(`/p/${project}/sms/conversations`)} />
      </div>
    );
  }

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
        <div className="convo" data-testid="sms-conversations-layout">
          <ul className={`convo-list ${selectedPeer ? "hidden lg:block" : "block"}`} aria-label={t("Conversations")} data-testid="sms-conversations-list">
            {conversations.map((conv) => {
              const active = conv.peer_number === activePeer;
              return (
                <li key={conv.peer_number}>
                  <button type="button" className="convo-row" onClick={() => selectPeer(conv.peer_number)} aria-current={active ? "true" : undefined} data-testid="sms-conv-row">
                    {active && <m.span layoutId="convo-thumb" className="thumb" transition={springLayout} />}
                    <Arms name={conv.contact_name || conv.peer_number} />
                    <span className="grid min-w-0 gap-0.5">
                      <span className="top">
                        <b className="truncate">{conv.contact_name || conv.peer_number}</b>
                        <span className="flex shrink-0 items-center gap-1.5">
                          {(conv.unread_count ?? 0) > 0 && (
                            <span className="rounded-full bg-fg px-1.5 py-0.5 text-[10px] font-semibold text-fg-inverse" data-testid="sms-conv-unread">
                              {conv.unread_count}
                            </span>
                          )}
                          <time dateTime={conv.last_at}>{formatRelative(conv.last_at)}</time>
                        </span>
                      </span>
                      {conv.contact_name && <span className="mono text-[11px] text-fg-subtle">{conv.peer_number}</span>}
                      <span className="last">{conv.last_direction === "outbound" && <span className="text-fg-subtle">{t("You")}: </span>}{conv.last_body}</span>
                      <span className="sub">{conv.suppressed ? <Status status="suppressed">{t("Opted out")}</Status> : `${senderName(senderRows, conv.sender_id)}, ${tn(conv.message_count, "{count} message")}`}</span>
                    </span>
                  </button>
                </li>
              );
            })}
          </ul>

          <div className={`convo-pane ${selectedPeer ? "grid" : "hidden lg:grid"}`} data-testid="sms-conversation-pane">
            {activePeer ? (
              <>
                <div className="convo-head">
                  <Button variant="ghost" size="icon-sm" className="lg:hidden" aria-label={t("Back")} onClick={() => setSelectedPeer(null)} data-testid="sms-conv-back"><ArrowLeft /></Button>
                  <Arms name={activeSummary?.contact_name || activePeer} />
                  <div className="min-w-0">
                    <h2>{activeSummary?.contact_name || activePeer}</h2>
                    <p>{activeSummary ? `${activeSummary.contact_name ? `${activePeer} · ` : ""}${tn(activeSummary.message_count, "{count} message")}, ${senderName(senderRows, activeSummary.sender_id)}` : ""}</p>
                  </div>
                  <span className="ms-auto flex flex-wrap items-center justify-end gap-x-4 gap-y-1 text-sm">
                    {suppressed && <Status status="suppressed">{t("Opted out")}</Status>}
                    <Link className="link text-xs" to={`/p/${project}/suppressions`}>{t("Manage suppressions")}</Link>
                  </span>
                </div>

                {detailQuery.isError ? (
                  <ErrorState error={detailQuery.error} retry={() => void detailQuery.refetch()} />
                ) : detailQuery.isPending ? (
                  <div className="p-6"><Loading rows={4} /></div>
                ) : (
                  <div className="grid min-h-0 flex-1">
                    {(olderCursor ?? detailQuery.data.next_cursor) && (
                      <div className="flex justify-center pt-2">
                        <Button variant="secondary" size="sm" disabled={loadingOlder} onClick={() => void loadOlder()} data-testid="sms-conv-load-older">
                          {loadingOlder ? t("Loading…") : t("Load older messages")}
                        </Button>
                      </div>
                    )}
                    <Thread messages={[...olderMessages, ...detailQuery.data.messages]} project={project} senders={senders.data} />
                  </div>
                )}

                <div className="pt-3">
                  {suppressed && (
                    <p className="mx-6 mb-3 text-sm text-fg-muted" data-testid="sms-conv-suppressed-notice">
                      <b className="font-semibold text-fg">{t("This number is suppressed")}.</b> {t("Outbound replies will be recorded as suppressed and never handed to a provider until the number opts back in.")}
                    </p>
                  )}
                  <form className="composer" onSubmit={(e) => void submitReply(e)}>
                    <Textarea
                      value={replyBody}
                      onChange={(e) => setReplyBody(e.target.value)}
                      onKeyDown={(e) => { if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) e.currentTarget.form?.requestSubmit(); }}
                      placeholder={t("Write a reply...")}
                      aria-label={t("Reply message")}
                      rows={2}
                      disabled={!canSend || enabledSenders.length === 0}
                      data-testid="sms-conv-reply-input"
                    />
                    <div className="bar">
                      <Select value={defaultReplySender} onChange={(e) => setReplySenderId(e.target.value)} aria-label={t("Reply sender")} disabled={!canSend || enabledSenders.length === 0} data-testid="sms-conv-reply-sender">
                        {enabledSenders.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
                      </Select>
                      {(templatesQuery.data?.data.length ?? 0) > 0 && (
                        <Select
                          value=""
                          aria-label={t("Insert SMS template")}
                          onChange={(e) => {
                            const tpl = templatesQuery.data?.data.find((x) => x.id === e.target.value);
                            if (tpl) setReplyBody(tpl.body);
                          }}
                          data-testid="sms-conv-template-picker"
                        >
                          <option value="">{t("Template...")}</option>
                          {templatesQuery.data?.data.map((tpl) => (
                            <option key={tpl.id} value={tpl.id}>{tpl.name}</option>
                          ))}
                        </Select>
                      )}
                      {replyBody !== "" && <SegmentCounter body={replyBody} />}
                      <Button type="submit" size="sm" className="ms-auto" disabled={!canSend || sending || !replyBody.trim() || stats.overLimit || enabledSenders.length === 0} data-testid="sms-conv-reply-send">
                        <Send className="size-4" /> {sending ? t("Sending…") : t("Send reply")}
                      </Button>
                    </div>
                    {replyError && <p className="px-4 pb-3 text-sm text-gules-text" role="alert">{replyError}</p>}
                  </form>
                </div>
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
