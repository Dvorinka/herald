/** Example provider list rates in USD per 1,000 messages; users can edit every rate. */
export const DEFAULT_PROVIDER_RATES = {
  ses: "0.10",
  sesv2: "0.10",
  smtp: "0",
  direct: "0",
} as const satisfies Record<string, string>;

/** The editable example rate for a provider, defaulting unknown providers to zero. */
export function defaultRateFor(provider: string): string {
  return Object.entries(DEFAULT_PROVIDER_RATES).find(([key]) => key === provider)?.[1] ?? "0";
}

/** Example hosted-API comparison price: $20 for 50,000 messages = $0.40 per 1,000. */
export const DEFAULT_BENCHMARK_RATE = "0.40";

/** Parse a USD-per-1,000 rate; empty is zero, negatives or junk are invalid. */
export function parseRatePerThousand(input: string): number | null {
  const value = input.trim();
  if (value === "") return 0;
  if (!/^\d*(\.\d+)?$/.test(value) || value === ".") return null;
  const rate = Number(value);
  return Number.isFinite(rate) && rate >= 0 ? rate : null;
}

/** Cost for a number of messages at a USD-per-1,000 rate. */
export function estimateCost(messages: number, ratePerThousand: number): number {
  if (!Number.isFinite(messages) || !Number.isFinite(ratePerThousand) || messages <= 0 || ratePerThousand <= 0) return 0;
  return (messages / 1000) * ratePerThousand;
}

/** Share of total messages, clamped to 0..1 for a safe bar width. */
export function providerShare(messages: number, total: number): number {
  if (!Number.isFinite(messages) || !Number.isFinite(total) || messages <= 0 || total <= 0) return 0;
  return Math.min(1, messages / total);
}

export function formatUsd(value: number): string {
  const digits = value > 0 && value < 1 ? 4 : 2;
  return value.toLocaleString("en-US", { style: "currency", currency: "USD", minimumFractionDigits: digits, maximumFractionDigits: digits });
}
