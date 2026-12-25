import { keepPreviousData, useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { useProject } from "@/lib/project";

import { api, scoped, unwrap, type Schemas } from "../client";

import { LIVE } from "./shared";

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
