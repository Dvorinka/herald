import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { useProject } from "@/lib/project";

import { api, ApiError, scoped, unwrap, type Schemas } from "../client";

export function useProviders() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "providers"],
    queryFn: () => unwrap(api.GET("/v1/providers", { params: { header: scoped(p) } })),
  });
}

/** Live AWS SES quota and CloudWatch usage for one SES provider row. */
export function useProviderMonitoring(id: string, enabled: boolean) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "provider-monitoring", id],
    queryFn: () => unwrap(api.GET("/v1/providers/{id}/monitoring", { params: { header: scoped(p), path: { id } } })),
    enabled: enabled && !!id,
    staleTime: 30_000,
    refetchInterval: 60_000,
    retry: false,
  });
}

export function useProviderHealth() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "provider-health"],
    queryFn: () => unwrap(api.GET("/v1/providers/health", { params: { header: scoped(p) } })),
  });
}

export function useCreateProvider() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["CreateProviderRequest"]) =>
      unwrap(api.POST("/v1/providers", { params: { header: scoped(p) }, body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "providers"] }),
  });
}

export function useUpdateProvider() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ id, body }: { id: string; body: Schemas["UpdateProviderRequest"] }) =>
      unwrap(api.PATCH("/v1/providers/{id}", { params: { header: scoped(p), path: { id } }, body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "providers"] }),
  });
}

export function useDeleteProvider() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) =>
      unwrap(api.DELETE("/v1/providers/{id}", { params: { header: scoped(p), path: { id } } })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "providers"] }),
  });
}

export function useDirectWarmupSchedules() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "direct-warmup-schedules"],
    queryFn: () => unwrap(api.GET("/v1/direct-warmup-schedules", { params: { header: scoped(p) } })),
  });
}

export function useCreateDirectWarmupSchedule() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["CreateDirectWarmupScheduleRequest"]) =>
      unwrap(api.POST("/v1/direct-warmup-schedules", { params: { header: scoped(p) }, body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "direct-warmup-schedules"] }),
  });
}

export function useUpdateDirectWarmupSchedule() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ id, body }: { id: string; body: Schemas["UpdateDirectWarmupScheduleRequest"] }) =>
      unwrap(api.PATCH("/v1/direct-warmup-schedules/{id}", { params: { header: scoped(p), path: { id } }, body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "direct-warmup-schedules"] }),
  });
}

export function useDeleteDirectWarmupSchedule() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) =>
      unwrap(api.DELETE("/v1/direct-warmup-schedules/{id}", { params: { header: scoped(p), path: { id } } })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "direct-warmup-schedules"] }),
  });
}

export function useInboundSources() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "inbound-sources"],
    queryFn: () => unwrap(api.GET("/v1/inbound-sources", { params: { header: scoped(p) } })),
  });
}

export function useCreateInboundSource() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["CreateInboundSourceRequest"]) =>
      unwrap(api.POST("/v1/inbound-sources", { params: { header: scoped(p) }, body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "inbound-sources"] }),
  });
}

export function useUpdateInboundSource() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ id, body }: { id: string; body: Schemas["UpdateInboundSourceRequest"] }) =>
      unwrap(api.PATCH("/v1/inbound-sources/{id}", { params: { header: scoped(p), path: { id } }, body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "inbound-sources"] }),
  });
}

export function useDeleteInboundSource() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) =>
      unwrap(api.DELETE("/v1/inbound-sources/{id}", { params: { header: scoped(p), path: { id } } })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "inbound-sources"] }),
  });
}

export function useTestInboundSource() {
  const p = useProject();
  return useMutation({
    mutationFn: (id: string) =>
      unwrap(api.POST("/v1/inbound-sources/{id}/test", { params: { header: scoped(p), path: { id } } })),
  });
}

export function useRotateInboundSourceToken() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) =>
      unwrap(api.POST("/v1/inbound-sources/{id}/rotate-token", { params: { header: scoped(p), path: { id } } })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "inbound-sources"] }),
  });
}

/** Inbound routing rules in evaluation order (admin scope); the Routes screen lists and edits them. */
export function useInboundRoutes() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "inbound-routes"],
    queryFn: () => unwrap(api.GET("/v1/inbound-routes", { params: { header: scoped(p) } })),
  });
}

export function useCreateInboundRoute() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["CreateInboundRouteRequest"]) =>
      unwrap(api.POST("/v1/inbound-routes", { params: { header: scoped(p) }, body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "inbound-routes"] }),
  });
}

export function useUpdateInboundRoute() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ id, body }: { id: string; body: Schemas["UpdateInboundRouteRequest"] }) =>
      unwrap(api.PATCH("/v1/inbound-routes/{id}", { params: { header: scoped(p), path: { id } }, body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "inbound-routes"] }),
  });
}

/** Tests routing rules against a sample message; nothing is persisted, so there is nothing to invalidate. */
export function useTestInboundRoute() {
  const p = useProject();
  return useMutation({
    mutationFn: (body: Schemas["TestInboundRouteRequest"]) =>
      unwrap(api.POST("/v1/inbound-routes/test", { params: { header: scoped(p) }, body })),
  });
}

export function useDeleteInboundRoute() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    // A 204 has no body, so unwrap (which expects data) does not fit here.
    mutationFn: async (id: string) => {
      const res = await api.DELETE("/v1/inbound-routes/{id}", { params: { header: scoped(p), path: { id } } });
      if (res.error !== undefined || !res.response.ok) {
        // SAFETY: a failed DELETE returns the spec's Error body or no body; both shapes are handled below.
        const e = res.error as Schemas["Error"] | undefined;
        throw new ApiError(res.response.status, e?.error?.code ?? `http_${res.response.status}`, e?.error?.message ?? "The request failed.");
      }
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "inbound-routes"] }),
  });
}

export function useTestProviderConnection() {
  const p = useProject();
  return useMutation({
    mutationFn: (id: string) =>
      unwrap(api.POST("/v1/providers/{id}/test-connection", { params: { header: scoped(p), path: { id } } })),
  });
}

export function useUpdateDomainProvider() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ id, providerId }: { id: string; providerId: string | null }) =>
      unwrap(api.PATCH("/v1/domains/{id}", { params: { header: scoped(p), path: { id } }, body: { provider_id: providerId } })),
    onSuccess: (_d, { id }) => {
      void qc.invalidateQueries({ queryKey: [p, "domains"] });
      void qc.invalidateQueries({ queryKey: [p, "domain-records", id] });
      void qc.invalidateQueries({ queryKey: [p, "providers"] });
    },
  });
}
