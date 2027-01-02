import { keepPreviousData, useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { useProject } from "@/lib/project";

import { api, scoped, unwrap, type Schemas } from "../client";

export function useRetentionSettings() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "retention"],
    queryFn: () => unwrap(api.GET("/v1/settings/retention", { params: { header: scoped(p) } })),
  });
}

export function useUpdateRetentionSettings() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["RetentionSettingsUpdate"]) =>
      unwrap(api.PATCH("/v1/settings/retention", { params: { header: scoped(p) }, body })),
    onSuccess: (data) => qc.setQueryData([p, "retention"], data),
  });
}

/** The project's tracking switch and custom tracking domain (admin scope); Settings edits them. No retries: a 403 for non-admins should show at once. */
export function useTrackingSettings() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "tracking"],
    queryFn: () => unwrap(api.GET("/v1/settings/tracking", { params: { header: scoped(p) } })),
    retry: false,
  });
}

export function useUpdateTrackingSettings() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["TrackingSettingsUpdate"]) =>
      unwrap(api.PATCH("/v1/settings/tracking", { params: { header: scoped(p) }, body })),
    onSuccess: (data) => qc.setQueryData([p, "tracking"], data),
  });
}

export function useVerifyTrackingDomain() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () =>
      unwrap(api.POST("/v1/settings/tracking/verify", { params: { header: scoped(p) } })),
    onSuccess: (data) => qc.setQueryData([p, "tracking"], data),
  });
}

/** The project's stored rate-limit overrides (admin scope); Settings edits them. No retries: a 403 for non-admins should show at once. */
export function useProjectRateLimits(slug: string) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "project-rate-limits", slug],
    queryFn: () => unwrap(api.GET("/v1/projects/{slug}/rate-limits", { params: { path: { slug }, header: scoped(p) } })),
    retry: false,
  });
}

export function useSetProjectRateLimits(slug: string) {
  const qc = useQueryClient();
  const p = useProject();
  return useMutation({
    mutationFn: (body: Schemas["ProjectRateLimitsUpdate"]) =>
      unwrap(api.PUT("/v1/projects/{slug}/rate-limits", { params: { path: { slug }, header: scoped(p) }, body })),
    onSuccess: (data) => qc.setQueryData([p, "project-rate-limits", slug], data),
  });
}

export function useAlertThresholds() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "alert-thresholds"],
    queryFn: () => unwrap(api.GET("/v1/settings/alert-thresholds", { params: { header: scoped(p) } })),
    retry: false,
  });
}

export function useUpdateAlertThresholds() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["AlertThresholdsUpdate"]) =>
      unwrap(api.PATCH("/v1/settings/alert-thresholds", { params: { header: scoped(p) }, body })),
    onSuccess: (data) => {
      qc.setQueryData([p, "alert-thresholds"], data);
      void qc.invalidateQueries({ queryKey: [p, "stats"] });
    },
  });
}

export function useUsageLimits() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "usage-limits"],
    queryFn: () => unwrap(api.GET("/v1/settings/usage-limits", { params: { header: scoped(p) } })),
    retry: false,
  });
}

export function useUpdateUsageLimits() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["UsageLimitsUpdate"]) =>
      unwrap(api.PATCH("/v1/settings/usage-limits", { params: { header: scoped(p) }, body })),
    onSuccess: (data) => {
      qc.setQueryData([p, "usage-limits"], data);
      void qc.invalidateQueries({ queryKey: [p, "stats"] });
    },
  });
}

/** The project audit log (Settings), newest first; `type` is an exact type or a `prefix.*` filter and `actorType` narrows by who acted. Admin-only on the API. */
export function useAuditEvents(type: string, actorType: string) {
  const p = useProject();
  return useInfiniteQuery({
    queryKey: [p, "audit-events", type, actorType],
    queryFn: ({ pageParam }) =>
      unwrap(
        api.GET("/v1/audit-log", {
          params: {
            header: scoped(p),
            query: {
              limit: 50,
              cursor: pageParam,
              type: type || undefined,
              // SAFETY: actorType is only ever "", "user" or "api_key" (the Seg options in AuditTab), so the widened union is exact.
              actor_type: (actorType || undefined) as "user" | "api_key" | undefined,
            },
          },
        }),
      ),
    // SAFETY: widens the literal undefined to the cursor type; the first page has no cursor.
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    placeholderData: keepPreviousData,
  });
}

/** Walk the durable hash-chained audit trail and verify every link (admin scope). */
export function useVerifyAuditChain() {
  const p = useProject();
  return useMutation({
    mutationFn: () => unwrap(api.GET("/v1/audit-log/verify", { params: { header: scoped(p) } })),
  });
}

export function useAuditCheckpoint() {
  const p = useProject();
  return useMutation({
    mutationFn: () => unwrap(api.GET("/v1/audit-log/checkpoint", { params: { header: scoped(p) } })),
  });
}

export function useSecuritySettings() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "security-settings"],
    queryFn: () => unwrap(api.GET("/v1/settings/security", { params: { header: scoped(p) } })),
    retry: false,
  });
}

export function useUpdateSecuritySettings() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["SecuritySettingsUpdate"]) =>
      unwrap(api.PATCH("/v1/settings/security", { params: { header: scoped(p) }, body })),
    onSuccess: (data) => qc.setQueryData([p, "security-settings"], data),
  });
}

export function useSettingsSchema() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "settings-schema"],
    queryFn: () => unwrap(api.GET("/v1/settings/schema", { params: { header: scoped(p) } })),
    retry: false,
  });
}

export function useInstanceSettings() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "instance-settings"],
    queryFn: () => unwrap(api.GET("/v1/settings/instance", { params: { header: scoped(p) } })),
    retry: false,
  });
}

export function useUpdateInstanceSettings() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["InstanceSettingsUpdate"]) =>
      unwrap(api.PATCH("/v1/settings/instance", { params: { header: scoped(p) }, body })),
    onSuccess: (data) => {
      if (!data.dry_run) {
        qc.setQueryData([p, "instance-settings"], {
          settings: data.settings,
          env_sync: data.env_sync,
          restart_required: data.restart_required,
        });
        void qc.invalidateQueries({ queryKey: [p, "posture"] });
      }
    },
  });
}

export function useUnsetInstanceSetting() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (key: string) =>
      unwrap(api.DELETE("/v1/settings/instance/{key}", { params: { path: { key }, header: scoped(p) } })),
    onSuccess: (data) => {
      qc.setQueryData([p, "instance-settings"], {
        settings: data.settings,
        env_sync: data.env_sync,
        restart_required: data.restart_required,
      });
      void qc.invalidateQueries({ queryKey: [p, "posture"] });
    },
  });
}

export function useSyncInstanceSettings() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () =>
      unwrap(api.POST("/v1/settings/instance/sync", { params: { header: scoped(p) } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "instance-settings"] }),
  });
}
