import { RotateCw, Trash2 } from "lucide-react";
import { useEffect, useState } from "react";
import { Link, useParams } from "react-router";
import { toast } from "sonner";

import { useQuery } from "@tanstack/react-query";
import { useEvents } from "@/api/queries/events";
import { useCancelVoiceCall, useVoiceCall, useVoiceSenders } from "@/api/queries/voice";
import { CopyButton } from "@/components/brand/copy-button";
import { Journey, Notice, type JourneyStep } from "@/components/brand/devices";
import { CurlButton, ErrorState, Loading, PageHead } from "@/components/common";
import { Timeline } from "@/components/timeline";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { formatDateTime, formatTime } from "@/lib/format";
import { t, tn, useLocale } from "@/lib/i18n";
import { useFirstTime } from "@/lib/motion";
import { useProject } from "@/lib/project";
import { fetchVoiceRecording, type VoiceCall } from "@/lib/voice";
import { durationLabel, useVoiceRole, canSendVoice, voiceErrorText, voiceSenderName } from "./voice-shared";

const done = (key: string, label: string, status: string, meta?: string): JourneyStep => ({
  key, label, status, state: "done", ...(meta ? { meta } : {}),
});
const pend = (key: string, label: string): JourneyStep => ({
  key, label, status: "pending", state: "pending",
});
const end = (key: string, label: string, status: string, tincture: JourneyStep["tincture"], meta?: string): JourneyStep => ({
  key, label, status, state: "terminal", ...(tincture ? { tincture } : {}), ...(meta ? { meta } : {}),
});

/** The journey of one voice call, from its status and timestamps (ui.md section 3.4). */
export function voiceJourney(call: VoiceCall): JourneyStep[] {
  const accepted =
    call.status === "scheduled"
      ? done("acc", t("Scheduled"), "scheduled", call.scheduled_at ? t("for {when}", { when: formatDateTime(call.scheduled_at) }) : undefined)
      : done("acc", t("Accepted"), "ok", formatTime(call.created_at));
  const dialed = call.attempts > 0 || ["dialing", "ringing", "in_progress", "completed", "busy", "no_answer", "failed"].includes(call.status)
    ? done("dial", t("Dialing"), "sending", call.provider_call_id ?? tn(call.attempts, "{count} attempt"))
    : pend("dial", t("Dialing"));
  const answered = call.answered_at || ["in_progress", "completed"].includes(call.status)
    ? done("ans", t("Answered"), "ok", call.answered_at ? formatTime(call.answered_at) : undefined)
    : pend("ans", t("Answered"));
  let ended: JourneyStep;
  switch (call.status) {
    case "completed":
      ended = done("end", t("Completed"), "completed", [durationLabel(call.duration_seconds), call.ended_at ? formatTime(call.ended_at) : ""].filter(Boolean).join(" "));
      break;
    case "busy":
      ended = end("end", t("Busy"), "busy", "or", durationLabel(call.duration_seconds));
      break;
    case "no_answer":
      ended = end("end", t("No answer"), "no_answer", "or", call.ended_at ? formatTime(call.ended_at) : undefined);
      break;
    case "failed":
      ended = end("end", t("Failed"), "failed", "gules", call.last_error ?? undefined);
      break;
    case "canceled":
      ended = end("end", t("Canceled"), "canceled", "argent", call.ended_at ? formatTime(call.ended_at) : undefined);
      break;
    case "suppressed":
      ended = end("end", t("Suppressed"), "suppressed", "argent", t("not dialed"));
      break;
    case "test":
      ended = end("end", t("Test mode"), "test", "azure", t("never handed to a provider"));
      break;
    default:
      ended = pend("end", t("Ended"));
  }
  return [accepted, dialed, answered, ended];
}

/** Fetch the recording with session auth (audio elements cannot send Herald-Project) into a blob URL. */
function useVoiceRecording(project: string, callId: string, recordingUrl: string | null | undefined) {
  const available = Boolean(recordingUrl) && callId !== "";
  const query = useQuery({
    queryKey: [project, "voice-recording", callId],
    queryFn: async () => URL.createObjectURL(await fetchVoiceRecording(project, callId)),
    enabled: available,
    staleTime: Infinity,
    gcTime: 0,
    retry: false,
  });
  useEffect(() => {
    const url = query.data;
    return () => {
      if (url) URL.revokeObjectURL(url);
    };
  }, [query.data]);
  const error = query.error ? (query.error instanceof Error ? query.error.message : t("Could not load the recording.")) : null;
  return {
    url: query.data ?? null,
    error,
    loading: available && (query.isPending || query.isFetching),
    retry: () => void query.refetch(),
  };
}

function Diagnosis({ call }: { call: VoiceCall }) {
  useLocale();
  if (call.status === "failed") {
    return (
      <Notice tincture="gules" status="failed" title={t("The voice provider refused this call")}>
        {call.last_error ?? t("The provider rejected the call.")}
      </Notice>
    );
  }
  if (call.status === "suppressed") {
    return (
      <Notice tincture="argent" status="suppressed" title={t("herald did not dial this number")}>
        {t("{to} is on the voice DNC list, so herald stopped before the provider. Remove the suppression in Suppressions to call it.", { to: call.to })}
      </Notice>
    );
  }
  if (call.status === "test") {
    return (
      <Notice tincture="azure" status="test" title={t("herald did not dial this number")}>
        {t("This call was accepted with a test-mode key. herald recorded it here in the sandbox and never handed it to a provider.")}
      </Notice>
    );
  }
  if (call.status === "busy" || call.status === "no_answer") {
    return (
      <Notice tincture="or" status={call.status} title={call.status === "busy" ? t("The line was busy") : t("Nobody answered")}>
        {t("The provider reported {status} after {duration}.", { status: call.status === "busy" ? t("busy") : t("no answer"), duration: durationLabel(call.duration_seconds) })}
      </Notice>
    );
  }
  return null;
}

export default function VoiceCallDetail() {
  useLocale();
  const { id = "" } = useParams();
  const project = useProject();
  const role = useVoiceRole();
  const callQ = useVoiceCall(id);
  const eventsQ = useEvents(id);
  const sendersQ = useVoiceSenders();
  const cancel = useCancelVoiceCall();
  const play = useFirstTime(`voice-${id}`);
  const [confirmCancel, setConfirmCancel] = useState(false);
  const [cancelError, setCancelError] = useState<string | null>(null);
  const recording = useVoiceRecording(project, id, callQ.data?.recording_url);

  if (callQ.isError) return <ErrorState error={callQ.error} retry={() => void callQ.refetch()} />;
  if (!callQ.data) return <Loading rows={5} />;
  const call = callQ.data;
  const senders = sendersQ.data?.data ?? [];
  const evs = eventsQ.data?.data ?? [];
  const cancellable = (call.status === "queued" || call.status === "scheduled") && canSendVoice(role);

  const runCancel = async () => {
    setCancelError(null);
    try {
      const next = await cancel.mutateAsync(call.id);
      toast.success(t("Voice call canceled"), { description: next.id });
      setConfirmCancel(false);
    } catch (err) {
      setCancelError(voiceErrorText(err));
    }
  };

  return (
    <div className="grid gap-5">
      <nav className="text-sm text-fg-subtle">
        <Link className="link inline-flex min-h-6 items-center" to={`/p/${project}/voice`} data-testid="voice-back">{t("Voice calls")}</Link>
        {" / "}
        <span className="font-mono">{call.id}</span>
      </nav>
      <PageHead
        title={call.to}
        sub={
          <div className="head-meta">
            <span>{t("From")} <b className="font-mono">{call.from || "—"}</b></span>
            <span>{t("Sender")} <b>{voiceSenderName(senders, call.sender_id)}</b></span>
            <span>{t("Created")} <b>{formatDateTime(call.created_at)}</b></span>
          </div>
        }
        eyebrow={
          <>
            <span className={`pill t-${call.status === "failed" ? "gules" : call.status === "completed" ? "vert" : call.status === "busy" || call.status === "no_answer" ? "or" : "azure"}`}>
              {t("Voice call")} · {call.status}
            </span>
            {call.mode === "test" && <span className="pill t-azure">{t("Test mode")}</span>}
          </>
        }
        actions={
          <>
            <CurlButton path={`/v1/voice/calls/${call.id}`} />
            {cancellable && (
              <Button variant="danger" onClick={() => setConfirmCancel(true)} data-testid="voice-cancel">
                <Trash2 className="size-4" /> {t("Cancel call")}
              </Button>
            )}
          </>
        }
      />
      {callQ.data && <Journey steps={voiceJourney(call)} play={play} />}
      <Diagnosis call={call} />
      <div className="grid-2">
        <div className="grid min-w-0 gap-5">
          <section className="card">
            <div className="card-head">
              <h2>{t("Playback")}</h2>
              <span className="meta">{call.audio_url ? t("Audio URL") : t("Text to speech")}</span>
            </div>
            {call.tts_text ? (
              <div className="grid gap-3">
                <p className="whitespace-pre-wrap text-sm" data-testid="voice-script">{call.tts_text}</p>
                <div className="grid grid-cols-2 gap-3 text-xs text-fg-subtle">
                  <span>{t("Voice")}: <b className="text-fg">{call.tts_voice || "—"}</b></span>
                  <span>{t("Language")}: <b className="text-fg">{call.tts_language || "—"}</b></span>
                </div>
              </div>
            ) : call.audio_url ? (
              <div className="grid gap-2">
                <span className="text-sm text-fg-muted break-all font-mono">{call.audio_url}</span>
                <a className="link inline-flex min-h-6 items-center text-sm" href={call.audio_url} target="_blank" rel="noreferrer">{t("Open audio URL")}</a>
              </div>
            ) : (
              <p className="text-sm text-fg-subtle">{t("No script or audio URL was stored.")}</p>
            )}
          </section>

          <section className="card" data-testid="voice-recording-card">
            <div className="card-head">
              <h2>{t("Recording")}</h2>
              <span className="meta">{call.record ? t("recorded") : t("not requested")}</span>
            </div>
            {!call.recording_url ? (
              <p className="text-sm text-fg-subtle">{t("No recording is available for this call yet.")}</p>
            ) : recording.error ? (
              <div className="grid gap-2">
                <p className="text-sm text-gules-text" role="alert">{recording.error}</p>
                <div>
                  <Button variant="secondary" size="sm" onClick={recording.retry}>
                    <RotateCw className="size-3.5" /> {t("Retry")}
                  </Button>
                </div>
              </div>
            ) : recording.loading || !recording.url ? (
              <p className="text-sm text-fg-subtle">{t("Loading recording…")}</p>
            ) : (
              <div className="grid gap-3">
                <audio controls src={recording.url} className="w-full" data-testid="voice-recording">
                  <track kind="captions" label={t("Call recording")} />
                </audio>
                <div className="flex flex-wrap items-center gap-2">
                  <a className="link inline-flex min-h-6 items-center text-sm" href={recording.url} download={`call-${call.id}.mp3`} data-testid="voice-recording-download">
                    {t("Download recording")}
                  </a>
                </div>
              </div>
            )}
            {call.recording_url && (
              <p className="mt-3 text-xs text-fg-subtle break-all font-mono">{call.recording_url}</p>
            )}
          </section>

          <section className="card">
            <div className="card-head">
              <h2>{t("Event timeline")}</h2>
              <span className="meta">{tn(evs.length, "{count} event")}</span>
            </div>
            {eventsQ.isError ? (
              <ErrorState error={eventsQ.error} retry={() => void eventsQ.refetch()} />
            ) : evs.length === 0 ? (
              <p className="text-sm text-fg-subtle">{t("No events recorded for this call yet.")}</p>
            ) : (
              <Timeline events={evs} />
            )}
          </section>
        </div>

        <aside className="card card-sunken" aria-label={t("Details")}>
          <div className="card-head"><h2>{t("Details")}</h2></div>
          <dl className="dl">
            <dt>{t("ID")}</dt>
            <dd><span className="mono trunc">{call.id}</span><CopyButton value={call.id} label={t("Copy id")} /></dd>
            <dt>{t("Status")}</dt>
            <dd>{call.status}</dd>
            <dt>{t("To")}</dt>
            <dd className="font-mono">{call.to}</dd>
            <dt>{t("From")}</dt>
            <dd className="font-mono">{call.from || "—"}</dd>
            <dt>{t("Sender")}</dt>
            <dd>{voiceSenderName(senders, call.sender_id)}</dd>
            <dt>{t("Attempts")}</dt>
            <dd className="tabular">{call.attempts}</dd>
            <dt>{t("Provider call id")}</dt>
            <dd><span className="mono trunc">{call.provider_call_id ?? "—"}</span></dd>
            <dt>{t("Duration")}</dt>
            <dd className="tabular">{durationLabel(call.duration_seconds)}</dd>
            <dt>{t("Scheduled")}</dt>
            <dd className="tabular">{call.scheduled_at ? formatDateTime(call.scheduled_at) : "—"}</dd>
            <dt>{t("Started")}</dt>
            <dd className="tabular">{call.started_at ? formatDateTime(call.started_at) : "—"}</dd>
            <dt>{t("Answered")}</dt>
            <dd className="tabular">{call.answered_at ? formatDateTime(call.answered_at) : "—"}</dd>
            <dt>{t("Ended")}</dt>
            <dd className="tabular">{call.ended_at ? formatDateTime(call.ended_at) : "—"}</dd>
            <dt>{t("Updated")}</dt>
            <dd className="tabular">{formatDateTime(call.updated_at)}</dd>
            {call.last_error && (
              <>
                <dt>{t("Last error")}</dt>
                <dd className="text-gules-text">{call.last_error}</dd>
              </>
            )}
          </dl>
          {call.metadata && Object.keys(call.metadata).length > 0 && (
            <div className="mt-4">
              <div className="mb-2 text-xs font-medium text-fg-subtle">{t("Metadata")}</div>
              <pre className="code text-xs">{JSON.stringify(call.metadata, null, 2)}</pre>
            </div>
          )}
        </aside>
      </div>

      <Dialog open={confirmCancel} onOpenChange={setConfirmCancel}>
        <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="voice-cancel-dialog">
          <DialogHeader>
            <DialogTitle className="text-lg font-semibold">{t("Cancel this voice call?")}</DialogTitle>
            <DialogDescription>{t("Only queued or scheduled calls can be canceled before dialing starts.")}</DialogDescription>
          </DialogHeader>
          {cancelError && <p className="text-sm text-gules-text" role="alert">{cancelError}</p>}
          <DialogFooter>
            <Button variant="secondary" onClick={() => setConfirmCancel(false)}>{t("Keep it")}</Button>
            <Button variant="danger" disabled={cancel.isPending} onClick={() => void runCancel()} data-testid="voice-cancel-confirm">
              {cancel.isPending ? t("Canceling…") : t("Cancel call")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
