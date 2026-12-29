// @vitest-environment node
import { describe, expect, it } from "vitest";

import { addDomain, bulkReprocess, checkDns, dmarcReports, dmarcSummary, reprocess, stats, stores, tlsrptReports } from "./data";

const acme = stores.get("acme-billing");
if (!acme) throw new Error("mock store missing");

describe("mock DNS", () => {
  it("finds a new domain's records one by one, then verifies it", () => {
    const d = addDomain(acme, "mail.example.com");
    expect(d.status).toBe("pending");
    expect(d.records_found).toBe(0);
    acme.dnsClock.set(d.id, Date.now() - 120_000);
    const after = checkDns(acme, d);
    expect(after.records.every((r) => r.state === "found")).toBe(true);
    expect(after.records.some((r) => r.purpose.includes("DKIM"))).toBe(false);
    expect(after.instructions.join(" ")).toContain("Easy DKIM");
    expect(after.domain.status).toBe("verified");
    expect(after.domain.checked_at).not.toBeNull();
  });
});

describe("mock reprocess", () => {
  it("fails again on malformed bytes and routes a route failure", () => {
    const broken = acme.inbound.find((m) => m.error?.code === "parse_failed");
    const unrouted = acme.inbound.find((m) => m.error?.code === "route_failed");
    if (!broken || !unrouted) throw new Error("fixtures missing");
    expect(reprocess(acme, broken).status).toBe("failed");
    expect(reprocess(acme, unrouted)).toMatchObject({ status: "routed", error: null });
  });

  it("bulk-reprocesses the failed filter oldest first and reports the match count", () => {
    const broken = acme.inbound.find((m) => m.error?.code === "parse_failed");
    if (!broken) throw new Error("fixtures missing");
    const out = bulkReprocess(acme, "failed");
    expect(out.matched).toBe(1);
    expect(out.results.map((m) => m.id)).toEqual([broken.id]);
    expect(out.results[0]?.status).toBe("failed");
    expect(bulkReprocess(acme, "duplicate")).toEqual({ matched: 0, results: [] });
  });
});

describe("mock stats grouping", () => {
  it("keeps the received total under group_by alone, like the server", () => {
    const grouped = stats(acme, "30d", undefined, undefined, "domain");
    expect(grouped.groups?.length).toBeGreaterThan(0);
    expect(grouped.received).toBeGreaterThan(0);
    expect(grouped.received).toBeLessThanOrEqual(acme.inbound.length);
    expect(grouped.groups?.reduce((n, g) => n + g.received, 0)).toBeLessThanOrEqual(grouped.received);
    expect(stats(acme, "30d", undefined, "kind=receipt", "tag").received).toBe(0);
  });

  it("groups by provider, template and topic like the server", () => {
    const providers = stats(acme, "30d", undefined, undefined, "provider");
    expect(providers.groups?.map((g) => g.key)).toContain("ses");
    expect(providers.groups?.every((g) => g.received === 0)).toBe(true);
    expect(providers.groups?.reduce((n, g) => n + g.totals.sent, 0)).toBe(providers.totals.sent);

    const templates = stats(acme, "30d", undefined, undefined, "template");
    expect(templates.groups?.length).toBeGreaterThan(0);
    expect(templates.groups?.every((g) => g.received === 0)).toBe(true);

    const topics = stats(acme, "30d", undefined, undefined, "topic");
    expect(topics.groups?.length).toBeGreaterThan(0);
    expect(topics.groups?.every((g) => g.received === 0)).toBe(true);
  });
});

describe("mock dmarc", () => {
  it("summarizes seeded reports per domain with aligned totals and failing sources", () => {
    const sum = dmarcSummary(acme, "30d");
    expect(sum.range).toBe("30d");
    expect(sum.domains.map((d) => d.domain)).toEqual(["acme.test", "mail.acme.test"]);
    const acmeRow = sum.domains[0];
    if (!acmeRow) throw new Error("acme.test summary missing");
    // google (1234 both pass, 12 spf-only, 7 unaligned) + yahoo (860 dkim-only, 3 unaligned)
    expect(acmeRow.reports).toBe(2);
    expect(acmeRow.messages).toBe(2116);
    expect(acmeRow.aligned).toBe(2106);
    expect(acmeRow.top_failing_sources).toEqual([
      { source_ip: "198.51.100.99", header_from: "acme.test", messages: 7 },
      { source_ip: "198.51.100.4", header_from: "acme.test", messages: 3 },
    ]);
    // The 20-day-old report drops out of a 7d window.
    expect(dmarcSummary(acme, "7d").domains.map((d) => d.domain)).toEqual(["acme.test"]);
    expect(dmarcReports(acme, "acme.test").length).toBe(2);
    expect(dmarcReports(acme, "acme.test", Date.now() - 36 * 3_600_000).length).toBeGreaterThanOrEqual(1);
  });
});

describe("mock tlsrpt", () => {
  it("lists seeded reports with failure counts by result type", () => {
    const rows = tlsrptReports(acme, "acme.test");
    expect(rows.length).toBe(2);
    const google = rows.find((r) => r.report_id === "mock-google-tls-1");
    if (!google) throw new Error("google tlsrpt report missing");
    expect(google.failure_count).toBe(3);
    expect(google.failures_by_result_type).toEqual({ "starttls-received": 2, "cert-expired": 1 });
    expect(google.failures[0]?.receiving_mx_port).toBe(25);
    // The 20-day-old report drops out of a 36h-from window, keeps mail.acme.test out.
    expect(tlsrptReports(acme, "mail.acme.test", Date.now() - 36 * 3_600_000).length).toBe(0);
    expect(tlsrptReports(acme, "mail.acme.test").length).toBe(1);
    expect(acme.domains.every((d) => d.mta_sts_mode === "off")).toBe(true);
  });
});

describe("mock alert thresholds", () => {
  it("carries the defaults into stats and keeps per-project edits", () => {
    expect(acme.thresholds).toEqual({ bounce_rate: 0.02, complaint_rate: 0.001, min_sample_size: 50, alert_emails: [], alert_webhook_url: "" });
    // /v1/stats carries only the rates and min sample size, like the server; the delivery
    // targets live on the settings object.
    expect(stats(acme, "24h").thresholds).toEqual({ bounce_rate: 0.02, complaint_rate: 0.001, min_sample_size: 50 });
    const other = stores.get("northwind");
    if (!other) throw new Error("mock store missing");
    acme.thresholds.bounce_rate = 0.05;
    expect(stats(acme, "7d").thresholds.bounce_rate).toBe(0.05);
    expect(other.thresholds.bounce_rate).toBe(0.02);
    acme.thresholds.bounce_rate = 0.02;
  });
});
