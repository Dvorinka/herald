import { keepPreviousData, useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { useProject } from "@/lib/project";

import { api, scoped, unwrap, type Schemas } from "../client";

import { LIVE } from "./shared";

// --- Audience (v0.3): topics, segments, broadcasts, triggers ---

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
