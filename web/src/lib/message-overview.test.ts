import { describe, expect, it } from "vitest";

import { estimatedEmailCost, inboundAuthChecks } from "./message-overview";

describe("estimatedEmailCost", () => {
  it("uses the saved provider rate for one message", () => {
    expect(estimatedEmailCost("ses", {})).toEqual({ perMessageUsd: 0.0001, ratePerThousandUsd: 0.1 });
    expect(estimatedEmailCost("ses", { ses: "1" })).toEqual({ perMessageUsd: 0.001, ratePerThousandUsd: 1 });
  });

  it("returns null without a provider, with a zero rate or with invalid input", () => {
    expect(estimatedEmailCost(null, {})).toBeNull();
    expect(estimatedEmailCost("smtp", {})).toBeNull();
    expect(estimatedEmailCost("ses", { ses: "0" })).toBeNull();
    expect(estimatedEmailCost("ses", { ses: "not-a-number" })).toBeNull();
  });
});

describe("inboundAuthChecks", () => {
  it("lists SPF, DKIM and DMARC in order", () => {
    expect(inboundAuthChecks({ spf: "pass", dkim: "fail", dmarc: "softfail" })).toEqual([
      { method: "SPF", result: "pass" },
      { method: "DKIM", result: "fail" },
      { method: "DMARC", result: "softfail" },
    ]);
  });

  it("returns no checks when auth is absent", () => {
    expect(inboundAuthChecks(null)).toEqual([]);
  });
});
