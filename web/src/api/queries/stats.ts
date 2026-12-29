import { keepPreviousData, useQuery } from "@tanstack/react-query";

import { useProject } from "@/lib/project";

import { api, scoped, unwrap, type Schemas } from "../client";

import { LIVE } from "./shared";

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

export function useCosts(range: Schemas["StatsRange"]) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "costs", range],
    queryFn: () => unwrap(api.GET("/v1/costs", { params: { header: scoped(p), query: { range } } })),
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
