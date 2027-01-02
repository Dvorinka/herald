import { keepPreviousData, useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { useProject } from "@/lib/project";
import {
  cancelVoiceCall,
  createVoiceCall,
  createVoiceSender,
  deleteVoiceSender,
  getVoiceCall,
  getVoiceInbound,
  listVoiceCalls,
  listVoiceInbound,
  listVoiceSenders,
  updateVoiceSender,
  type CreateVoiceCallRequest,
  type VoiceCallFilters,
  type VoiceInboundFilters,
  type VoiceSenderPayload,
} from "@/lib/voice";

export function useVoiceSenders() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "voice-senders"],
    queryFn: () => listVoiceSenders(p),
    staleTime: 10_000,
  });
}

export function useCreateVoiceSender() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: VoiceSenderPayload) => createVoiceSender(p, body),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "voice-senders"] }),
  });
}

export function useUpdateVoiceSender() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (arg: { id: string; body: VoiceSenderPayload }) => updateVoiceSender(p, arg.id, arg.body),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "voice-senders"] }),
  });
}

export function useDeleteVoiceSender() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => deleteVoiceSender(p, id),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "voice-senders"] }),
  });
}

export function useVoiceCalls(filters: VoiceCallFilters = {}) {
  const p = useProject();
  return useInfiniteQuery({
    queryKey: [p, "voice-calls", filters.status ?? "", filters.sender_id ?? "", filters.to ?? "", filters.mode ?? "live"],
    queryFn: ({ pageParam }) =>
      listVoiceCalls(p, {
        ...filters,
        cursor: pageParam,
        limit: 50,
      }),
    // SAFETY: widens the literal undefined to the optional cursor type; the first page has no cursor.
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    placeholderData: keepPreviousData,
    refetchInterval: 15_000,
  });
}

export function useVoiceCall(id: string) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "voice-call", id],
    enabled: id !== "",
    queryFn: () => getVoiceCall(p, id),
    refetchInterval: 10_000,
  });
}

export function useCreateVoiceCall() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (arg: { body: CreateVoiceCallRequest; idempotencyKey?: string }) => createVoiceCall(p, arg.body, arg.idempotencyKey),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: [p, "voice-calls"] });
      void qc.invalidateQueries({ queryKey: [p, "voice-call"] });
    },
  });
}

export function useCancelVoiceCall() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => cancelVoiceCall(p, id),
    onSuccess: (_call, id) => {
      void qc.invalidateQueries({ queryKey: [p, "voice-calls"] });
      void qc.invalidateQueries({ queryKey: [p, "voice-call", id] });
    },
  });
}

export function useVoiceInbound(filters: VoiceInboundFilters = {}) {
  const p = useProject();
  return useInfiniteQuery({
    queryKey: [p, "voice-inbound", filters.sender_id ?? "", filters.from_number ?? ""],
    queryFn: ({ pageParam }) =>
      listVoiceInbound(p, {
        ...filters,
        cursor: pageParam,
        limit: 50,
      }),
    // SAFETY: widens the literal undefined to the optional cursor type; the first page has no cursor.
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    placeholderData: keepPreviousData,
    refetchInterval: 15_000,
  });
}

export function useVoiceInboundCall(id: string) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "voice-inbound-call", id],
    enabled: id !== "",
    queryFn: () => getVoiceInbound(p, id),
  });
}
