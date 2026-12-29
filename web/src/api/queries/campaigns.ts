import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { useProject } from "@/lib/project";

import { api, scoped, unwrap, type Schemas } from "../client";

/** The project's campaign rules (settings:admin). No retries: a 403 should show at once. */
export function useCampaignSettings() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "campaign-settings"],
    queryFn: () => unwrap(api.GET("/v1/settings/campaigns", { params: { header: scoped(p) } })),
    retry: false,
  });
}

export function useUpdateCampaignSettings() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["CampaignSettingsUpdate"]) =>
      unwrap(api.PATCH("/v1/settings/campaigns", { params: { header: scoped(p) }, body })),
    onSuccess: (data) => {
      qc.setQueryData([p, "campaign-settings"], data);
      void qc.invalidateQueries({ queryKey: [p, "broadcast-preflight"] });
    },
  });
}

export function usePreflight(id: string, enabled: boolean) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "broadcast-preflight", id],
    enabled,
    queryFn: () => unwrap(api.GET("/v1/broadcasts/{id}/preflight", { params: { header: scoped(p), path: { id } } })),
  });
}

export function useBroadcastInsights(id: string, enabled: boolean) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "broadcast-insights", id],
    enabled,
    queryFn: () => unwrap(api.GET("/v1/broadcasts/{id}/insights", { params: { header: scoped(p), path: { id } } })),
    refetchInterval: 15_000,
  });
}

export function useUpdateBroadcast() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (arg: { id: string; body: Schemas["UpdateBroadcastRequest"] }) =>
      unwrap(api.PATCH("/v1/broadcasts/{id}", { params: { header: scoped(p), path: { id: arg.id } }, body: arg.body })),
    onSuccess: (data) => {
      qc.setQueryData([p, "broadcast", data.id], data);
      void qc.invalidateQueries({ queryKey: [p, "broadcasts"] });
      void qc.invalidateQueries({ queryKey: [p, "broadcast-preflight", data.id] });
    },
  });
}

export function useTestBroadcast() {
  const p = useProject();
  return useMutation({
    mutationFn: (arg: { id: string; to: string[] }) =>
      unwrap(api.POST("/v1/broadcasts/{id}/test", { params: { header: scoped(p), path: { id: arg.id } }, body: { to: arg.to } })),
  });
}
