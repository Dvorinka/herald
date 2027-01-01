import { defaultRateFor, parseRatePerThousand } from "./cost";

export interface EmailCostEstimate {
  perMessageUsd: number;
  ratePerThousandUsd: number;
}

/** One message's estimated provider cost from the Costs screen's editable rate. */
export function estimatedEmailCost(provider: string | null | undefined, rates: Record<string, string>): EmailCostEstimate | null {
  if (!provider) return null;
  const rate = parseRatePerThousand(rates[provider] ?? defaultRateFor(provider));
  if (rate === null || rate <= 0) return null;
  return { perMessageUsd: rate / 1000, ratePerThousandUsd: rate };
}

export interface InboundAuthCheck {
  method: "SPF" | "DKIM" | "DMARC";
  result: string;
}

/** SPF/DKIM/DMARC checks in the order the inbox overview lists them. */
export function inboundAuthChecks(auth: { spf: string; dkim: string; dmarc: string } | null | undefined): InboundAuthCheck[] {
  if (!auth) return [];
  return [
    { method: "SPF", result: auth.spf },
    { method: "DKIM", result: auth.dkim },
    { method: "DMARC", result: auth.dmarc },
  ];
}
