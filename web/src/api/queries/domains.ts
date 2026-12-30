import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { useProject } from "@/lib/project";

import { api, ApiError, scoped, unwrap, type Schemas } from "../client";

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

export function useDomainTracking(id: string | undefined) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "domain-tracking", id],
    enabled: id !== undefined,
    queryFn: () => unwrap(api.GET("/v1/domains/{id}/tracking", { params: { header: scoped(p), path: { id: id ?? "" } } })),
  });
}

export function useUpdateDomainTracking() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (args: { id: string; body: Schemas["DomainTrackingUpdate"] }) =>
      unwrap(api.PATCH("/v1/domains/{id}/tracking", { params: { header: scoped(p), path: { id: args.id } }, body: args.body })),
    onSuccess: (_data, args) => {
      void qc.invalidateQueries({ queryKey: [p, "domain-tracking", args.id] });
    },
  });
}

export function useVerifyDomainTracking() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) =>
      unwrap(api.POST("/v1/domains/{id}/tracking/verify", { params: { header: scoped(p), path: { id } } })),
    onSuccess: (_data, id) => {
      void qc.invalidateQueries({ queryKey: [p, "domain-tracking", id] });
    },
  });
}

export function useDomainHealthHistory(id: string | undefined) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "domain-health-history", id],
    enabled: id !== undefined,
    queryFn: () =>
      unwrap(api.GET("/v1/domains/{id}/health-history", { params: { header: scoped(p), path: { id: id ?? "" } } })),
  });
}

export function useCreateDomain() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (arg: string | Schemas["CreateDomainRequest"]) =>
      unwrap(api.POST("/v1/domains", { params: { header: scoped(p) }, body: typeof arg === "string" ? { name: arg } : arg })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "domains"] }),
  });
}

export function useUpdateDomain() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (args: { id: string; body: Schemas["UpdateDomainRequest"] }) =>
      unwrap(api.PATCH("/v1/domains/{id}", { params: { header: scoped(p), path: { id: args.id } }, body: args.body })),
    onSuccess: (_data, args) => {
      void qc.invalidateQueries({ queryKey: [p, "domains"] });
      void qc.invalidateQueries({ queryKey: [p, "domain-records", args.id] });
    },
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

export function useSenders() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "senders"],
    queryFn: () => unwrap(api.GET("/v1/senders", { params: { header: scoped(p) } })),
  });
}

export function useCreateSender() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["CreateSenderIdentityRequest"]) =>
      unwrap(api.POST("/v1/senders", { params: { header: scoped(p) }, body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "senders"] }),
  });
}

export function useUpdateSender() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (args: { id: string; body: Schemas["UpdateSenderIdentityRequest"] }) =>
      unwrap(api.PATCH("/v1/senders/{id}", { params: { header: scoped(p), path: { id: args.id } }, body: args.body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "senders"] }),
  });
}

export function useDeleteSender() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) => {
      const res = await api.DELETE("/v1/senders/{id}", { params: { header: scoped(p), path: { id } } });
      if (res.error !== undefined || !res.response.ok) {
        // SAFETY: a failed DELETE returns the spec's Error body or no body; both shapes are handled below.
        const e = res.error as Schemas["Error"] | undefined;
        throw new ApiError(res.response.status, e?.error?.code ?? `http_${res.response.status}`, e?.error?.message ?? "The request failed.");
      }
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "senders"] }),
  });
}
