import { keepPreviousData, useInfiniteQuery, useMutation, useQueryClient } from "@tanstack/react-query";

import { useProject } from "@/lib/project";

import { api, scoped, unwrap, type Schemas } from "../client";

import { LIVE } from "./shared";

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
