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

/** Example SMS rates in USD per message (SNS CZ list price, checked 2026-12-29). */
export const DEFAULT_SMS_RATES = {
  sns: "0.06609",
  twilio: "0.0079",
  telnyx: "0.004",
  vonage: "0.0068",
  plivo: "0.005",
  http: "0",
  android: "0",
} as const satisfies Record<string, string>;

export function defaultSmsRateFor(kind: string): string {
  return Object.entries(DEFAULT_SMS_RATES).find(([key]) => key === kind)?.[1] ?? "0";
}

/** Cost for a number of SMS messages at a USD-per-message rate. */
export function estimateSmsCost(messages: number, ratePerMessage: number): number {
  if (!Number.isFinite(messages) || !Number.isFinite(ratePerMessage) || messages <= 0 || ratePerMessage <= 0) return 0;
  return messages * ratePerMessage;
}

/** Invico's production rates: Amazon SES mail and Amazon SNS SMS in Czechia. */
export const INVICO_EMAIL_RATE_PER_THOUSAND = 0.1;
export const INVICO_SMS_RATE_PER_MESSAGE = 0.06609;
export const INVICO_MAIL_VOLUMES = [1_000, 10_000, 50_000, 100_000, 1_000_000] as const;
export const INVICO_SMS_VOLUMES = [100, 1_000, 5_000, 10_000] as const;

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
