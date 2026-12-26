// @vitest-environment node
import { describe, expect, it } from "vitest";

import { DEFAULT_BENCHMARK_RATE, DEFAULT_PROVIDER_RATES, defaultRateFor, estimateCost, formatUsd, parseRatePerThousand, providerShare } from "./cost";

describe("cost helpers", () => {
  it("parses USD-per-1,000 rates, treating empty as zero and rejecting junk", () => {
    expect(parseRatePerThousand("")).toBe(0);
    expect(parseRatePerThousand("  ")).toBe(0);
    expect(parseRatePerThousand("0")).toBe(0);
    expect(parseRatePerThousand("0.10")).toBeCloseTo(0.1);
    expect(parseRatePerThousand(".25")).toBeCloseTo(0.25);
    expect(parseRatePerThousand("12")).toBe(12);
    expect(parseRatePerThousand("-1")).toBeNull();
    expect(parseRatePerThousand("abc")).toBeNull();
    expect(parseRatePerThousand("1e3")).toBeNull();
    expect(parseRatePerThousand(".")).toBeNull();
  });

  it("estimates provider cost per thousand and guards non-positive inputs", () => {
    expect(estimateCost(1000, 0.1)).toBeCloseTo(0.1);
    expect(estimateCost(2500, 0.4)).toBeCloseTo(1);
    expect(estimateCost(0, 0.4)).toBe(0);
    expect(estimateCost(-10, 0.4)).toBe(0);
    expect(estimateCost(1000, 0)).toBe(0);
    expect(estimateCost(Number.NaN, 0.4)).toBe(0);
  });

  it("computes a clamped provider share of total messages", () => {
    expect(providerShare(250, 1000)).toBeCloseTo(0.25);
    expect(providerShare(1500, 1000)).toBe(1);
    expect(providerShare(10, 0)).toBe(0);
    expect(providerShare(-5, 100)).toBe(0);
  });

  it("formats USD with extra precision for sub-dollar amounts", () => {
    expect(formatUsd(0)).toBe("$0.00");
    expect(formatUsd(12.5)).toBe("$12.50");
    expect(formatUsd(0.1234)).toBe("$0.1234");
    expect(formatUsd(1)).toBe("$1.00");
  });

  it("ships editable defaults for providers and the hosted benchmark", () => {
    expect(DEFAULT_PROVIDER_RATES.ses).toBe("0.10");
    expect(DEFAULT_PROVIDER_RATES.smtp).toBe("0");
    expect(DEFAULT_BENCHMARK_RATE).toBe("0.40");
    expect(defaultRateFor("ses")).toBe("0.10");
    expect(defaultRateFor("mailgun")).toBe("0");
  });
});
