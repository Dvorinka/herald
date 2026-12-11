import { keepPreviousData, useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { useProject } from "@/lib/project";

import { ApiError, api, scoped, unwrap, type Schemas } from "./client";

// Lists refresh on their own; there is no SSE stream yet (ui.md section 7).
// ponytail: polling at 15 s, upgrade to GET /v1/events/stream when it exists.
const LIVE = 15_000;

export function useMe() {
  return useQuery({ queryKey: ["me"], queryFn: () => unwrap(api.GET("/v1/me")), staleTime: 60_000 });
}

export function useHealth() {
  return useQuery({
    queryKey: ["health"],
    queryFn: () => unwrap(api.GET("/v1/instance/health")),
    refetchInterval: 30_000,
  });
}

export function useStats(range: Schemas["StatsRange"]) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "stats", range],
    queryFn: () => unwrap(api.GET("/v1/stats", { params: { header: scoped(p), query: { range } } })),
    placeholderData: keepPreviousData,
    refetchInterval: LIVE,
  });
}

export function useEmails(filter: { status?: Schemas["EmailStatus"] | undefined; q?: string | undefined }) {
  const p = useProject();
  return useInfiniteQuery({
    queryKey: [p, "emails", filter],
    queryFn: ({ pageParam }) =>
      unwrap(
        api.GET("/v1/emails", {
          params: {
            header: scoped(p),
            query: { limit: 50, cursor: pageParam, status: filter.status, q: filter.q || undefined },
          },
        }),
      ),
    // SAFETY: widens the literal undefined to the cursor type; the first page has no cursor.
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    placeholderData: keepPreviousData,
    refetchInterval: LIVE,
  });
}

/** The latest 160 emails, unfiltered, for the pulse strip. */
export function useEmailPulse() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "emails", "pulse"],
    queryFn: () => unwrap(api.GET("/v1/emails", { params: { header: scoped(p), query: { limit: 160 } } })),
    refetchInterval: LIVE,
  });
}

/** One email; `follow` polls until it reaches an outcome (setup's test send). */
export function useEmail(id: string, follow = false) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "email", id],
    enabled: id !== "",
    queryFn: () => unwrap(api.GET("/v1/emails/{id}", { params: { header: scoped(p), path: { id } } })),
    refetchInterval: (q) => (follow && !["delivered", "bounced", "complained", "failed", "suppressed", "canceled"].includes(q.state.data?.status ?? "") ? 1500 : false),
  });
}

export function useEvents(subjectId: string) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "events", subjectId],
    queryFn: () =>
      unwrap(api.GET("/v1/events", { params: { header: scoped(p), query: { subject_id: subjectId, limit: 100 } } })),
  });
}

export function useSendEmail() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["SendEmailRequest"]) =>
      unwrap(
        api.POST("/v1/emails", {
          params: { header: { ...scoped(p), "Idempotency-Key": crypto.randomUUID() } },
          body,
        }),
      ),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "emails"] }),
  });
}

export function useCancelEmail() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) =>
      unwrap(api.POST("/v1/emails/{id}/cancel", { params: { header: scoped(p), path: { id } } })),
    onSuccess: (_data, id) => {
      void qc.invalidateQueries({ queryKey: [p, "email", id] });
      void qc.invalidateQueries({ queryKey: [p, "events", id] });
      void qc.invalidateQueries({ queryKey: [p, "emails"] });
    },
  });
}

export function useInboundList(status?: Schemas["InboundStatus"]) {
  const p = useProject();
  return useInfiniteQuery({
    queryKey: [p, "inbound", status ?? "all"],
    queryFn: ({ pageParam }) =>
      unwrap(
        api.GET("/v1/inbound", { params: { header: scoped(p), query: { limit: 50, cursor: pageParam, status } } }),
      ),
    // SAFETY: widens the literal undefined to the cursor type; the first page has no cursor.
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    placeholderData: keepPreviousData,
    refetchInterval: LIVE,
  });
}

export function useInbound(id: string) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "inbound-item", id],
    queryFn: () => unwrap(api.GET("/v1/inbound/{id}", { params: { header: scoped(p), path: { id } } })),
  });
}

export interface RawMessage {
  bytes: ArrayBuffer;
  text: string;
  /** Hex SHA-256 of the bytes as received here; null where WebCrypto is unavailable (plain http). */
  sha256: string | null;
}

/** The stored message, byte for byte, hashed in the browser so the page can prove it matches. */
export function inboundRawQuery(project: string, id: string) {
  return {
    queryKey: [project, "inbound-raw", id],
    staleTime: Infinity,
    queryFn: async (): Promise<RawMessage> => {
      const bytes = await unwrap(
        api.GET("/v1/inbound/{id}/raw", { params: { header: scoped(project), path: { id } }, parseAs: "arrayBuffer" }),
      );
      const digest = crypto.subtle ? await crypto.subtle.digest("SHA-256", bytes) : null;
      const sha256 = digest ? Array.from(new Uint8Array(digest), (b) => b.toString(16).padStart(2, "0")).join("") : null;
      return { bytes, text: new TextDecoder().decode(bytes), sha256 };
    },
  };
}

export function useInboundRaw(id: string, enabled: boolean) {
  const p = useProject();
  return useQuery({ ...inboundRawQuery(p, id), enabled });
}

/** One attachment part of the stored message, transfer-decoded. */
export function inboundAttachmentQuery(project: string, id: string, part: string) {
  return {
    queryKey: [project, "inbound-attachment", id, part],
    staleTime: Infinity,
    queryFn: async (): Promise<ArrayBuffer> =>
      unwrap(
        api.GET("/v1/inbound/{id}/attachments/{part}", { params: { header: scoped(project), path: { id, part } }, parseAs: "arrayBuffer" }),
      ),
  };
}

export function useReprocessInbound() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) =>
      unwrap(api.POST("/v1/inbound/{id}/reprocess", { params: { header: scoped(p), path: { id } } })),
    onSuccess: (_d, id) => {
      void qc.invalidateQueries({ queryKey: [p, "inbound"] });
      void qc.invalidateQueries({ queryKey: [p, "inbound-item", id] });
      void qc.invalidateQueries({ queryKey: [p, "events", id] });
    },
  });
}

/** Admin scope only; callers must handle the 403 (the setup checklist does). */
export function useApiKeys() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "api-keys"],
    queryFn: () => unwrap(api.GET("/v1/api-keys", { params: { header: scoped(p) } })),
    refetchInterval: LIVE,
  });
}

export function useDomains() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "domains"],
    queryFn: () => unwrap(api.GET("/v1/domains", { params: { header: scoped(p) } })),
  });
}

export function useDomainRecords(id: string | undefined) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "domain-records", id],
    enabled: id !== undefined,
    queryFn: () =>
      unwrap(api.GET("/v1/domains/{id}/records", { params: { header: scoped(p), path: { id: id ?? "" } } })),
  });
}

export function useCreateDomain() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (name: string) =>
      unwrap(api.POST("/v1/domains", { params: { header: scoped(p) }, body: { name } })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "domains"] }),
  });
}

export function useVerifyDomain() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) =>
      unwrap(api.POST("/v1/domains/{id}/verify", { params: { header: scoped(p), path: { id } } })),
    onSuccess: (data, id) => {
      qc.setQueryData([p, "domain-records", id], data);
      void qc.invalidateQueries({ queryKey: [p, "domains"] });
    },
  });
}

export function useDeleteDomain() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    // A 204 has no body for unwrap to return, so read the error shape directly.
    mutationFn: async (id: string) => {
      const res = await api.DELETE("/v1/domains/{id}", { params: { header: scoped(p), path: { id } } });
      if (res.error !== undefined || !res.response.ok) {
        // SAFETY: a failed DELETE returns the spec's Error body or no body; both shapes are handled below.
        const e = res.error as Schemas["Error"] | undefined;
        throw new ApiError(res.response.status, e?.error?.code ?? `http_${res.response.status}`, e?.error?.message ?? "The request failed.");
      }
    },
    onSuccess: (_data, id) => {
      qc.removeQueries({ queryKey: [p, "domain-records", id] });
      void qc.invalidateQueries({ queryKey: [p, "domains"] });
    },
  });
}

export function useSuppressions(filter: { type?: Schemas["SuppressionType"] | undefined; q?: string | undefined } = {}) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "suppressions", filter.type ?? "", filter.q?.trim() ?? ""],
    queryFn: () =>
      unwrap(
        api.GET("/v1/suppressions", {
          params: { header: scoped(p), query: { type: filter.type, q: filter.q?.trim() || undefined } },
        }),
      ),
    placeholderData: keepPreviousData,
    refetchInterval: LIVE,
  });
}

export function useCreateSuppression() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["CreateSuppressionRequest"]) =>
      unwrap(api.POST("/v1/suppressions", { params: { header: scoped(p) }, body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "suppressions"] }),
  });
}

export function useDeleteSuppression() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) =>
      unwrap(api.DELETE("/v1/suppressions/{id}", { params: { header: scoped(p), path: { id } } })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "suppressions"] }),
  });
}

export function useImportSuppressions() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (entries: Schemas["CreateSuppressionRequest"][]) =>
      unwrap(api.POST("/v1/suppressions/import", { params: { header: scoped(p) }, body: { entries } })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "suppressions"] }),
  });
}

export function useWebhookEndpoints() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "webhooks"],
    queryFn: () => unwrap(api.GET("/v1/webhook-endpoints", { params: { header: scoped(p) } })),
    refetchInterval: LIVE,
  });
}

export function useDeliveries(endpointId: string | undefined) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "deliveries", endpointId],
    enabled: endpointId !== undefined,
    queryFn: () =>
      unwrap(
        api.GET("/v1/webhook-endpoints/{id}/deliveries", {
          params: { header: scoped(p), path: { id: endpointId ?? "" }, query: { limit: 200 } },
        }),
      ),
    refetchInterval: LIVE,
  });
}

export function useTestWebhook() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) =>
      unwrap(api.POST("/v1/webhook-endpoints/{id}/test", { params: { header: scoped(p), path: { id } } })),
    onSuccess: (_d, id) => qc.invalidateQueries({ queryKey: [p, "deliveries", id] }),
  });
}

export function useCreateWebhook() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["CreateWebhookEndpointRequest"]) =>
      unwrap(api.POST("/v1/webhook-endpoints", { params: { header: scoped(p) }, body })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "webhooks"] }),
  });
}

export function useUpdateWebhook() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (arg: { id: string; body: Schemas["UpdateWebhookEndpointRequest"] }) =>
      unwrap(api.PATCH("/v1/webhook-endpoints/{id}", { params: { header: scoped(p), path: { id: arg.id } }, body: arg.body })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "webhooks"] }),
  });
}

export function useDeleteWebhook() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) => {
      const res = await api.DELETE("/v1/webhook-endpoints/{id}", { params: { header: scoped(p), path: { id } } });
      if (res.error !== undefined || !res.response.ok) {
        // SAFETY: a failed DELETE returns the spec's Error body or no body; both shapes are handled below.
        const e = res.error as Schemas["Error"] | undefined;
        throw new ApiError(res.response.status, e?.error?.code ?? `http_${res.response.status}`, e?.error?.message ?? "The request failed.");
      }
    },
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "webhooks"] }),
  });
}

export function useRotateWebhookSecret() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) =>
      unwrap(api.POST("/v1/webhook-endpoints/{id}/rotate-secret", { params: { header: scoped(p), path: { id } } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "webhooks"] }),
  });
}

export function useReplayDelivery() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) =>
      unwrap(api.POST("/v1/webhook-deliveries/{id}/replay", { params: { header: scoped(p), path: { id } } })),
    onSuccess: (d) => {
      void qc.invalidateQueries({ queryKey: [p, "deliveries", d.endpoint_id] });
      void qc.invalidateQueries({ queryKey: [p, "webhooks"] });
    },
  });
}

// --- Audience (v0.3): templates picker, topics, segments, broadcasts, triggers ---

export function useTemplates() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "templates"],
    queryFn: () => unwrap(api.GET("/v1/templates", { params: { header: scoped(p) } })),
  });
}

export function useTopics() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "topics"],
    queryFn: () => unwrap(api.GET("/v1/topics", { params: { header: scoped(p) } })),
    refetchInterval: LIVE,
  });
}

export function useCreateTopic() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (name: string) => unwrap(api.POST("/v1/topics", { params: { header: scoped(p) }, body: { name } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "topics"] }),
  });
}

export function useUpdateTopic() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (arg: { id: string; name: string }) =>
      unwrap(api.PATCH("/v1/topics/{id}", { params: { header: scoped(p), path: { id: arg.id } }, body: { name: arg.name } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "topics"] }),
  });
}

export function useDeleteTopic() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE("/v1/topics/{id}", { params: { header: scoped(p), path: { id } } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "topics"] }),
  });
}

export function useSegments() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "segments"],
    queryFn: () => unwrap(api.GET("/v1/segments", { params: { header: scoped(p) } })),
    refetchInterval: LIVE,
  });
}

export function useSegment(id: string | undefined) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "segment", id],
    enabled: id !== undefined,
    queryFn: () => unwrap(api.GET("/v1/segments/{id}", { params: { header: scoped(p), path: { id: id ?? "" } } })),
    refetchInterval: LIVE,
  });
}

export function useCreateSegment() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["CreateSegmentRequest"]) =>
      unwrap(api.POST("/v1/segments", { params: { header: scoped(p) }, body })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "segments"] }),
  });
}

export function useUpdateSegment() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (arg: { id: string; body: Schemas["UpdateSegmentRequest"] }) =>
      unwrap(api.PATCH("/v1/segments/{id}", { params: { header: scoped(p), path: { id: arg.id } }, body: arg.body })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "segments"] }),
  });
}

export function useDeleteSegment() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE("/v1/segments/{id}", { params: { header: scoped(p), path: { id } } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "segments"] }),
  });
}

export function useSegmentPreview(definition: Schemas["SegmentDefinition"], enabled: boolean) {
  const p = useProject();
  const key = JSON.stringify(definition);
  return useQuery({
    queryKey: [p, "segment-preview", key],
    enabled,
    // SAFETY: key is the JSON form of the definition built by the caller.
    queryFn: () => unwrap(api.POST("/v1/segments/preview", { params: { header: scoped(p) }, body: { definition: JSON.parse(key) as Schemas["SegmentDefinition"], limit: 50 } })),
    placeholderData: keepPreviousData,
  });
}

export function useSegmentContacts(id: string | undefined) {
  const p = useProject();
  return useInfiniteQuery({
    queryKey: [p, "segment", id, "contacts"],
    enabled: id !== undefined,
    queryFn: ({ pageParam }) =>
      unwrap(
        api.GET("/v1/segments/{id}/contacts", {
          params: { header: scoped(p), path: { id: id ?? "" }, query: { limit: 50, cursor: pageParam } },
        }),
      ),
    // SAFETY: widens the literal undefined to the cursor type; the first page has no cursor.
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
  });
}

export function useBroadcasts() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "broadcasts"],
    queryFn: () => unwrap(api.GET("/v1/broadcasts", { params: { header: scoped(p) } })),
    refetchInterval: LIVE,
  });
}

export function useBroadcast(id: string | undefined) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "broadcast", id],
    enabled: id !== undefined,
    queryFn: () => unwrap(api.GET("/v1/broadcasts/{id}", { params: { header: scoped(p), path: { id: id ?? "" } } })),
    refetchInterval: LIVE,
  });
}

export function useCreateBroadcast() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["CreateBroadcastRequest"]) =>
      unwrap(api.POST("/v1/broadcasts", { params: { header: scoped(p) }, body })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "broadcasts"] }),
  });
}

export function useBroadcastAction() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (arg: { id: string; action: "start" | "pause" | "resume" | "cancel" }): Promise<Schemas["Broadcast"]> => {
      const path = { header: scoped(p), path: { id: arg.id } };
      switch (arg.action) {
        case "start":
          return unwrap(api.POST("/v1/broadcasts/{id}/start", { params: path }));
        case "pause":
          return unwrap(api.POST("/v1/broadcasts/{id}/pause", { params: path }));
        case "resume":
          return unwrap(api.POST("/v1/broadcasts/{id}/resume", { params: path }));
        case "cancel":
          return unwrap(api.POST("/v1/broadcasts/{id}/cancel", { params: path }));
      }
    },
    onSuccess: (_d, arg) => {
      void qc.invalidateQueries({ queryKey: [p, "broadcasts"] });
      void qc.invalidateQueries({ queryKey: [p, "broadcast", arg.id] });
    },
  });
}

export function useTriggers() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "triggers"],
    queryFn: () => unwrap(api.GET("/v1/triggers", { params: { header: scoped(p) } })),
    refetchInterval: LIVE,
  });
}

export function useTrigger(id: string | undefined) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "trigger", id],
    enabled: id !== undefined,
    queryFn: () => unwrap(api.GET("/v1/triggers/{id}", { params: { header: scoped(p), path: { id: id ?? "" } } })),
  });
}

export function useTriggerFirings(id: string | undefined) {
  const p = useProject();
  return useInfiniteQuery({
    queryKey: [p, "trigger", id, "firings"],
    enabled: id !== undefined,
    queryFn: ({ pageParam }) =>
      unwrap(
        api.GET("/v1/triggers/{id}/firings", {
          params: { header: scoped(p), path: { id: id ?? "" }, query: { limit: 50, cursor: pageParam } },
        }),
      ),
    // SAFETY: widens the literal undefined to the cursor type; the first page has no cursor.
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    refetchInterval: LIVE,
  });
}

export function useCreateTrigger() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["CreateTriggerRequest"]) =>
      unwrap(api.POST("/v1/triggers", { params: { header: scoped(p) }, body })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "triggers"] }),
  });
}

export function useUpdateTrigger() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (arg: { id: string; body: Schemas["UpdateTriggerRequest"] }) =>
      unwrap(api.PATCH("/v1/triggers/{id}", { params: { header: scoped(p), path: { id: arg.id } }, body: arg.body })),
    onSuccess: (_d, arg) => {
      void qc.invalidateQueries({ queryKey: [p, "triggers"] });
      void qc.invalidateQueries({ queryKey: [p, "trigger", arg.id] });
      void qc.invalidateQueries({ queryKey: [p, "trigger", arg.id, "firings"] });
    },
  });
}

export function useDeleteTrigger() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE("/v1/triggers/{id}", { params: { header: scoped(p), path: { id } } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "triggers"] }),
  });
}
