import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { useProject } from "@/lib/project";

import { api, scoped, unwrap, type Schemas } from "../client";

import { LIVE } from "./shared";

/** Admin scope only; callers must handle the 403 (the setup checklist does). */
export function useApiKeys() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "api-keys"],
    queryFn: () => unwrap(api.GET("/v1/api-keys", { params: { header: scoped(p) } })),
    refetchInterval: LIVE,
  });
}
export function useCreateApiKey() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["CreateApiKeyRequest"]) =>
      unwrap(api.POST("/v1/api-keys", { params: { header: scoped(p) }, body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "api-keys"] }),
  });
}

export function useRevokeApiKey() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) =>
      unwrap(api.DELETE("/v1/api-keys/{id}", { params: { header: scoped(p), path: { id } } })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "api-keys"] }),
  });
}
