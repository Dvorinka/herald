import { useMe } from "@/api/queries/auth";
import { ApiError } from "@/api/client";
import { Status } from "@/components/brand/marks";
import { t, tText, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";
import { VOICE_SENDER_KINDS, voiceRoleAllows, type VoiceCallStatus, type VoiceSender, type VoiceSenderKind } from "@/lib/voice";

/** The signed-in user's role in this project (session auth knows roles, not key scopes). */
export function useVoiceRole(): string | undefined {
  const project = useProject();
  const me = useMe();
  return me.data?.projects.find((p) => p.slug === project)?.role;
}

export function canSendVoice(role: string | undefined): boolean {
  return voiceRoleAllows(role, "send");
}

export function canAdminVoice(role: string | undefined): boolean {
  return voiceRoleAllows(role, "admin");
}

export const VOICE_STATUSES: { value: VoiceCallStatus; label: string }[] = [
  { value: "queued", label: "Queued" },
  { value: "scheduled", label: "Scheduled" },
  { value: "dialing", label: "Dialing" },
  { value: "ringing", label: "Ringing" },
  { value: "in_progress", label: "In progress" },
  { value: "completed", label: "Completed" },
  { value: "busy", label: "Busy" },
  { value: "no_answer", label: "No answer" },
  { value: "failed", label: "Failed" },
  { value: "suppressed", label: "Suppressed" },
  { value: "canceled", label: "Canceled" },
  { value: "test", label: "Test" },
];

export function VoiceStatusWord({ status }: { status: string }) {
  useLocale();
  const known = VOICE_STATUSES.find((s) => s.value === status);
  return <Status status={status}>{known ? tText(known.label) : status}</Status>;
}

export function VoiceKindChip({ kind }: { kind: VoiceSenderKind }) {
  useLocale();
  const found = VOICE_SENDER_KINDS.find((k) => k.value === kind);
  return <span className="chip" data-kind={kind}>{found ? tText(found.label) : kind}</span>;
}

export function voiceSenderName(senders: readonly VoiceSender[], id: string | null): string {
  if (!id) return t("Automatic");
  return senders.find((s) => s.id === id)?.name ?? id;
}

export function voiceErrorText(err: unknown): string {
  return err instanceof ApiError ? `${err.message} (${err.code})` : t("The request failed.");
}

export function durationLabel(seconds: number | null | undefined): string {
  if (seconds === null || seconds === undefined) return "—";
  if (seconds < 60) return `${seconds} s`;
  const m = Math.floor(seconds / 60);
  const s = seconds % 60;
  return `${m} m ${s} s`;
}
