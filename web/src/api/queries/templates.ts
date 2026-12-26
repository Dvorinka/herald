import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { useProject } from "@/lib/project";

import { api, scoped, unwrap, type Schemas } from "../client";

export function useTemplates() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "templates"],
    queryFn: () => unwrap(api.GET("/v1/templates", { params: { header: scoped(p) } })),
  });
}

export function useTemplate(id: string | undefined) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "template", id],
    enabled: id !== undefined,
    queryFn: () => unwrap(api.GET("/v1/templates/{id}", { params: { header: scoped(p), path: { id: id ?? "" } } })),
  });
}

export function useTemplateVersions(id: string | undefined) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "template-versions", id],
    enabled: id !== undefined,
    queryFn: () => unwrap(api.GET("/v1/templates/{id}/versions", { params: { header: scoped(p), path: { id: id ?? "" } } })),
  });
}

export function useCreateTemplate() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["CreateTemplateRequest"]) =>
      unwrap(api.POST("/v1/templates", { params: { header: scoped(p) }, body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "templates"] }),
  });
}

export function useUpdateTemplate() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (arg: { id: string; body: Schemas["UpdateTemplateRequest"] }) =>
      unwrap(api.PATCH("/v1/templates/{id}", { params: { header: scoped(p), path: { id: arg.id } }, body: arg.body })),
    onSuccess: (_d, arg) => {
      void qc.invalidateQueries({ queryKey: [p, "templates"] });
      void qc.invalidateQueries({ queryKey: [p, "template", arg.id] });
      void qc.invalidateQueries({ queryKey: [p, "template-versions", arg.id] });
    },
  });
}

export function useDeleteTemplate() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    // A 204 has no body for unwrap to return; only errors go through it.
    mutationFn: async (id: string) => {
      const res = await api.DELETE("/v1/templates/{id}", { params: { header: scoped(p), path: { id } } });
      if (!res.response.ok) return unwrap(Promise.resolve(res));
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "templates"] }),
  });
}

export function usePreviewTemplate() {
  const p = useProject();
  return useMutation({
    mutationFn: (arg: { id: string; body: Schemas["PreviewTemplateRequest"] }) =>
      unwrap(api.POST("/v1/templates/{id}/preview", { params: { header: scoped(p), path: { id: arg.id } }, body: arg.body })),
  });
}

export function useTestSendTemplate() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (arg: { id: string; body: Schemas["TestSendTemplateRequest"] }) =>
      unwrap(api.POST("/v1/templates/{id}/test-send", { params: { header: scoped(p), path: { id: arg.id } }, body: arg.body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "emails"] }),
  });
}
