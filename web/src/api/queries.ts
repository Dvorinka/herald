import { keepPreviousData, useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { useProject } from "@/lib/project";

import { api, ApiError, csrfToken, scoped, unwrap, type Schemas } from "./client";

// Lists refresh on their own; there is no SSE stream yet (ui.md section 7).
// ponytail: polling at 15 s, upgrade to GET /v1/events/stream when it exists.
const LIVE = 15_000;

export function useMe() {
  // No retries: a 401 here gates the whole app to login/bootstrap, and the
  // router must learn that now, not after the retry backoff.
  return useQuery({ queryKey: ["me"], queryFn: () => unwrap(api.GET("/v1/me")), staleTime: 60_000, retry: false });
}

export function useLogin() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["LoginRequest"]) => unwrap(api.POST("/v1/auth/login", { body })),
    onSuccess: (data) => qc.setQueryData(["me"], data),
  });
}

export function useBootstrap() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ name, email, password, adminKey }: { name: string; email: string; password: string; adminKey?: string }) =>
      unwrap(
        api.POST("/v1/auth/bootstrap", {
          body: { name, email, password },
          // The contract carries the upgrade-guard admin key as a Bearer header.
          ...(adminKey ? { headers: { Authorization: `Bearer ${adminKey}` } } : {}),
        }),
      ),
    onSuccess: (data) => qc.setQueryData(["me"], data),
  });
}

export function useLogout() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async () => {
      const { error, response } = await api.POST("/v1/auth/logout", {
        params: { header: { "X-Herald-CSRF": csrfToken() ?? "" } },
      });
      if (!response.ok) {
        const e = isAuthError(error);
        throw new ApiError(response.status, e?.code ?? `http_${response.status}`, e?.message ?? "Sign out failed. Try again.");
      }
      qc.removeQueries({ queryKey: ["me"] });
    },
  });
}

export function useTotpEnroll() {
  return useMutation({
    mutationFn: () => unwrap(api.POST("/v1/me/totp", { params: { header: { "X-Herald-CSRF": csrfToken() ?? "" } } })),
  });
}

export function useTotpConfirm() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (code: string) =>
      unwrap(api.POST("/v1/me/totp/confirm", { params: { header: { "X-Herald-CSRF": csrfToken() ?? "" } }, body: { code } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["me"] }),
  });
}

export function useTotpRecoveryCodes() {
  return useMutation({
    mutationFn: (code: string) =>
      unwrap(api.POST("/v1/me/totp/recovery-codes", { params: { header: { "X-Herald-CSRF": csrfToken() ?? "" } }, body: { code } })),
  });
}

export function useTotpDisable() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (code: string) => {
      const { error, response } = await api.DELETE("/v1/me/totp", {
        params: { header: { "X-Herald-CSRF": csrfToken() ?? "" } },
        body: { code },
      });
      if (!response.ok) {
        const e = isAuthError(error);
        throw new ApiError(response.status, e?.code ?? `http_${response.status}`, e?.message ?? "Could not turn off authenticator sign-in.");
      }
      await qc.invalidateQueries({ queryKey: ["me"] });
    },
  });
}

export function useMySessions() {
  return useQuery({
    queryKey: ["me-sessions"],
    queryFn: () => unwrap(api.GET("/v1/me/sessions")),
    staleTime: 60_000,
    retry: false,
  });
}

export function useRevokeSession() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (sessionId: string) => {
      const { error, response } = await api.DELETE("/v1/me/sessions/{sessionId}", {
        params: { path: { sessionId }, header: { "X-Herald-CSRF": csrfToken() ?? "" } },
      });
      if (!response.ok) {
        const e = isAuthError(error);
        throw new ApiError(response.status, e?.code ?? `http_${response.status}`, e?.message ?? "Could not revoke that session.");
      }
      await qc.invalidateQueries({ queryKey: ["me-sessions"] });
    },
  });
}

export function useRevokeOtherSessions() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => unwrap(api.POST("/v1/me/sessions/revoke-others", { params: { header: { "X-Herald-CSRF": csrfToken() ?? "" } } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["me-sessions"] }),
  });
}

export function useChangePassword() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (body: Schemas["PasswordChangeRequest"]) => {
      const { error, response } = await api.PUT("/v1/me/password", {
        params: { header: { "X-Herald-CSRF": csrfToken() ?? "" } },
        body,
      });
      if (!response.ok) {
        const e = isAuthError(error);
        throw new ApiError(response.status, e?.code ?? `http_${response.status}`, e?.message ?? "Could not change your password.");
      }
      await qc.invalidateQueries({ queryKey: ["me-sessions"] });
    },
  });
}

function isAuthError(v: unknown): { code: string; message: string } | undefined {
  if (typeof v !== "object" || v === null || !("error" in v)) return undefined;
  const e = v.error;
  if (typeof e !== "object" || e === null || !("code" in e) || !("message" in e)) return undefined;
  return typeof e.code === "string" && typeof e.message === "string" ? { code: e.code, message: e.message } : undefined;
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

export function useInboundList(status?: Schemas["InboundStatus"]) {
  const p = useProject();
  return useInfiniteQuery({
    queryKey: [p, "inbound", status ?? "all"],
    queryFn: ({ pageParam }) =>
      unwrap(
        api.GET("/v1/inbound", { params: { header: scoped(p), query: { limit: 50, cursor: pageParam, status } } }),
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
