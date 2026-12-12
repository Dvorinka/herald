import { describe, expect, it } from "vitest";

import { addDomain, bulkReprocess, checkDns, reprocess, stats, stores } from "./data";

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
});

describe("mock alert thresholds", () => {
  it("carries the defaults into stats and keeps per-project edits", () => {
    expect(acme.thresholds).toEqual({ bounce_rate: 0.02, complaint_rate: 0.001, alert_emails: [], alert_webhook_url: "" });
    // /v1/stats carries only the rates, like the server; the delivery
    // targets live on the settings object.
    expect(stats(acme, "24h").thresholds).toEqual({ bounce_rate: 0.02, complaint_rate: 0.001 });
    const other = stores.get("northwind");
    if (!other) throw new Error("mock store missing");
    acme.thresholds.bounce_rate = 0.05;
    expect(stats(acme, "7d").thresholds.bounce_rate).toBe(0.05);
    expect(other.thresholds.bounce_rate).toBe(0.02);
    acme.thresholds.bounce_rate = 0.02;
  });
});
