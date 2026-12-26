import { keepPreviousData, useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { useProject } from "@/lib/project";

import { api, ApiError, scoped, unwrap, type Schemas } from "../client";

import { LIVE } from "./shared";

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
export function useInboundMatches(q: string) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "inbound", "matches", q],
    enabled: q.length >= 2,
    queryFn: () => unwrap(api.GET("/v1/inbound", { params: { header: scoped(p), query: { limit: 5, q } } })),
  });
}
