import { describe, expect, it } from "vitest";

import { campaignBody } from "./settings-campaigns";

const cur = {
  legal_name: "Acme", postal_address: "Main 1", privacy_url: "", locale: "en" as const, frequency_cap: 0, frequency_days: 7,
  auto_footer: true, reputation_guard: true, require_checks: false,
};

describe("campaignBody", () => {
  it("sends only what changed", () => {
    expect(campaignBody(cur, { ...cur, require_checks: true, legal_name: "" })).toEqual({ require_checks: true, legal_name: "" });
  });
  it("sends nothing when nothing changed", () => {
    expect(campaignBody(cur, { ...cur })).toBeNull();
  });
});
