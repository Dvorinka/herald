import { keepPreviousData, useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useRef, useState } from "react";

import { useProject } from "@/lib/project";

import { api, ApiError, csrfToken, scoped, unwrap, type Schemas } from "./client";


// Lists poll at 15 s as a fallback; the Emails and Inbound lists also tail
// GET /v1/events/stream (see useLiveArrivals) so new rows surface at once,
// held behind the arrivals bar instead of moving the list.
// The Event log screen tails the same stream instead of polling (see useEventLog).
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
    mutationFn: ({ name, email, password, adminKey, bootstrapToken }: { name: string; email: string; password: string; adminKey?: string; bootstrapToken?: string }) =>
      unwrap(
        api.POST("/v1/auth/bootstrap", {
          body: { name, email, password },
          // The contract carries the upgrade-guard admin key as a Bearer header.
          ...(adminKey ? { headers: { Authorization: `Bearer ${adminKey}` } } : {}),
          ...(bootstrapToken ? { params: { header: { "X-Herald-Bootstrap-Token": bootstrapToken } } } : {}),
        }),
      ),
    onSuccess: (data) => qc.setQueryData(["me"], data),
  });
}

/** Public SSO availability for the login page; no retries, the button simply stays hidden until this answers enabled. */
export function useOIDCConfig() {
  return useQuery({ queryKey: ["oidc-config"], queryFn: () => unwrap(api.GET("/v1/auth/oidc/config")), staleTime: 300_000, retry: false });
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
  const p = useProject();
  return useQuery({
    queryKey: [p, "health"],
    queryFn: () => unwrap(api.GET("/v1/instance/health", { params: { header: scoped(p) } })),
    refetchInterval: 30_000,
  });
}

export function usePosture() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "posture"],
    queryFn: () => unwrap(api.GET("/v1/instance/posture", { params: { header: scoped(p) } })),
    staleTime: 30_000,
  });
}

export function useStats(range: Schemas["StatsRange"], filter: { domain?: string | undefined; tag?: string | undefined; groupBy?: "domain" | "tag" | "provider" | "template" | "topic" | undefined } = {}) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "stats", range, filter],
    queryFn: () =>
      unwrap(api.GET("/v1/stats", { params: { header: scoped(p), query: { range, domain: filter.domain || undefined, tag: filter.tag || undefined, group_by: filter.groupBy || undefined } } })),
    placeholderData: keepPreviousData,
    refetchInterval: LIVE,
  });
}

export function useDmarcSummary(range: Schemas["StatsRange"], domain?: string) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "dmarc-summary", range, domain ?? ""],
    queryFn: () =>
      unwrap(api.GET("/v1/dmarc/summary", { params: { header: scoped(p), query: { range, domain: domain || undefined } } })),
    placeholderData: keepPreviousData,
    refetchInterval: LIVE,
  });
}

/** TLS-RPT reports for one policy domain (the domain detail's receiving-health section). */
export function useTlsrptReports(domain?: string) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "tlsrpt-reports", domain ?? ""],
    queryFn: () =>
      unwrap(api.GET("/v1/tlsrpt/reports", { params: { header: scoped(p), query: { limit: 50, domain: domain || undefined } } })),
    placeholderData: keepPreviousData,
    refetchInterval: LIVE,
  });
}

/** The domain's MTA-STS policy text (text/plain), fetched only when the domain publishes one. */
export function useMtaStsPolicy(domainId: string, enabled: boolean) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "mta-sts-policy", domainId],
    enabled,
    queryFn: () =>
      unwrap(api.GET("/v1/domains/{id}/mta-sts.txt", { params: { header: scoped(p), path: { id: domainId } }, parseAs: "text" })),
  });
}

export function useEmails(filter: {
  status?: Schemas["EmailStatus"] | "in_flight" | undefined;
  q?: string | undefined;
  tag?: string | undefined;
  to?: string | undefined;
  from?: string | undefined;
  domain?: string | undefined;
  provider?: string | undefined;
  apiKeyId?: string | undefined;
  subject?: string | undefined;
  id?: string | undefined;
  after?: string | undefined;
  before?: string | undefined;
  mode?: Schemas["Mode"] | undefined;
}) {
  const p = useProject();
  return useInfiniteQuery({
    queryKey: [p, "emails", filter],
    queryFn: ({ pageParam }) =>
      unwrap(
        api.GET("/v1/emails", {
          params: {
            header: scoped(p),
            query: {
              limit: 50,
              cursor: pageParam,
              status: filter.status,
              q: filter.q || undefined,
              tag: filter.tag || undefined,
              to: filter.to || undefined,
              from: filter.from || undefined,
              domain: filter.domain || undefined,
              provider: filter.provider || undefined,
              api_key_id: filter.apiKeyId || undefined,
              subject: filter.subject || undefined,
              id: filter.id || undefined,
              after: filter.after || undefined,
              before: filter.before || undefined,
              mode: filter.mode,
            },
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
    refetchInterval: (q) => (follow && !["delivered", "bounced", "complained", "failed", "suppressed", "canceled", "test"].includes(q.state.data?.status ?? "") ? 1500 : false),
  });
}

export function useEvents(subjectId: string) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "events", subjectId],
    enabled: subjectId !== "",
    queryFn: () =>
      unwrap(api.GET("/v1/events", { params: { header: scoped(p), query: { subject_id: subjectId, limit: 100 } } })),
  });
}

/** The webhook deliveries one event caused, across endpoints (event inspector). */
export function useEventDeliveries(eventId: string) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "event-deliveries", eventId],
    enabled: eventId !== "",
    queryFn: () =>
      unwrap(
        api.GET("/v1/events/{id}/deliveries", {
          params: { header: scoped(p), path: { id: eventId }, query: { limit: 200 } },
        }),
      ),
    refetchInterval: LIVE,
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

export function useResendEmail() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) =>
      unwrap(
        api.POST("/v1/emails/{id}/resend", {
          params: { header: { ...scoped(p), "Idempotency-Key": crypto.randomUUID() }, path: { id } },
        }),
      ),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "emails"] }),
  });
}

export function useCancelEmail() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) =>
      unwrap(api.POST("/v1/emails/{id}/cancel", { params: { header: scoped(p), path: { id } } })),
    onSuccess: (_data, id) => {
      void qc.invalidateQueries({ queryKey: [p, "email", id] });
      void qc.invalidateQueries({ queryKey: [p, "events", id] });
      void qc.invalidateQueries({ queryKey: [p, "emails"] });
    },
  });
}

/** Clear the sandbox: hard-delete this project's test-mode emails. */
export function useSimulateSandboxEmail() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["SimulateSandboxEmailRequest"]) =>
      unwrap(api.POST("/v1/sandbox/simulate", { params: { header: scoped(p) }, body })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: [p, "emails"] });
      void qc.invalidateQueries({ queryKey: [p, "events"] });
    },
  });
}

export function useClearSandbox() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => unwrap(api.POST("/v1/emails/clear-sandbox", { params: { header: scoped(p) } })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "emails"] }),
  });
}

export function useInboundAddresses() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "inbound-addresses"],
    queryFn: () => unwrap(api.GET("/v1/inbound-addresses", { params: { header: scoped(p) } })),
    refetchInterval: LIVE,
  });
}

export function useCreateInboundAddress() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["CreateInboundAddressRequest"]) =>
      unwrap(api.POST("/v1/inbound-addresses", { params: { header: scoped(p) }, body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "inbound-addresses"] }),
  });
}

export function useDeleteInboundAddress() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) => {
      const res = await api.DELETE("/v1/inbound-addresses/{id}", { params: { header: scoped(p), path: { id } } });
      if (res.error !== undefined || !res.response.ok) {
        // SAFETY: a failed DELETE returns the spec's Error body or no body; both shapes are handled below.
        const e = res.error as Schemas["Error"] | undefined;
        throw new ApiError(res.response.status, e?.error?.code ?? `http_${res.response.status}`, e?.error?.message ?? "The request failed.");
      }
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "inbound-addresses"] }),
  });
}

export function useInboundList(
  filter: {
    status?: Schemas["InboundStatus"] | undefined;
    q?: string | undefined;
    from?: string | undefined;
    to?: string | undefined;
    subject?: string | undefined;
    after?: string | undefined;
    before?: string | undefined;
  } = {},
) {
  const p = useProject();
  return useInfiniteQuery({
    queryKey: [p, "inbound", filter],
    queryFn: ({ pageParam }) =>
      unwrap(
        api.GET("/v1/inbound", {
          params: {
            header: scoped(p),
            query: {
              limit: 50,
              cursor: pageParam,
              status: filter.status,
              q: filter.q || undefined,
              from: filter.from || undefined,
              to: filter.to || undefined,
              subject: filter.subject || undefined,
              after: filter.after || undefined,
              before: filter.before || undefined,
            },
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

/** One attachment part of the stored message, transfer-decoded. */
export function inboundAttachmentQuery(project: string, id: string, part: string) {
  return {
    queryKey: [project, "inbound-attachment", id, part],
    staleTime: Infinity,
    queryFn: async (): Promise<ArrayBuffer> =>
      unwrap(
        api.GET("/v1/inbound/{id}/attachments/{part}", { params: { header: scoped(project), path: { id, part } }, parseAs: "arrayBuffer" }),
      ),
  };
}

/** One stored outbound attachment of an email, by its detail-read index. */
export function emailAttachmentQuery(project: string, id: string, index: number) {
  return {
    queryKey: [project, "email-attachment", id, index],
    staleTime: Infinity,
    queryFn: async (): Promise<ArrayBuffer> =>
      unwrap(
        api.GET("/v1/emails/{id}/attachments/{index}", { params: { header: scoped(project), path: { id, index } }, parseAs: "arrayBuffer" }),
      ),
  };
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

export function useBulkReprocessInbound() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (status: Schemas["InboundStatus"]) =>
      unwrap(api.POST("/v1/inbound/reprocess", { params: { header: scoped(p) }, body: { status, limit: 100 } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "inbound"] }),
  });
}


/** Palette live search: five newest matches for a free-text term, one page each. */
export function useEmailMatches(q: string, mode?: Schemas["Mode"]) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "emails", "matches", q, mode],
    enabled: q.length >= 2,
    queryFn: () => unwrap(api.GET("/v1/emails", { params: { header: scoped(p), query: { limit: 5, q, mode } } })),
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
    mutationFn: (name: string) =>
      unwrap(api.POST("/v1/domains", { params: { header: scoped(p) }, body: { name } })),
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

export function useProviders() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "providers"],
    queryFn: () => unwrap(api.GET("/v1/providers", { params: { header: scoped(p) } })),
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

export function useSuppressions(filter: { type?: Schemas["SuppressionType"] | undefined; q?: string | undefined } = {}) {
  const p = useProject();
  return useInfiniteQuery({
    queryKey: [p, "suppressions", filter.type ?? "", filter.q?.trim() ?? ""],
    // SAFETY: never sends format=csv, so the response is always the JSON list
    // shape; the cast selects that member of the JSON|CSV response union.
    queryFn: ({ pageParam }) =>
      unwrap(
        api.GET("/v1/suppressions", {
          params: {
            header: scoped(p),
            query: { limit: 50, cursor: pageParam, type: filter.type, q: filter.q?.trim() || undefined },
          },
        }),
      ) as Promise<Schemas["SuppressionList"]>,
    // SAFETY: widens the literal undefined to the cursor type; the first page has no cursor.
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    placeholderData: keepPreviousData,
    refetchInterval: LIVE,
  });
}

export function useCreateSuppression() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["CreateSuppressionRequest"]) =>
      unwrap(api.POST("/v1/suppressions", { params: { header: scoped(p) }, body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "suppressions"] }),
  });
}

export function useDeleteSuppression() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) =>
      unwrap(api.DELETE("/v1/suppressions/{id}", { params: { header: scoped(p), path: { id } } })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "suppressions"] }),
  });
}

export function useImportSuppressions() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (entries: Schemas["CreateSuppressionRequest"][]) =>
      unwrap(api.POST("/v1/suppressions/import", { params: { header: scoped(p) }, body: { entries } })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "suppressions"] }),
  });
}

export function useContacts(q: string) {
  const p = useProject();
  return useInfiniteQuery({
    queryKey: [p, "contacts", q],
    queryFn: ({ pageParam }) =>
      unwrap(
        api.GET("/v1/contacts", {
          params: { header: scoped(p), query: { limit: 50, cursor: pageParam, q: q || undefined } },
        }),
      ),
    // SAFETY: widens the literal undefined to the cursor type; the first page has no cursor.
    initialPageParam: undefined as string | undefined,
    // SAFETY: the JSON page shape; the csv shape is only requested by useExportContacts.
    getNextPageParam: (last) => (last as Schemas["ContactList"]).next_cursor ?? undefined,
    placeholderData: keepPreviousData,
    refetchInterval: LIVE,
  });
}

/** One contact's unified timeline: its own events merged with the emails sent to its address, newest first */
export function useContactTimeline(contactId: string) {
  const p = useProject();
  return useInfiniteQuery({
    queryKey: [p, "contact-timeline", contactId],
    enabled: contactId !== "",
    queryFn: ({ pageParam }) =>
      unwrap(
        api.GET("/v1/contacts/{id}/timeline", {
          params: { header: scoped(p), path: { id: contactId }, query: { limit: 50, cursor: pageParam } },
        }),
      ),
    // SAFETY: widens the literal undefined to the cursor type; the first page has no cursor.
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    placeholderData: keepPreviousData,
  });
}

export function useCreateContact() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["CreateContactRequest"]) =>
      unwrap(api.POST("/v1/contacts", { params: { header: scoped(p) }, body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "contacts"] }),
  });
}

export function useUpdateContact() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (arg: { id: string; body: Schemas["UpdateContactRequest"] }) =>
      unwrap(api.PATCH("/v1/contacts/{id}", { params: { header: scoped(p), path: { id: arg.id } }, body: arg.body })),
    onSuccess: (_data, arg) => {
      void qc.invalidateQueries({ queryKey: [p, "contacts"] });
      void qc.invalidateQueries({ queryKey: [p, "events", arg.id] });
    },
  });
}

export function useDeleteContact() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) =>
      unwrap(api.DELETE("/v1/contacts/{id}", { params: { header: scoped(p), path: { id } } })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "contacts"] }),
  });
}

/** Import by posting the CSV text itself; the server counts created, existing and invalid rows. */
export function useImportContactsCsv() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (csv: string) =>
      unwrap(
        api.POST("/v1/contacts/import", {
          params: { header: scoped(p) },
          body: csv,
          headers: { "Content-Type": "text/csv" },
          // The default serializer JSON-stringifies every body; the CSV text goes as-is.
          bodySerializer: (body) => body,
        }),
      ),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "contacts"] }),
  });
}

/** Every contact matching `q` as CSV text, for the Export download. */
export function useExportContacts() {
  const p = useProject();
  return useMutation({
    mutationFn: (q: string) =>
      unwrap(
        api.GET("/v1/contacts", {
          params: { header: scoped(p), query: { format: "csv", q: q || undefined } },
          parseAs: "text",
        }),
      ),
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

export type EventStreamState = "connecting" | "live" | "reconnecting" | "off";

/** Subscribe to GET /v1/events/stream: fetch (not EventSource, which cannot send the Herald-Project header) reads SSE frames, each valid frame goes to `onEvent`, and a dropped stream reconnects with `after` set to the last frame id. The callback is read through a ref, so callers need not memoize it. */
export function useEventStream(type: string, subjectId: string, enabled: boolean, onEvent: (ev: Schemas["Event"]) => void): EventStreamState {
  const p = useProject();
  const [streamState, setStreamState] = useState<EventStreamState>("off");
  const onEventRef = useRef(onEvent);
  useEffect(() => {
    onEventRef.current = onEvent;
  }, [onEvent]);
  useEffect(() => {
    if (!enabled) return;
    let cancelled = false;
    let current: AbortController | null = null;
    let lastId = "";
    let attempt = 0;
    const run = async () => {
      for (;;) {
        if (cancelled) return;
        const ctrl = new AbortController();
        current = ctrl;
        try {
          setStreamState(attempt === 0 ? "connecting" : "reconnecting");
          const qs = new URLSearchParams({
            ...(type ? { type } : {}),
            ...(subjectId ? { subject_id: subjectId } : {}),
            ...(lastId ? { after: lastId } : {}),
          });
          const res = await fetch(`/v1/events/stream?${qs.toString()}`, { headers: scoped(p), credentials: "include", signal: ctrl.signal });
          if (!res.ok || !res.body) throw new Error(`event stream: ${res.status}`);
          attempt = 0;
          setStreamState("live");
          const reader = res.body.getReader();
          const decoder = new TextDecoder();
          let buf = "";
          for (;;) {
            const { done, value } = await reader.read();
            if (done) break;
            buf += decoder.decode(value, { stream: true });
            let cut = buf.indexOf("\n\n");
            while (cut >= 0) {
              const frame = buf.slice(0, cut);
              buf = buf.slice(cut + 2);
              for (const line of frame.split("\n")) {
                if (!line.startsWith("data:")) continue;
                try {
                  // SAFETY: the stream contract puts the event row JSON on the data line; the id is checked to be a string before the row is trusted as a resume cursor.
                  const ev = JSON.parse(line.slice(5).trim()) as Schemas["Event"];
                  if (typeof ev.id === "string") {
                    lastId = ev.id;
                    onEventRef.current(ev);
                  }
                } catch {
                  // A malformed frame must not kill the tail.
                  continue;
                }
              }
              cut = buf.indexOf("\n\n");
            }
          }
          throw new Error("event stream ended");
        } catch {
          if (cancelled) return;
          setStreamState("reconnecting");
          const wait = Math.min(1000 * 2 ** attempt, 15_000);
          attempt += 1;
          await new Promise((r) => setTimeout(r, wait));
        }
      }
    };
    void run();
    return () => {
      cancelled = true;
      current?.abort();
    };
  }, [p, type, subjectId, enabled]);
  return enabled ? streamState : "off";
}

/** The Event log screen: the same event list, optionally one subject (oldest first). While `live` is on it tails the stream instead of polling: each frame invalidates the list so the server applies the same filters. */
export function useEventLog(type: string, subjectId: string, live: boolean) {
  const p = useProject();
  const qc = useQueryClient();
  const streamState = useEventStream(
    type,
    subjectId,
    live,
    useCallback(
      () => {
        void qc.invalidateQueries({ queryKey: [p, "event-log", type, subjectId] });
      },
      [p, qc, type, subjectId],
    ),
  );
  const query = useInfiniteQuery({
    queryKey: [p, "event-log", type, subjectId],
    queryFn: ({ pageParam }) =>
      unwrap(
        api.GET("/v1/events", {
          params: { header: scoped(p), query: { limit: 50, cursor: pageParam, type: type || undefined, subject_id: subjectId || undefined } },
        }),
      ),
    // SAFETY: widens the literal undefined to the cursor type; the first page has no cursor.
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    placeholderData: keepPreviousData,
  });
  return { query, streamState };
}

/** Live arrivals for a list screen: tails the stream for the list's event
 *  family and invalidates its queries per frame. The list's own arrivals
 *  logic holds the new rows behind its bar, and its 15 s poll stays as the
 *  fallback while the stream reconnects (ui.md section 2.10). */
export function useLiveArrivals(kind: "emails" | "inbound"): EventStreamState {
  const p = useProject();
  const qc = useQueryClient();
  const type = kind === "emails" ? "email.*" : "inbound.*";
  return useEventStream(
    type,
    "",
    true,
    useCallback(
      () => {
        void qc.invalidateQueries({ queryKey: [p, kind] });
      },
      [p, qc, kind],
    ),
  );
}

/** Live detail timeline (ui.md section 2.10): tails the stream for one
 *  subject — the server filters by subject_id, the callback rechecks — and
 *  invalidates that subject's detail and timeline queries per frame, so the
 *  journey, notice and timeline move while the page stays open. */
export function useLiveDetail(subjectId: string, kind: "email" | "inbound"): EventStreamState {
  const p = useProject();
  const qc = useQueryClient();
  return useEventStream(
    "",
    subjectId,
    subjectId !== "",
    useCallback(
      (ev: Schemas["Event"]) => {
        if (ev.subject_id !== subjectId) return;
        void qc.invalidateQueries({ queryKey: [p, kind === "email" ? "email" : "inbound-item", subjectId] });
        void qc.invalidateQueries({ queryKey: [p, "events", subjectId] });
      },
      [p, qc, kind, subjectId],
    ),
  );
}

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

/** One delivery by id, for deep links (`?d=`) that fall outside the loaded list. No retry: an unknown id is a dead link, not a transient failure. */
export function useWebhookDelivery(id: string, enabled: boolean) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "delivery", id],
    enabled: enabled && id !== "",
    retry: false,
    queryFn: () =>
      unwrap(api.GET("/v1/webhook-deliveries/{id}", { params: { header: scoped(p), path: { id } } })),
    refetchInterval: LIVE,
  });
}

/** One event by id, for deep links (`?sel=`) that fall outside the loaded pages. No retry: an unknown id is a dead link, not a transient failure. */
export function useEvent(id: string, enabled: boolean) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "event", id],
    enabled: enabled && id !== "",
    retry: false,
    queryFn: () =>
      unwrap(api.GET("/v1/events/{id}", { params: { header: scoped(p), path: { id } } })),
    refetchInterval: LIVE,
  });
}

/** Bulk replay by filter ({after, before, status}); `dry_run` previews the match count only. */
export function useBulkReplayDeliveries() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (v: { id: string; body: Schemas["BulkWebhookReplayRequest"] }) =>
      unwrap(api.POST("/v1/webhook-endpoints/{id}/replay", { params: { header: scoped(p), path: { id: v.id } }, body: v.body })),
    onSuccess: (_r, v) => {
      if (v.body.dry_run) return;
      void qc.invalidateQueries({ queryKey: [p, "deliveries", v.id] });
      void qc.invalidateQueries({ queryKey: [p, "webhooks"] });
    },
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
      void qc.invalidateQueries({ queryKey: [p, "delivery", d.id] });
      void qc.invalidateQueries({ queryKey: [p, "webhooks"] });
    },
  });
}

// --- Audience (v0.3): topics, segments, broadcasts, triggers ---

export function useTopics() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "topics"],
    queryFn: () => unwrap(api.GET("/v1/topics", { params: { header: scoped(p) } })),
    refetchInterval: LIVE,
  });
}

export function useCreateTopic() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (name: string) => unwrap(api.POST("/v1/topics", { params: { header: scoped(p) }, body: { name } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "topics"] }),
  });
}

export function useUpdateTopic() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (arg: { id: string; name: string }) =>
      unwrap(api.PATCH("/v1/topics/{id}", { params: { header: scoped(p), path: { id: arg.id } }, body: { name: arg.name } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "topics"] }),
  });
}

export function useDeleteTopic() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE("/v1/topics/{id}", { params: { header: scoped(p), path: { id } } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "topics"] }),
  });
}

export function useSegments() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "segments"],
    queryFn: () => unwrap(api.GET("/v1/segments", { params: { header: scoped(p) } })),
    refetchInterval: LIVE,
  });
}

export function useSegment(id: string | undefined) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "segment", id],
    enabled: id !== undefined,
    queryFn: () => unwrap(api.GET("/v1/segments/{id}", { params: { header: scoped(p), path: { id: id ?? "" } } })),
    refetchInterval: LIVE,
  });
}

export function useCreateSegment() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["CreateSegmentRequest"]) =>
      unwrap(api.POST("/v1/segments", { params: { header: scoped(p) }, body })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "segments"] }),
  });
}

export function useUpdateSegment() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (arg: { id: string; body: Schemas["UpdateSegmentRequest"] }) =>
      unwrap(api.PATCH("/v1/segments/{id}", { params: { header: scoped(p), path: { id: arg.id } }, body: arg.body })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "segments"] }),
  });
}

export function useDeleteSegment() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE("/v1/segments/{id}", { params: { header: scoped(p), path: { id } } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "segments"] }),
  });
}

export function useSegmentPreview(definition: Schemas["SegmentDefinition"], enabled: boolean) {
  const p = useProject();
  const key = JSON.stringify(definition);
  return useQuery({
    queryKey: [p, "segment-preview", key],
    enabled,
    // SAFETY: key is the JSON form of the definition built by the caller.
    queryFn: () => unwrap(api.POST("/v1/segments/preview", { params: { header: scoped(p) }, body: { definition: JSON.parse(key) as Schemas["SegmentDefinition"], limit: 50 } })),
    placeholderData: keepPreviousData,
  });
}

export function useSegmentContacts(id: string | undefined) {
  const p = useProject();
  return useInfiniteQuery({
    queryKey: [p, "segment", id, "contacts"],
    enabled: id !== undefined,
    queryFn: ({ pageParam }) =>
      unwrap(
        api.GET("/v1/segments/{id}/contacts", {
          params: { header: scoped(p), path: { id: id ?? "" }, query: { limit: 50, cursor: pageParam } },
        }),
      ),
    // SAFETY: widens the literal undefined to the cursor type; the first page has no cursor.
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
  });
}

export function useBroadcasts() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "broadcasts"],
    queryFn: () => unwrap(api.GET("/v1/broadcasts", { params: { header: scoped(p) } })),
    refetchInterval: LIVE,
  });
}

export function useBroadcast(id: string | undefined) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "broadcast", id],
    enabled: id !== undefined,
    queryFn: () => unwrap(api.GET("/v1/broadcasts/{id}", { params: { header: scoped(p), path: { id: id ?? "" } } })),
    refetchInterval: LIVE,
  });
}

export function useCreateBroadcast() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["CreateBroadcastRequest"]) =>
      unwrap(api.POST("/v1/broadcasts", { params: { header: scoped(p) }, body })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "broadcasts"] }),
  });
}

export function useBroadcastAction() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (arg: { id: string; action: "start" | "pause" | "resume" | "cancel" }): Promise<Schemas["Broadcast"]> => {
      const path = { header: scoped(p), path: { id: arg.id } };
      switch (arg.action) {
        case "start":
          return unwrap(api.POST("/v1/broadcasts/{id}/start", { params: path }));
        case "pause":
          return unwrap(api.POST("/v1/broadcasts/{id}/pause", { params: path }));
        case "resume":
          return unwrap(api.POST("/v1/broadcasts/{id}/resume", { params: path }));
        case "cancel":
          return unwrap(api.POST("/v1/broadcasts/{id}/cancel", { params: path }));
      }
    },
    onSuccess: (_d, arg) => {
      void qc.invalidateQueries({ queryKey: [p, "broadcasts"] });
      void qc.invalidateQueries({ queryKey: [p, "broadcast", arg.id] });
    },
  });
}

export function useTriggers() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "triggers"],
    queryFn: () => unwrap(api.GET("/v1/triggers", { params: { header: scoped(p) } })),
    refetchInterval: LIVE,
  });
}

export function useTrigger(id: string | undefined) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "trigger", id],
    enabled: id !== undefined,
    queryFn: () => unwrap(api.GET("/v1/triggers/{id}", { params: { header: scoped(p), path: { id: id ?? "" } } })),
  });
}

export function useTriggerFirings(id: string | undefined) {
  const p = useProject();
  return useInfiniteQuery({
    queryKey: [p, "trigger", id, "firings"],
    enabled: id !== undefined,
    queryFn: ({ pageParam }) =>
      unwrap(
        api.GET("/v1/triggers/{id}/firings", {
          params: { header: scoped(p), path: { id: id ?? "" }, query: { limit: 50, cursor: pageParam } },
        }),
      ),
    // SAFETY: widens the literal undefined to the cursor type; the first page has no cursor.
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    refetchInterval: LIVE,
  });
}

export function useCreateTrigger() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["CreateTriggerRequest"]) =>
      unwrap(api.POST("/v1/triggers", { params: { header: scoped(p) }, body })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "triggers"] }),
  });
}

export function useUpdateTrigger() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (arg: { id: string; body: Schemas["UpdateTriggerRequest"] }) =>
      unwrap(api.PATCH("/v1/triggers/{id}", { params: { header: scoped(p), path: { id: arg.id } }, body: arg.body })),
    onSuccess: (_d, arg) => {
      void qc.invalidateQueries({ queryKey: [p, "triggers"] });
      void qc.invalidateQueries({ queryKey: [p, "trigger", arg.id] });
      void qc.invalidateQueries({ queryKey: [p, "trigger", arg.id, "firings"] });
    },
  });
}

export function useDeleteTrigger() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE("/v1/triggers/{id}", { params: { header: scoped(p), path: { id } } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "triggers"] }),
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
// Members and invites are session calls: the project scope rides the typed
// Herald-Project parameter and the CSRF cookie echoes beside it.
export function useMembers() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "members"],
    queryFn: () => unwrap(api.GET("/v1/members", { params: { header: scoped(p) } })),
  });
}

export function useInvites() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "invites"],
    queryFn: () => unwrap(api.GET("/v1/invites", { params: { header: scoped(p) } })),
  });
}

export function useCreateInvite() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["CreateInviteRequest"]) =>
      unwrap(api.POST("/v1/invites", { params: { header: { ...scoped(p), "X-Herald-CSRF": csrf() } }, body })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "invites"] }),
  });
}

export function useUpdateMemberRole() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (arg: { id: string; role: Schemas["Member"]["role"] }) =>
      unwrap(api.PATCH("/v1/members/{userId}", { params: { header: { ...scoped(p), "X-Herald-CSRF": csrf() }, path: { userId: arg.id } }, body: { role: arg.role } })),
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
      const res = await api.DELETE("/v1/members/{userId}", { params: { header: { ...scoped(p), "X-Herald-CSRF": csrf() }, path: { userId: id } } });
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
      const res = await api.DELETE("/v1/invites/{id}", { params: { header: { ...scoped(p), "X-Herald-CSRF": csrf() }, path: { id } } });
      if (res.error !== undefined || !res.response.ok) {
        // SAFETY: a failed DELETE returns the spec's Error body or no body; both shapes are handled below.
        const e = res.error as Schemas["Error"] | undefined;
        throw new ApiError(res.response.status, e?.error?.code ?? `http_${res.response.status}`, e?.error?.message ?? "The request failed.");
      }
    },
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "invites"] }),
  });
}

/**
 * Accepting an invite needs no project scope: the token is the credential,
 * and the project is the invite's. A signed-in caller still echoes the
 * CSRF cookie; without a session the header is empty and the server
 * ignores it. The spec declares no CSRF parameter on this op, so the
 * header rides the request init like Herald-Project does above.
 */
export function useAcceptInvite() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["AcceptInviteRequest"]) =>
      unwrap(api.POST("/v1/invites/accept", { headers: { "X-Herald-CSRF": csrf() }, body })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["me"] }),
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

export function useVerifications(filter: {
  status?: Schemas["VerificationStatus"] | undefined;
  channel?: Schemas["VerificationChannel"] | undefined;
  to?: string | undefined;
} = {}) {
  const p = useProject();
  return useInfiniteQuery({
    queryKey: [p, "verifications", filter.status ?? "", filter.channel ?? "", filter.to ?? ""],
    queryFn: ({ pageParam }) =>
      unwrap(
        api.GET("/v1/verifications", {
          params: {
            header: scoped(p),
            query: {
              limit: 50,
              cursor: pageParam,
              status: filter.status,
              channel: filter.channel,
              to: filter.to || undefined,
            },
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

export function useCreateVerification() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["CreateVerificationRequest"]) =>
      unwrap(api.POST("/v1/verifications", { params: { header: scoped(p) }, body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "verifications"] }),
  });
}

export function useCheckVerification() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (arg: { id: string; code: string }) =>
      unwrap(api.POST("/v1/verifications/{id}/check", { params: { header: scoped(p), path: { id: arg.id } }, body: { code: arg.code } })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "verifications"] }),
  });
}

export function useCancelVerification() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) =>
      unwrap(api.POST("/v1/verifications/{id}/cancel", { params: { header: scoped(p), path: { id } } })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "verifications"] }),
  });
}

// Programmable Voice (v1.7): sender CRUD, calls, cancellation, recordings and inbound logs.
export * from "./queries/voice";
