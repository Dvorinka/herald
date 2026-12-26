// @vitest-environment node
import { describe, expect, it } from "vitest";

import { smtpFailureReason } from "./email-reason";

describe("smtpFailureReason", () => {
  it("maps SMTP codes and provider text to stable plain-language reasons", () => {
    expect(smtpFailureReason("550 5.1.1 The email account does not exist")).toBe("mailbox_missing");
    expect(smtpFailureReason("554 5.7.1 Message rejected by policy")).toBe("policy");
    expect(smtpFailureReason("MessageRejected: Email address is not verified.")).toBe("policy");
    expect(smtpFailureReason("501 5.5.0 Malformed header")).toBe("format");
    expect(smtpFailureReason("451 4.7.1 Greylisted, try again later")).toBe("temporary");
    expect(smtpFailureReason("dial tcp: connection refused")).toBe("temporary");
    expect(smtpFailureReason("550 5.0.0 Rejected by provider")).toBe("rejected");
    expect(smtpFailureReason("")).toBeNull();
    expect(smtpFailureReason(null)).toBeNull();
    expect(smtpFailureReason("something odd happened")).toBeNull();
  });
});
