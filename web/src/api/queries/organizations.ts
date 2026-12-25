import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { api, csrfToken, unwrap, type Schemas } from "../client";

// Organizations (v1.0) are session calls above projects: no Herald-Project
// scope, CSRF echoed in the typed header parameter like the member ops.
const orgCsrf = () => ({ "X-Herald-CSRF": csrfToken() ?? "" });

export function useOrganizations() {
  return useQuery({
    queryKey: ["organizations"],
    queryFn: () => unwrap(api.GET("/v1/organizations")),
    staleTime: 60_000,
  });
}

export function useOrganization(id: string) {
  return useQuery({
    queryKey: ["organization", id],
    queryFn: () => unwrap(api.GET("/v1/organizations/{orgId}", { params: { path: { orgId: id } } })),
    enabled: id !== "",
    retry: false,
  });
}

/** Every org detail in one query, for the project switcher grouping and the Projects screen's org pills; costs one list call when the user has no organizations. */
export function useOrganizationDetails(enabled = true) {
  return useQuery({
    queryKey: ["organizations", "details"],
    staleTime: 60_000,
    enabled,
    queryFn: async (): Promise<Schemas["OrganizationDetail"][]> => {
      const list = await unwrap(api.GET("/v1/organizations"));
      return Promise.all(list.organizations.map((o) => unwrap(api.GET("/v1/organizations/{orgId}", { params: { path: { orgId: o.id } } }))));
    },
  });
}

export function useCreateOrganization() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (name: string) =>
      unwrap(api.POST("/v1/organizations", { params: { header: orgCsrf() }, body: { name } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["organizations"] });
      void qc.invalidateQueries({ queryKey: ["organization"] });
    },
  });
}

export function useAddOrganizationMember(orgId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["AddOrganizationMemberRequest"]) =>
      unwrap(api.POST("/v1/organizations/{orgId}/members", { params: { header: orgCsrf(), path: { orgId } }, body })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["organization", orgId] });
      void qc.invalidateQueries({ queryKey: ["organizations"] });
    },
  });
}

export function useRemoveOrganizationMember(orgId: string) {
  const qc = useQueryClient();
  return useMutation({
    // 204 has no body; unwrap turns a bare 204 into undefined (see client.ts).
    mutationFn: (userId: string) =>
      unwrap(api.DELETE("/v1/organizations/{orgId}/members/{userId}", { params: { header: orgCsrf(), path: { orgId, userId } } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["organization", orgId] });
      void qc.invalidateQueries({ queryKey: ["organizations"] });
    },
  });
}

export function useAssignOrganizationProject(orgId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (projectId: string) =>
      unwrap(api.POST("/v1/organizations/{orgId}/projects", { params: { header: orgCsrf(), path: { orgId } }, body: { project_id: projectId } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["organization", orgId] });
      void qc.invalidateQueries({ queryKey: ["organizations"] });
    },
  });
}

export function useUpdateOrganizationQuota(orgId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (monthlyMessageLimit: number) =>
      unwrap(api.PATCH("/v1/organizations/{orgId}", { params: { header: orgCsrf(), path: { orgId } }, body: { monthly_message_limit: monthlyMessageLimit } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["organization", orgId] });
      void qc.invalidateQueries({ queryKey: ["organizations"] });
    },
  });
}

export function useUnassignOrganizationProject(orgId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (projectId: string) =>
      unwrap(api.DELETE("/v1/organizations/{orgId}/projects/{projectId}", { params: { header: orgCsrf(), path: { orgId, projectId } } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["organization", orgId] });
      void qc.invalidateQueries({ queryKey: ["organizations"] });
    },
  });
}
