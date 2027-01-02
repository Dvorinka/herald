import { describe, expect, it } from "vitest";

import { phoneDigits } from "./routes/sms";

describe("SMS phone digit normalization parity", () => {
  it("matches backend DigitsOnly for formatted phone queries", () => {
    expect(phoneDigits("777 000")).toBe("777000");
    expect(phoneDigits("+420 777-000-123")).toBe("420777000123");
    expect(phoneDigits("+420777000123").includes(phoneDigits("777 000"))).toBe(true);
    expect(phoneDigits("(415) 555-0220").includes(phoneDigits("555 022"))).toBe(true);
  });
});
