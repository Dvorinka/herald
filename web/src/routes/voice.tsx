import { DateTimeField } from "@/components/ui/date-time-field";
import { Select } from "@/components/ui/select";
import { PhoneCall, Plus, Search } from "lucide-react";
import { useState, type FormEvent } from "react";
import { Link, useNavigate, useSearchParams } from "react-router";
import { toast } from "sonner";

import { useCreateVoiceCall, useVoiceCalls, useVoiceSenders } from "@/api/queries/voice";
import { Recent } from "@/components/brand/recent";
import { CurlButton, Empty, ErrorState, Loading, PageHead, Seg } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { formatRelative } from "@/lib/format";
import { t, tText, useLocale } from "@/lib/i18n";
import { modeSuffix, useMode } from "@/lib/mode";
import { useProject } from "@/lib/project";
import { statusOf } from "@/lib/status";
import { createVoiceCallBody, normalizeE164, voiceCallKind, type VoiceSender } from "@/lib/voice";
import { VOICE_STATUSES, VoiceStatusWord, canSendVoice, durationLabel, useVoiceRole, voiceErrorText, voiceSenderName } from "./voice-shared";

function PlaceCallDialog({
  open,
  onOpenChange,
  senders,
}: {
  open: boolean;
  onOpenChange: (o: boolean) => void;
  senders: VoiceSender[];
}) {
  useLocale();
  const project = useProject();
  const create = useCreateVoiceCall();
  const enabled = senders.filter((s) => s.enabled);
  const [to, setTo] = useState("");
  const [senderId, setSenderId] = useState("");
  const [kind, setKind] = useState<"tts" | "audio">("tts");
  const [ttsText, setTtsText] = useState("");
  const [ttsVoice, setTtsVoice] = useState("");
  const [ttsLanguage, setTtsLanguage] = useState("en-US");
  const [audioUrl, setAudioUrl] = useState("");
  const [record, setRecord] = useState(false);
  const [scheduledAt, setScheduledAt] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [idemKey] = useState(() => (typeof crypto !== "undefined" && "randomUUID" in crypto ? crypto.randomUUID() : `vc-${Date.now()}-${Math.random().toString(36).slice(2)}`));

  const reset = () => {
    setTo("");
    setSenderId("");
    setKind("tts");
    setTtsText("");
    setTtsVoice("");
    setTtsLanguage("en-US");
    setAudioUrl("");
    setRecord(false);
    setScheduledAt("");
    setError(null);
  };
  const close = (next: boolean) => {
    onOpenChange(next);
    if (!next) reset();
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    if (normalizeE164(to) === null) {
      setError(t("to must be a valid E.164 number like +14155550132."));
      return;
    }
    try {
      const body = createVoiceCallBody({
        to,
        sender_id: senderId || undefined,
        ...(kind === "tts"
          ? { tts_text: ttsText, tts_voice: ttsVoice || undefined, tts_language: ttsLanguage || undefined }
          : { audio_url: audioUrl }),
        record,
        scheduled_at: scheduledAt || undefined,
      });
      const created = await create.mutateAsync({ body, idempotencyKey: idemKey });
      toast.success(t("Voice call queued"), { description: `${created.to} · ${created.status}` });
      close(false);
      return created;
    } catch (err) {
      setError(voiceErrorText(err));
    }
  };

  return (
    <Dialog open={open} onOpenChange={close}>
      <DialogContent className="max-h-[calc(100dvh-2rem)] gap-5 overflow-y-auto rounded-[20px] p-6 sm:max-w-lg" data-testid="place-voice-call-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Place voice call")}</DialogTitle>
          <DialogDescription>
            {t("herald queues the call for a voice sender. DNC numbers are checked before accept and again before dialing.")}
          </DialogDescription>
        </DialogHeader>
        <form id="place-voice-call-form" className="grid gap-4" onSubmit={(e) => void submit(e)}>
          <div className="field">
            <Label htmlFor="voice-to">{t("To (phone number)")}</Label>
            <Input id="voice-to" required value={to} onChange={(e) => setTo(e.target.value)} placeholder="+14155550132" inputMode="tel" data-testid="voice-call-to" />
          </div>
          <div className="field">
            <Label htmlFor="voice-sender">{t("Sender")}</Label>
            <Select
              id="voice-sender"
              className="h-10 w-full min-w-0 rounded-md border border-border-strong bg-bg px-3 text-md text-fg"
              value={senderId}
              onChange={(e) => setSenderId(e.target.value)}
              data-testid="voice-call-sender"
            >
              <option value="">{t("Automatic (first enabled sender)")}</option>
              {enabled.map((s) => (
                <option key={s.id} value={s.id}>{s.name} ({s.kind} · {s.from_number})</option>
              ))}
            </Select>
            {enabled.length === 0 && (
              <p className="field-help">
                {t("No enabled voice sender yet.")}{" "}
                <Link className="link" to={`/p/${project}/voice/senders`} onClick={() => close(false)}>{t("Add a voice sender")}</Link>
              </p>
            )}
          </div>
          <div className="field">
            <Label>{t("Playback")}</Label>
            <Seg
              label={t("Playback")}
              value={kind}
              onChange={setKind}
              options={[
                { value: "tts", label: t("Text to speech") },
                { value: "audio", label: t("Audio URL") },
              ]}
            />
          </div>
          {kind === "tts" ? (
            <>
              <div className="field">
                <Label htmlFor="voice-tts">{t("Script")}</Label>
                <Textarea
                  id="voice-tts"
                  required
                  rows={3}
                  maxLength={4000}
                  value={ttsText}
                  onChange={(e) => setTtsText(e.target.value)}
                  placeholder={t("Hi, this is Acme Billing with a reminder about your invoice.")}
                  data-testid="voice-call-tts"
                />
              </div>
              <div className="grid grid-cols-2 gap-3">
                <div className="field">
                  <Label htmlFor="voice-tts-voice">{t("Voice (optional)")}</Label>
                  <Input id="voice-tts-voice" value={ttsVoice} onChange={(e) => setTtsVoice(e.target.value)} placeholder="Alice" maxLength={80} data-testid="voice-call-voice" />
                </div>
                <div className="field">
                  <Label htmlFor="voice-tts-lang">{t("Language (optional)")}</Label>
                  <Input id="voice-tts-lang" value={ttsLanguage} onChange={(e) => setTtsLanguage(e.target.value)} placeholder="en-US" maxLength={20} data-testid="voice-call-lang" />
                </div>
              </div>
            </>
          ) : (
            <div className="field">
              <Label htmlFor="voice-audio-url">{t("Audio URL")}</Label>
              <Input
                id="voice-audio-url"
                type="url"
                required
                value={audioUrl}
                onChange={(e) => setAudioUrl(e.target.value)}
                placeholder="https://files.example.com/reminder.mp3"
                data-testid="voice-call-audio"
              />
              <p className="field-help">{t("Validated by the egress guard before the provider is allowed to fetch it.")}</p>
            </div>
          )}
          <div className="grid grid-cols-2 gap-3">
            <div className="field">
              <Label htmlFor="voice-schedule">{t("Schedule (optional)")}</Label>
              <DateTimeField id="voice-schedule" value={scheduledAt} onChange={(e) => setScheduledAt(e.target.value)} data-testid="voice-call-schedule" />
            </div>
            <div className="flex items-center gap-2 self-end pb-2 text-sm">
              <Checkbox id="voice-call-record" checked={record} onCheckedChange={setRecord} data-testid="voice-call-record" />
              <label htmlFor="voice-call-record" className="cursor-pointer">{t("Record the call")}</label>
            </div>
          </div>
          {error && <p className="text-sm text-gules-text" role="alert" data-testid="voice-call-error">{error}</p>}
        </form>
        <DialogFooter>
          <Button type="button" variant="secondary" onClick={() => close(false)}>{t("Cancel")}</Button>
          <Button type="submit" form="place-voice-call-form" disabled={create.isPending || enabled.length === 0} data-testid="voice-call-submit">
            {create.isPending ? t("Queuing…") : t("Place call")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export default function VoiceCalls() {
  useLocale();
  const project = useProject();
  const navigate = useNavigate();
  const mode = useMode();
  const role = useVoiceRole();
  const canCall = canSendVoice(role);
  const [params, setParams] = useSearchParams();
  const status = params.get("status") ?? "";
  const senderId = params.get("sender_id") ?? "";
  const to = params.get("to") ?? "";
  const [search, setSearch] = useState(to);
  const [dialogOpen, setDialogOpen] = useState(false);
  const [dialogKey, setDialogKey] = useState(0);
  const senders = useVoiceSenders();
  const calls = useVoiceCalls({ status: status || undefined, sender_id: senderId || undefined, to: to || undefined, mode });
  const rows = calls.data?.pages.flatMap((p) => p.data) ?? [];
  const senderRows = senders.data?.data ?? [];

  const setFilter = (k: string, v: string) => {
    const next = new URLSearchParams(params);
    if (v) next.set(k, v);
    else next.delete(k);
    setParams(next, { replace: true });
  };
  return (
    <div className="grid gap-5">
      <PageHead
        title={t("Voice calls")}
        sub={t("Programmable calls sent through Twilio, Telnyx, Plivo, or your own HTTP SIP bridge, with DNC checks before every dial.")}
        actions={
          <>
            <CurlButton method="POST" path="/v1/voice/calls" body={{ to: "+14155550132", tts_text: "Your invoice is ready." }} />
            <Button
              disabled={!canCall}
              onClick={() => {
                setDialogKey((k) => k + 1);
                setDialogOpen(true);
              }}
              data-testid="open-place-voice-call"
            >
              <Plus className="size-4" /> {t("Place call")}
            </Button>
          </>
        }
      />
      {!canCall && (
        <p className="text-sm text-fg-subtle" data-testid="voice-send-scope-note">
          {t("Placing calls needs the voice:send scope (or a non-viewer project role).")}
        </p>
      )}
      {mode === "test" && (
        <p className="sub" data-testid="voice-test-mode-note">
          {t("Calls placed from the dashboard sign-in are live. Use the Playground with a test-mode key to exercise sandbox voice calls.")}
        </p>
      )}

      <Recent label={t("Recent calls")} items={rows.map((r) => ({ id: r.id, status: r.status, title: `${r.to}: ${statusOf(r.status).label}`, to: `/p/${project}/voice/${r.id}` }))} />
      <div className="filterbar">
        <div className="facets flex flex-wrap gap-1" role="group" aria-label={t("Status")}>
          <button type="button" className="chip" aria-pressed={status === ""} onClick={() => setFilter("status", "")} data-testid="voice-facet-all">
            {t("All")}
          </button>
          {VOICE_STATUSES.map((s) => (
            <button
              key={s.value}
              type="button"
              className="chip"
              aria-pressed={status === s.value}
              onClick={() => setFilter("status", s.value)}
              data-testid={`voice-facet-${s.value}`}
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
          data-testid="voice-sender-filter"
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
            setFilter("to", search.trim());
          }}
        >
          <Search className="pointer-events-none absolute start-3 top-1/2 size-4 -translate-y-1/2 text-fg-subtle" />
          <Input
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder={t("Search by number")}
            aria-label={t("Search by number")}
            className="w-56 ps-9"
            data-testid="voice-search-to"
          />
        </form>
      </div>

      {calls.isError ? (
        <ErrorState error={calls.error} retry={() => void calls.refetch()} />
      ) : calls.isPending ? (
        <Loading rows={5} />
      ) : rows.length === 0 ? (
        <Empty
          title={t("No voice calls match")}
          action={
            canCall ? (
              <Button onClick={() => { setDialogKey((k) => k + 1); setDialogOpen(true); }} data-testid="open-place-voice-call-empty">
                <PhoneCall className="size-4" /> {t("Place call")}
              </Button>
            ) : undefined
          }
        >
          {t("Calls herald accepts appear here with their sender, attempts and outcome.")}
        </Empty>
      ) : (
        <div className="card card-flush overflow-hidden">
          <table className="table table-stack" aria-label={t("Voice calls")} data-testid="voice-calls-table">
            <thead>
              <tr>
                <th scope="col">{t("Status")}</th>
                <th scope="col">{t("To")}</th>
                <th scope="col">{t("Playback")}</th>
                <th scope="col">{t("Sender")}</th>
                <th scope="col" className="num">{t("Attempts")}</th>
                <th scope="col">{t("Created")}</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((c) => (
                <tr
                  key={c.id}
                  data-testid="voice-row"
                  tabIndex={0}
                  onClick={() => void navigate(`/p/${project}/voice/${c.id}${modeSuffix(mode)}`)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") void navigate(`/p/${project}/voice/${c.id}${modeSuffix(mode)}`);
                  }}
                >
                  <td><VoiceStatusWord status={c.status} /></td>
                  <td>
                    <span className="two">
                      <span className="font-mono text-sm">{c.to}</span>
                      <span className="s mono">{c.id}</span>
                    </span>
                  </td>
                  <td data-sm="hide">
                    <span className="two">
                      <span>{t(voiceCallKind(c) === "Audio" ? "Audio URL" : "Text to speech")}</span>
                      <span className="s">{durationLabel(c.duration_seconds)}</span>
                    </span>
                  </td>
                  <td data-sm="hide">{voiceSenderName(senderRows, c.sender_id)}</td>
                  <td className="num" data-sm="hide">{c.attempts}</td>
                  <td title={c.created_at}>{formatRelative(c.created_at)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {calls.hasNextPage && (
        <div className="flex justify-center">
          <Button variant="secondary" onClick={() => void calls.fetchNextPage()} disabled={calls.isFetchingNextPage}>
            {calls.isFetchingNextPage ? t("Loading…") : t("Load more")}
          </Button>
        </div>
      )}
      <PlaceCallDialog key={dialogKey} open={dialogOpen} onOpenChange={setDialogOpen} senders={senderRows} />
    </div>
  );
}
