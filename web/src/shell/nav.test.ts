// @vitest-environment node
import { describe, expect, it } from "vitest";

import { activeNavKey, detailTitleKey, hubForPath, NAV, navGroups, routeForId } from "./nav";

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
    const channels = groups.find((g) => g.label === "Channels");
    expect(channels?.items.map((i) => i.key)).toEqual(["sms", "push", "voice"]);
  });

  it("keeps the sidebar to the hub entries instead of every sub-page", () => {
    const keys = NAV.flatMap((g) => g.items).map((i) => i.key);
    expect(keys).toContain("emails");
    expect(keys).toContain("contacts");
    expect(keys).toContain("settings");
    expect(keys).not.toContain("inbound");
    expect(keys).not.toContain("sms-conversations");
    expect(keys).not.toContain("push-subscriptions");
    expect(keys).not.toContain("voice-senders");
    expect(keys).not.toContain("costs");
    expect(keys).not.toContain("playground");
  });
});

describe("activeNavKey", () => {
  const groups = navGroups(true);

  it("maps every hub sub-page to its one sidebar entry", () => {
    expect(activeNavKey("emails", groups)).toBe("emails");
    expect(activeNavKey("emails/em_2xK9fQ7mRw4k", groups)).toBe("emails");
    expect(activeNavKey("inbound", groups)).toBe("emails");
    expect(activeNavKey("routes", groups)).toBe("emails");
    expect(activeNavKey("templates", groups)).toBe("emails");
    expect(activeNavKey("sandbox", groups)).toBe("emails");
    expect(activeNavKey("contacts", groups)).toBe("contacts");
    expect(activeNavKey("segments", groups)).toBe("contacts");
    expect(activeNavKey("broadcasts/new", groups)).toBe("contacts");
    expect(activeNavKey("triggers/trg_1", groups)).toBe("contacts");
    expect(activeNavKey("sms", groups)).toBe("sms");
    expect(activeNavKey("sms/conversations", groups)).toBe("sms");
    expect(activeNavKey("sms/sms_2xK9fQ7mRw4k", groups)).toBe("sms");
    expect(activeNavKey("push/subscriptions", groups)).toBe("push");
    expect(activeNavKey("voice/inbound", groups)).toBe("voice");
    expect(activeNavKey("analytics", groups)).toBe("analytics");
    expect(activeNavKey("costs", groups)).toBe("analytics");
    expect(activeNavKey("connect", groups)).toBe("connect");
    expect(activeNavKey("playground", groups)).toBe("connect");
    expect(activeNavKey("settings", groups)).toBe("settings");
    expect(activeNavKey("unknown", groups)).toBeUndefined();
  });
});

describe("hubForPath", () => {
  it("picks the longest tab path inside a hub", () => {
    expect(hubForPath("sms", false)?.tab.key).toBe("sms");
    expect(hubForPath("sms/conversations", false)?.tab.key).toBe("sms-conversations");
    expect(hubForPath("sms/sms_2xK9fQ7mRw4k", false)?.tab.key).toBe("sms");
    expect(hubForPath("emails/em_2xK9fQ7mRw4k", false)?.tab.key).toBe("emails");
    expect(hubForPath("costs", false)).toMatchObject({ hub: { key: "insights" }, tab: { key: "costs" } });
    expect(hubForPath("playground", false)).toMatchObject({ hub: { key: "connect" }, tab: { key: "playground" } });
    expect(hubForPath("settings", false)).toBeNull();
  });

  it("shows the Mail sandbox tab only in Test mode", () => {
    expect(hubForPath("sandbox", false)).toBeNull();
    expect(hubForPath("sandbox", true)).toMatchObject({ hub: { key: "mail" }, tab: { key: "sandbox" } });
  });
});

describe("detailTitleKey", () => {
  it("names every detail page kind instead of showing its raw id", () => {
    expect(detailTitleKey("emails")).toBe("Email");
    expect(detailTitleKey("inbound")).toBe("Inbound message");
    expect(detailTitleKey("broadcasts")).toBe("Broadcast");
    expect(detailTitleKey("sms")).toBe("SMS message");
    expect(detailTitleKey("sms/conversations")).toBe("SMS conversations");
    expect(detailTitleKey("organizations")).toBe("Organization");
    expect(detailTitleKey("provider")).toBeUndefined();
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
