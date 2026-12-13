import { describe, expect, it } from "vitest";

import { routeForId } from "./nav";

describe("routeForId", () => {
  it("opens every real id prefix on its screen or inspector", () => {
    expect(routeForId("em_2xK9fQ7mRw4k")).toBe("emails/em_2xK9fQ7mRw4k");
    expect(routeForId("in_5Tg8wQ2nHk3c")).toBe("inbound/in_5Tg8wQ2nHk3c");
    expect(routeForId("inr_SeedRoute1A")).toBe("routes");
    expect(routeForId("we_3Kp8wQ2nHk3c")).toBe("webhooks/we_3Kp8wQ2nHk3c");
    expect(routeForId("dom_3Kp8wQ2nHk3c")).toBe("domains/dom_3Kp8wQ2nHk3c");
    expect(routeForId("pv_3SmtpRelay9Qw")).toBe("providers/pv_3SmtpRelay9Qw");
    expect(routeForId("tp_3Kp8wQ2nHk3c")).toBe("templates/tp_3Kp8wQ2nHk3c");
    expect(routeForId("ev_3Kp8wQ2nHk3c")).toBe("events?sel=ev_3Kp8wQ2nHk3c");
    expect(routeForId("wd_3Kp8wQ2nHk3c")).toBe("webhooks?d=wd_3Kp8wQ2nHk3c");
    expect(routeForId("org_SeedAcmeOrg1")).toBe("organizations/org_SeedAcmeOrg1");
    expect(routeForId("sms_2xK9fQ7mRw4k")).toBe("sms/sms_2xK9fQ7mRw4k");
    expect(routeForId("smss_7AndroidPh1")).toBe("sms/senders");
  });

  it("rejects ui.md's old prefix spellings, short ids and free text", () => {
    expect(routeForId("evt_3Kp8wQ2nHk3c")).toBeNull();
    expect(routeForId("msg_3Kp8wQ2nHk3c")).toBeNull();
    expect(routeForId("whk_3Kp8wQ2nHk3c")).toBeNull();
    expect(routeForId("em_1")).toBeNull();
    expect(routeForId("jordan.lee@example.com")).toBeNull();
    expect(routeForId("")).toBeNull();
  });
});
