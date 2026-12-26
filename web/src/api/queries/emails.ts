import { keepPreviousData, useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { useProject } from "@/lib/project";

import { api, scoped, unwrap, type Schemas } from "../client";

import { LIVE } from "./shared";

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
/** Palette live search: five newest matches for a free-text term, one page each. */
export function useEmailMatches(q: string, mode?: Schemas["Mode"]) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "emails", "matches", q, mode],
    enabled: q.length >= 2,
    queryFn: () => unwrap(api.GET("/v1/emails", { params: { header: scoped(p), query: { limit: 5, q, mode } } })),
  });
}
