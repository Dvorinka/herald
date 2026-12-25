// @vitest-environment node
import { describe, expect, it } from "vitest";

import { NAV, navGroups, routeForId } from "./nav";

describe("navGroups", () => {
  it("hides the Instance group for single-workspace accounts", () => {
    const groups = navGroups(false);
    expect(groups.some((g) => g.key === "instance")).toBe(false);
    expect(groups.some((g) => g.items.some((i) => i.key === "projects" || i.key === "organizations"))).toBe(false);
    expect(groups.length).toBe(NAV.length - 1);
  });

  it("keeps every group when Instance management is visible", () => {
    const groups = navGroups(true);
    expect(groups).toBe(NAV);
    const instance = groups.find((g) => g.key === "instance");
    expect(instance?.items.map((i) => i.key)).toEqual(["projects", "organizations"]);
    const voice = groups.find((g) => g.label === "Voice");
    expect(voice?.items.map((i) => i.key)).toEqual(["voice", "voice-senders", "voice-inbound"]);
  });
});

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
    expect(routeForId("smsnd_7AndroidPh1")).toBe("sms/senders");
    expect(routeForId("vc_7MockCall1234")).toBe("voice/vc_7MockCall1234");
    expect(routeForId("vcs_7TwilioVoice1")).toBe("voice/senders");
    expect(routeForId("vcin_2DoneMock1234")).toBe("voice/inbound");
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
