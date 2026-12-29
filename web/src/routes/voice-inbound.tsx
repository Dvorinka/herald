import { Select } from "@/components/ui/select";
import { Search } from "lucide-react";
import { useState } from "react";

import { useVoiceInbound, useVoiceInboundCall, useVoiceSenders } from "@/api/queries/voice";
import { Recent } from "@/components/brand/recent";
import { CurlButton, Empty, ErrorState, Loading, PageHead } from "@/components/common";
import { Status } from "@/components/brand/marks";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { formatDateTime, formatRelative } from "@/lib/format";
import { t, useLocale } from "@/lib/i18n";
import { durationLabel, voiceSenderName } from "./voice-shared";

function InboundDialog({ id, onClose }: { id: string | null; onClose: () => void }) {
  useLocale();
  const detail = useVoiceInboundCall(id ?? "");
  const senders = useVoiceSenders();
  const call = id ? detail.data : undefined;
  return (
    <Dialog open={id !== null} onOpenChange={(open) => { if (!open) onClose(); }}>
      <DialogContent className="max-h-[calc(100dvh-2rem)] gap-5 overflow-y-auto rounded-[20px] p-6 sm:max-w-lg" data-testid="voice-inbound-detail-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{call ? call.from_number : t("Inbound voice call")}</DialogTitle>
          <DialogDescription>{call ? `${call.id} · ${call.status}` : ""}</DialogDescription>
        </DialogHeader>
        {detail.isError ? (
          <ErrorState error={detail.error} retry={() => void detail.refetch()} />
        ) : !call ? (
          <Loading rows={3} />
        ) : (
          <div className="grid gap-4 text-sm">
            <dl className="kv">
              <div><dt>{t("Status")}</dt><dd><Status status={call.status === "completed" ? "completed" : call.status === "no_answer" ? "no_answer" : call.status === "busy" ? "busy" : call.status === "failed" ? "failed" : "received"} /></dd></div>
              <div><dt>{t("From")}</dt><dd className="font-mono">{call.from_number}</dd></div>
              <div><dt>{t("To")}</dt><dd className="font-mono">{call.to_number}</dd></div>
              <div><dt>{t("Sender")}</dt><dd>{voiceSenderName(senders.data?.data ?? [], call.sender_id)}</dd></div>
              <div><dt>{t("Provider call id")}</dt><dd className="font-mono trunc">{call.provider_call_id ?? "-"}</dd></div>
              <div><dt>{t("Duration")}</dt><dd className="tabular">{durationLabel(call.duration_seconds)}</dd></div>
              <div><dt>{t("Digits")}</dt><dd className="font-mono">{call.digits ?? "-"}</dd></div>
              <div><dt>{t("Received")}</dt><dd className="tabular">{formatDateTime(call.created_at)}</dd></div>
              <div>
                <dt>{t("Recording URL")}</dt>
                <dd className="break-all font-mono text-xs">
                  {call.recording_url ? <a className="link" href={call.recording_url} target="_blank" rel="noreferrer">{call.recording_url}</a> : "-"}
                </dd>
              </div>
            </dl>
            <div>
              <div className="mb-2 text-xs font-medium text-fg-subtle">{t("Raw payload")}</div>
              <pre className="code max-h-64 overflow-auto text-xs">{JSON.stringify(call.raw_payload, null, 2)}</pre>
            </div>
            <div className="actions">
              <CurlButton path={`/v1/voice/inbound/${call.id}`} />
            </div>
          </div>
        )}
        <DialogFooter>
          <Button onClick={onClose}>{t("Close")}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export default function VoiceInbound() {
  useLocale();
  const senders = useVoiceSenders();
  const [senderId, setSenderId] = useState("");
  const [fromSearch, setFromSearch] = useState("");
  const [fromQuery, setFromQuery] = useState("");
  const [selected, setSelected] = useState<string | null>(null);
  const inbound = useVoiceInbound({ sender_id: senderId || undefined, from_number: fromQuery || undefined });
  const rows = inbound.data?.pages.flatMap((p) => p.data) ?? [];
  const senderRows = senders.data?.data ?? [];

  return (
    <div className="grid gap-5">
      <PageHead
        title={t("Inbound voice calls")}
        sub={t("Inbound calls reported by your voice providers and bridges, with digits, duration and recording references.")}
        actions={<CurlButton path="/v1/voice/inbound" />}
      />
      <Recent
        label={t("Recent calls")}
        items={rows.map((c) => ({
          id: c.id,
          status: c.status === "completed" ? "completed" : c.status === "no_answer" ? "no_answer" : c.status === "busy" ? "busy" : c.status === "failed" ? "failed" : "received",
          title: `${c.from_number} -> ${c.to_number}`,
        }))}
      />
      <div className="filterbar">
        <Select
          className="h-9 rounded-md border border-border bg-bg px-3 text-sm"
          value={senderId}
          onChange={(e) => setSenderId(e.target.value)}
          aria-label={t("Sender")}
          data-testid="voice-inbound-sender-filter"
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
            setFromQuery(fromSearch.trim());
          }}
        >
          <Search className="pointer-events-none absolute start-3 top-1/2 size-4 -translate-y-1/2 text-fg-subtle" />
          <Input
            value={fromSearch}
            onChange={(e) => setFromSearch(e.target.value)}
            placeholder={t("Search by caller number")}
            aria-label={t("Search by caller number")}
            className="w-56 ps-9"
            data-testid="voice-inbound-search"
          />
        </form>
      </div>

      {inbound.isError ? (
        <ErrorState error={inbound.error} retry={() => void inbound.refetch()} />
      ) : inbound.isPending ? (
        <Loading rows={4} />
      ) : rows.length === 0 ? (
        <Empty title={t("No inbound voice calls yet")}>
          {t("Calls reported to a voice sender's feedback webhook appear here once the provider confirms them.")}
        </Empty>
      ) : (
        <div className="card card-flush overflow-hidden">
          <table className="table table-stack voice-in-table" aria-label={t("Inbound voice calls")} data-testid="voice-inbound-table">
            <thead>
              <tr>
                <th scope="col">{t("Status")}</th>
                <th scope="col">{t("From")}</th>
                <th scope="col">{t("To")}</th>
                <th scope="col">{t("Digits")}</th>
                <th scope="col" className="num">{t("Duration")}</th>
                <th scope="col">{t("Received")}</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((c) => (
                <tr
                  key={c.id}
                  data-testid="voice-inbound-row"
                  tabIndex={0}
                  onClick={() => setSelected(c.id)}
                  onKeyDown={(e) => { if (e.key === "Enter") setSelected(c.id); }}
                >
                  <td>
                    <Status status={c.status === "completed" ? "completed" : c.status === "no_answer" ? "no_answer" : c.status === "busy" ? "busy" : c.status === "failed" ? "failed" : "received"}>
                      {c.status}
                    </Status>
                  </td>
                  <td>
                    <span className="two">
                      <span className="font-mono text-sm">{c.from_number}</span>
                      <span className="s mono">{c.id}</span>
                    </span>
                  </td>
                  <td className="font-mono text-sm" data-sm="hide">{c.to_number}</td>
                  <td className="font-mono text-sm" data-sm="hide">{c.digits ?? "-"}</td>
                  <td className="num" data-sm="hide">{durationLabel(c.duration_seconds)}</td>
                  <td title={c.created_at}>{formatRelative(c.created_at)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {inbound.hasNextPage && (
        <div className="flex justify-center">
          <Button variant="secondary" onClick={() => void inbound.fetchNextPage()} disabled={inbound.isFetchingNextPage}>
            {inbound.isFetchingNextPage ? t("Loading…") : t("Load more")}
          </Button>
        </div>
      )}
      <InboundDialog id={selected} onClose={() => setSelected(null)} />
    </div>
  );
}
