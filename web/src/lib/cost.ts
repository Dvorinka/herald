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

/** Per-1,000/per-message rates: trims trailing zeros while keeping sub-cent precision. */
export function formatUsdRate(value: number): string {
  return value.toLocaleString("en-US", { style: "currency", currency: "USD", minimumFractionDigits: 2, maximumFractionDigits: 4 });
}

export const COST_RATES_KEY = "herald.costRates";
export const COST_SMS_RATES_KEY = "herald.costSmsRates";
export const COST_BENCHMARK_KEY = "herald.costBenchmark";

export interface CostRateBook {
  [provider: string]: string;
}

export interface CostPreferences {
  rates: CostRateBook;
  smsRates: CostRateBook;
  benchmark: string;
}

function readRateBook(key: string, defaults: CostRateBook): CostRateBook {
  try {
    const raw = localStorage.getItem(key);
    if (raw) {
      const parsed: unknown = JSON.parse(raw);
      if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
        const entries: [string, string][] = [];
        for (const [k, value] of Object.entries(parsed)) {
          if (typeof value === "string") entries.push([k, value]);
        }
        return Object.fromEntries(entries);
      }
    }
  } catch {
    // storage blocked or invalid: fall back to the example rates
  }
  return { ...defaults };
}

/** Read user-edited cost rates and benchmark from localStorage with safe defaults. */
export function loadCostPreferences(): CostPreferences {
  let benchmark = DEFAULT_BENCHMARK_RATE;
  try {
    benchmark = localStorage.getItem(COST_BENCHMARK_KEY) ?? DEFAULT_BENCHMARK_RATE;
  } catch {
    // storage blocked: keep default benchmark
  }
  return {
    rates: readRateBook(COST_RATES_KEY, DEFAULT_PROVIDER_RATES),
    smsRates: readRateBook(COST_SMS_RATES_KEY, DEFAULT_SMS_RATES),
    benchmark,
  };
}

export interface SpendSummaryInput {
  range: "24h" | "7d" | "30d" | "90d";
  emailGroups: { key: string; sent: number }[];
  smsGroups: { key: string; messages: number }[];
  manualMonthly: number;
  emailRates?: Record<string, string>;
  smsRates?: Record<string, string>;
  benchmarkRate?: string;
}

export interface SpendSummary {
  rangeDays: 1 | 7 | 30 | 90;
  emailMessages: number;
  smsMessages: number;
  totalMessages: number;
  emailCost: number;
  smsCost: number;
  providerCost: number;
  monthlyEmailCost: number;
  monthlySmsCost: number;
  monthlyProviderCost: number;
  manualMonthly: number;
  projectedMonthlyTotal: number;
  avgEmailCostPerThousand: number;
  benchmarkCost: number;
  savingsUsd: number;
  savingsPct: number;
}

/** Compute period and 30-day normalized spend figures from usage groups and editable rates. */
export function computeSpendSummary(input: SpendSummaryInput): SpendSummary {
  const rangeDays = input.range === "24h" ? 1 : input.range === "7d" ? 7 : input.range === "90d" ? 90 : 30;
  const emailRates = input.emailRates;
  const smsRates = input.smsRates;
  let emailMessages = 0;
  let emailCost = 0;
  for (const g of input.emailGroups) {
    const sent = Number.isFinite(g.sent) && g.sent > 0 ? g.sent : 0;
    const rawRate = emailRates?.[g.key] ?? defaultRateFor(g.key);
    const rate = parseRatePerThousand(rawRate);
    emailMessages += sent;
    if (rate !== null) emailCost += estimateCost(sent, rate);
  }
  let smsMessages = 0;
  let smsCost = 0;
  for (const g of input.smsGroups) {
    const messages = Number.isFinite(g.messages) && g.messages > 0 ? g.messages : 0;
    const rawRate = smsRates?.[g.key] ?? defaultSmsRateFor(g.key);
    const rate = parseRatePerThousand(rawRate);
    smsMessages += messages;
    if (rate !== null) smsCost += estimateSmsCost(messages, rate);
  }
  const providerCost = emailCost + smsCost;
  const scale = 30 / rangeDays;
  const monthlyEmailCost = emailCost * scale;
  const monthlySmsCost = smsCost * scale;
  const monthlyProviderCost = providerCost * scale;
  const manualMonthly = Number.isFinite(input.manualMonthly) && input.manualMonthly > 0 ? input.manualMonthly : 0;
  const projectedMonthlyTotal = manualMonthly + monthlyProviderCost;
  const avgEmailCostPerThousand = emailMessages > 0 ? (emailCost / emailMessages) * 1000 : 0;
  const parsedBenchmark = parseRatePerThousand(input.benchmarkRate ?? DEFAULT_BENCHMARK_RATE);
  const benchmarkCost = parsedBenchmark === null ? 0 : estimateCost(emailMessages, parsedBenchmark);
  const savingsUsd = benchmarkCost - emailCost;
  const savingsPct = benchmarkCost > 0 ? (savingsUsd / benchmarkCost) * 100 : 0;
  return {
    rangeDays,
    emailMessages,
    smsMessages,
    totalMessages: emailMessages + smsMessages,
    emailCost,
    smsCost,
    providerCost,
    monthlyEmailCost,
    monthlySmsCost,
    monthlyProviderCost,
    manualMonthly,
    projectedMonthlyTotal,
    avgEmailCostPerThousand,
    benchmarkCost,
    savingsUsd,
    savingsPct,
  };
}
