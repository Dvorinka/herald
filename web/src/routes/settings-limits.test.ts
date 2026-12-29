import { describe, expect, it } from "vitest";

import { usageLimitsBody } from "./settings-limits";

describe("usageLimitsBody", () => {
  const base = { monthly_message_limit: 0, sms_daily_limit: 0, voice_daily_limit: 0, usage_alert_percent: 0 };

  it("returns null when nothing changed", () => {
    expect(usageLimitsBody(base, { ...base })).toBeNull();
  });

  it("sends only changed limits", () => {
    expect(usageLimitsBody(base, { ...base, monthly_message_limit: 5000, usage_alert_percent: 80 }))
      .toEqual({ monthly_message_limit: 5000, usage_alert_percent: 80 });
    expect(usageLimitsBody({ ...base, sms_daily_limit: 100 }, { ...base, sms_daily_limit: 0 }))
      .toEqual({ sms_daily_limit: 0 });
  });
});
