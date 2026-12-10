import { describe, expect, it } from "vitest";

import { addDomain, checkDns, reprocess, stores } from "./data";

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
});
