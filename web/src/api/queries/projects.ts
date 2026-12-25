import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { useProject } from "@/lib/project";

import { api, ApiError, scoped, unwrap, type Schemas } from "../client";

export function useProjects() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "projects"],
    queryFn: () => unwrap(api.GET("/v1/projects", { params: { header: scoped(p) } })),
  });
}

export function useCreateProject() {
  const qc = useQueryClient();
  const p = useProject();
  return useMutation({
    mutationFn: (body: Schemas["CreateProjectRequest"]) => unwrap(api.POST("/v1/projects", { params: { header: scoped(p) }, body })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["me"] });
      void qc.invalidateQueries({ predicate: (q) => q.queryKey[1] === "projects" });
    },
  });
}

export function useRenameProject() {
  const qc = useQueryClient();
  const p = useProject();
  return useMutation({
    mutationFn: ({ slug, name }: { slug: string; name: string }) =>
      unwrap(api.PATCH("/v1/projects/{slug}", { params: { path: { slug }, header: scoped(p) }, body: { name } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["me"] });
      void qc.invalidateQueries({ predicate: (q) => q.queryKey[1] === "projects" });
    },
  });
}

export function useDeleteProject() {
  const qc = useQueryClient();
  const p = useProject();
  return useMutation({
    // 204 has no body, so unwrap (which expects data) does not fit here.
    mutationFn: async (slug: string) => {
      const { error, response } = await api.DELETE("/v1/projects/{slug}", { params: { path: { slug }, header: scoped(p) } });
      if (error !== undefined || !response.ok) {
        // SAFETY: error is the spec's default Error body when present; absent on a bare non-2xx.
        const e = error as Schemas["Error"] | undefined;
        throw e
          ? new ApiError(response.status, e.error.code, e.error.message, e.error.request_id)
          : new ApiError(response.status, `http_${response.status}`, response.statusText || "Request failed");
      }
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["me"] });
      void qc.invalidateQueries({ predicate: (q) => q.queryKey[1] === "projects" });
    },
  });
}
/** The project record by slug (admin scope); Settings reads the current default provider from it. No retries: a 403 for non-admins should show at once. */
export function useProjectRecord(slug: string) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "project-record", slug],
    queryFn: () => unwrap(api.GET("/v1/projects/{slug}", { params: { path: { slug }, header: scoped(p) } })),
    retry: false,
  });
}

export function useSetProjectDefaultProvider(slug: string) {
  const qc = useQueryClient();
  const p = useProject();
  return useMutation({
    mutationFn: (defaultProviderId: string | null) =>
      unwrap(api.PATCH("/v1/projects/{slug}", { params: { path: { slug }, header: scoped(p) }, body: { default_provider_id: defaultProviderId } })),
    onSuccess: (data) => qc.setQueryData([p, "project-record", slug], data),
  });
}
