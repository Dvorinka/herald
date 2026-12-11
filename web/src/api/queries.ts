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

export function useInboundList(status?: Schemas["InboundStatus"], q?: string) {
  const p = useProject();
  return useInfiniteQuery({
    queryKey: [p, "inbound", status ?? "all", q ?? ""],
    queryFn: ({ pageParam }) =>
      unwrap(
        api.GET("/v1/inbound", { params: { header: scoped(p), query: { limit: 50, cursor: pageParam, status, q: q || undefined } } }),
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

/** Palette live search: five newest matches for a free-text term, one page each. */
export function useEmailMatches(q: string) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "emails", "matches", q],
    enabled: q.length >= 2,
    queryFn: () => unwrap(api.GET("/v1/emails", { params: { header: scoped(p), query: { limit: 5, q } } })),
  });
}

export function useInboundMatches(q: string) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "inbound", "matches", q],
    enabled: q.length >= 2,
    queryFn: () => unwrap(api.GET("/v1/inbound", { params: { header: scoped(p), query: { limit: 5, q } } })),
  });
}

export function useSuppressionMatches(q: string) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "suppressions", "matches", q],
    enabled: q.length >= 2,
    // SAFETY: this call never sends format=csv, so the wire response is
    // always the JSON list shape; the generated union includes the CSV
    // string variant only because the endpoint can return it.
    queryFn: () =>
      unwrap(api.GET("/v1/suppressions", { params: { header: scoped(p), query: { q } } })) as Promise<{
        data: Schemas["Suppression"][];
      }>,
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

/** The herald_csrf cookie, echoed on session mutations (the members ops declare it as a required header). */
function csrf(): string {
  if (typeof document === "undefined") return "";
  for (const part of document.cookie.split(";")) {
    const [name, ...rest] = part.trim().split("=");
    if (name === "herald_csrf") return decodeURIComponent(rest.join("="));
  }
  return "";
}

// Members and invites are session calls: their spec declares no
// Herald-Project parameter, so the project scope rides the request
// headers and the CSRF cookie echoes in the typed header parameter.
export function useMembers() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "members"],
    queryFn: () => unwrap(api.GET("/v1/members", { headers: scoped(p) })),
  });
}

export function useInvites() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "invites"],
    queryFn: () => unwrap(api.GET("/v1/invites", { headers: scoped(p) })),
  });
}

export function useCreateInvite() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["CreateInviteRequest"]) =>
      unwrap(api.POST("/v1/invites", { params: { header: { "X-Herald-CSRF": csrf() } }, headers: scoped(p), body })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "invites"] }),
  });
}

export function useUpdateMemberRole() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (arg: { id: string; role: Schemas["Member"]["role"] }) =>
      unwrap(api.PATCH("/v1/members/{userId}", { params: { header: { "X-Herald-CSRF": csrf() }, path: { userId: arg.id } }, headers: scoped(p), body: { role: arg.role } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: [p, "members"] });
      void qc.invalidateQueries({ queryKey: ["me"] });
    },
  });
}

export function useRemoveMember() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) => {
      const res = await api.DELETE("/v1/members/{userId}", { params: { header: { "X-Herald-CSRF": csrf() }, path: { userId: id } }, headers: scoped(p) });
      if (res.error !== undefined || !res.response.ok) {
        // SAFETY: a failed DELETE returns the spec's Error body or no body; both shapes are handled below.
        const e = res.error as Schemas["Error"] | undefined;
        throw new ApiError(res.response.status, e?.error?.code ?? `http_${res.response.status}`, e?.error?.message ?? "The request failed.");
      }
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: [p, "members"] });
      void qc.invalidateQueries({ queryKey: ["me"] });
    },
  });
}

export function useRevokeInvite() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) => {
      const res = await api.DELETE("/v1/invites/{id}", { params: { header: { "X-Herald-CSRF": csrf() }, path: { id } }, headers: scoped(p) });
      if (res.error !== undefined || !res.response.ok) {
        // SAFETY: a failed DELETE returns the spec's Error body or no body; both shapes are handled below.
        const e = res.error as Schemas["Error"] | undefined;
        throw new ApiError(res.response.status, e?.error?.code ?? `http_${res.response.status}`, e?.error?.message ?? "The request failed.");
      }
    },
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "invites"] }),
  });
}

/** The project-wide audit stream (Settings), newest first; `type` is an exact type or a `prefix.*` filter. */
export function useAuditEvents(type: string) {
  const p = useProject();
  return useInfiniteQuery({
    queryKey: [p, "audit-events", type],
    queryFn: ({ pageParam }) =>
      unwrap(
        api.GET("/v1/events", {
          params: { header: scoped(p), query: { limit: 50, cursor: pageParam, type: type || undefined } },
        }),
      ),
    // SAFETY: widens the literal undefined to the cursor type; the first page has no cursor.
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    placeholderData: keepPreviousData,
  });
}

export function useProjects() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "projects"],
    queryFn: () => unwrap(api.GET("/v1/projects")),
  });
}

export function useCreateProject() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["CreateProjectRequest"]) => unwrap(api.POST("/v1/projects", { body })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["me"] });
      void qc.invalidateQueries({ predicate: (q) => q.queryKey[1] === "projects" });
    },
  });
}

export function useRenameProject() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ slug, name }: { slug: string; name: string }) =>
      unwrap(api.PATCH("/v1/projects/{slug}", { params: { path: { slug } }, body: { name } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["me"] });
      void qc.invalidateQueries({ predicate: (q) => q.queryKey[1] === "projects" });
    },
  });
}

export function useDeleteProject() {
  const qc = useQueryClient();
  return useMutation({
    // 204 has no body, so unwrap (which expects data) does not fit here.
    mutationFn: async (slug: string) => {
      const { error, response } = await api.DELETE("/v1/projects/{slug}", { params: { path: { slug } } });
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
