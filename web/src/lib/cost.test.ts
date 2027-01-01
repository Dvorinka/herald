// @vitest-environment node
import { describe, expect, it } from "vitest";

import {
  DEFAULT_BENCHMARK_RATE,
  DEFAULT_PROVIDER_RATES,
  DEFAULT_SMS_RATES,
  computeSpendSummary,
  defaultRateFor,
  estimateCost,
  formatUsd,
  formatUsdRate,
  loadCostPreferences,
  parseRatePerThousand,
  providerShare,
} from "./cost";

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

  it("formats per-unit rates without trailing zeros while keeping sub-cent values", () => {
    expect(formatUsdRate(0.1)).toBe("$0.10");
    expect(formatUsdRate(0.0468)).toBe("$0.0468");
    expect(formatUsdRate(0.0009)).toBe("$0.0009");
    expect(formatUsdRate(0)).toBe("$0.00");
    expect(formatUsdRate(12)).toBe("$12.00");
  });

  it("ships editable defaults for providers and the hosted benchmark", () => {
    expect(DEFAULT_PROVIDER_RATES.ses).toBe("0.10");
    expect(DEFAULT_PROVIDER_RATES.smtp).toBe("0");
    expect(DEFAULT_BENCHMARK_RATE).toBe("0.40");
    expect(defaultRateFor("ses")).toBe("0.10");
    expect(defaultRateFor("mailgun")).toBe("0");
  });

  it("computes period, normalized 30-day spend, effective rate, and benchmark savings", () => {
    const s24 = computeSpendSummary({
      range: "24h",
      emailGroups: [{ key: "ses", sent: 1000 }],
      smsGroups: [{ key: "sns", messages: 10 }],
      manualMonthly: 20,
      emailRates: { ses: "0.10" },
      smsRates: { sns: "0.06609" },
      benchmarkRate: "0.40",
    });
    expect(s24.rangeDays).toBe(1);
    expect(s24.emailCost).toBeCloseTo(0.1);
    expect(s24.smsCost).toBeCloseTo(0.6609);
    expect(s24.providerCost).toBeCloseTo(0.7609);
    expect(s24.monthlyProviderCost).toBeCloseTo(0.7609 * 30);
    expect(s24.projectedMonthlyTotal).toBeCloseTo(20 + 0.7609 * 30);
    expect(s24.avgEmailCostPerThousand).toBeCloseTo(0.1);
    expect(s24.benchmarkCost).toBeCloseTo(0.4);
    expect(s24.savingsUsd).toBeCloseTo(0.3);
    expect(s24.savingsPct).toBeCloseTo(75);

    const s7 = computeSpendSummary({
      range: "7d",
      emailGroups: [{ key: "ses", sent: 7000 }],
      smsGroups: [],
      manualMonthly: 0,
      emailRates: { ses: "1.00" },
      benchmarkRate: "0.40",
    });
    expect(s7.rangeDays).toBe(7);
    expect(s7.monthlyEmailCost).toBeCloseTo(7 * (30 / 7));
    expect(s7.savingsUsd).toBeCloseTo(2.8 - 7);
    expect(s7.savingsPct).toBeLessThan(0);

    const s30 = computeSpendSummary({
      range: "30d",
      emailGroups: [],
      smsGroups: [],
      manualMonthly: -5,
    });
    expect(s30.rangeDays).toBe(30);
    expect(s30.totalMessages).toBe(0);
    expect(s30.avgEmailCostPerThousand).toBe(0);
    expect(s30.manualMonthly).toBe(0);
    expect(s30.projectedMonthlyTotal).toBe(0);
    expect(s30.benchmarkCost).toBe(0);
    expect(s30.savingsPct).toBe(0);
  });

  it("falls back cleanly when localStorage is unavailable", () => {
    const prefs = loadCostPreferences();
    expect(prefs.rates.ses).toBe(DEFAULT_PROVIDER_RATES.ses);
    expect(prefs.smsRates.sns).toBe(DEFAULT_SMS_RATES.sns);
    expect(prefs.benchmark).toBe(DEFAULT_BENCHMARK_RATE);
  });
});
