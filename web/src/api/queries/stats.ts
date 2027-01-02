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

export function useChangelog(enabled = true) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "changelog"],
    enabled,
    staleTime: 300_000,
    queryFn: () => unwrap(api.GET("/v1/instance/changelog", { params: { header: scoped(p) } })),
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

export function useStats(
  range: Schemas["StatsRange"],
  filter: {
    domain?: string | undefined;
    tag?: string | undefined;
    groupBy?: "domain" | "tag" | "provider" | "template" | "topic" | undefined;
    mode?: "live" | "test" | undefined;
  } = {},
  refetchInterval: number | false = LIVE,
) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "stats", range, filter],
    queryFn: () =>
      unwrap(
        api.GET("/v1/stats", {
          params: {
            header: scoped(p),
            query: {
              range,
              mode: filter.mode || undefined,
              domain: filter.domain || undefined,
              tag: filter.tag || undefined,
              group_by: filter.groupBy || undefined,
            },
          },
        }),
      ),
    placeholderData: keepPreviousData,
    refetchInterval,
  });
}

export function useDashboardBootstrap(mode: "live" | "test") {
  const p = useProject();
  return useQuery({
    queryKey: [p, "dashboard-bootstrap", mode],
    queryFn: () =>
      unwrap(api.GET("/v1/dashboard/bootstrap", { params: { header: scoped(p), query: { mode } } })),
    staleTime: 10_000,
    placeholderData: keepPreviousData,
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
      unwrap(api.GET("/v1/dmarc/summary", { params: { header: scoped(p), query: { range: range === "90d" ? "30d" : range, domain: domain || undefined } } })),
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

/** Per-link click stats, optionally filtered by message id or channel. */
export function useTrackingLinks(filter: { messageId?: string; channel?: "email" | "sms" | "push" } = {}) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "tracking-links", filter],
    queryFn: () =>
      unwrap(api.GET("/v1/tracking/links", { params: { header: scoped(p), query: { message_id: filter.messageId || undefined, channel: filter.channel || undefined } } })),
    placeholderData: keepPreviousData,
    refetchInterval: LIVE,
  });
}

/** Imported Postmaster/seed deliverability snapshots. */
export function useDeliverabilityReports(filter: { domain?: string; kind?: "postmaster" | "seed" } = {}) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "deliverability-reports", filter],
    queryFn: () =>
      unwrap(api.GET("/v1/deliverability/reports", { params: { header: scoped(p), query: { domain: filter.domain || undefined, kind: filter.kind || undefined } } })),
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
