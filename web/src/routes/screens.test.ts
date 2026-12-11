import { describe, expect, it } from "vitest";

import { stores } from "../../mock/data";

import { verifyCopy } from "./domains";
import { emailJourney } from "./email";
import { inboundJourney } from "./inbound-message";
import {
  createInboundSourceBody,
  createProviderBody,
  emptyInboundSourceForm,
  emptyProviderForm,
  inboundSummary,
  routingSummary,
  updateInboundSourceBody,
  updateProviderBody,
} from "./providers";
import { fuseDays, slots } from "./webhooks";

const acme = stores.get("acme-billing");
if (!acme) throw new Error("mock store missing");

describe("emailJourney", () => {
  it("ends a hard bounce on a red terminal step with the SMTP code", () => {
    const e = acme.emails.find((x) => x.id === "em_2xK9fQ7mRw4k");
    if (!e) throw new Error("pinned email missing");
    const steps = emailJourney(e, acme.events.get(e.id) ?? []);
    expect(steps.map((s) => s.label)).toEqual(["Accepted", "Not suppressed", "Sent", "Bounced"]);
    expect(steps.at(-1)).toMatchObject({ state: "terminal", tincture: "gules", meta: "550 5.1.1, hard" });
  });
});

describe("inboundJourney", () => {
  it("stops at the failing part and leaves routing unreached", () => {
    const m = acme.inbound.find((x) => x.id === "in_5Tg8wQ2nHk3c");
    if (!m) throw new Error("pinned inbound missing");
    const steps = inboundJourney(m, acme.events.get(m.id) ?? []);
    expect(steps.map((s) => s.state)).toEqual(["done", "done", "terminal", "pending"]);
    expect(steps[2]).toMatchObject({ label: "Parse failed", meta: "part 1.2", tincture: "gules" });
  });
});

const domain = (name: string) => {
  const d = acme.domains.find((x) => x.name === name);
  if (!d) throw new Error(`${name} missing`);
  return { d, records: acme.records.get(d.id) ?? [] };
};

describe("verifyCopy", () => {
  it("names the one missing record", () => {
    const { d, records } = domain("news.acme.test");
    expect(verifyCopy(d, records).title).toBe("SPF sender policy is missing");
    expect(verifyCopy(d, records).text).toContain("finish the SES identity and Easy DKIM steps");
  });
  it("says verified when nothing is outstanding", () => {
    const { d, records } = domain("mail.acme.test");
    expect(verifyCopy(d, records).title).toBe("mail.acme.test is verified");
  });
});

describe("providers", () => {
  const ses = acme.providers.find((p) => p.type === "ses");
  const smtp = acme.providers.find((p) => p.type === "smtp");

  it("summarizes routing as the SES region or host:port (security)", () => {
    if (!ses || !smtp) throw new Error("pinned providers missing");
    expect(routingSummary(ses)).toBe("eu-west-1");
    expect(routingSummary(smtp)).toBe("relay.example.net:587 (starttls)");
  });

  it("builds an smtp create body, omitting empty optional credentials", () => {
    const body = createProviderBody({ ...emptyProviderForm, name: " Relay ", type: "smtp", host: " relay2.example.net ", port: "2525", security: "tls" });
    expect(body).toMatchObject({ name: "Relay", type: "smtp", host: "relay2.example.net", port: 2525, security: "tls" });
    expect(body).not.toHaveProperty("username");
    expect(body).not.toHaveProperty("password");
    expect(body).not.toHaveProperty("helo");
  });

  it("builds partial updates: changed fields only, blank credentials keep the stored ones", () => {
    if (!smtp) throw new Error("pinned smtp provider missing");
    const form = { ...emptyProviderForm, name: smtp.name, type: "smtp" as const, host: "new-relay.example.net", port: "587", security: smtp.security ?? "starttls" };
    expect(updateProviderBody(smtp, form)).toEqual({ host: "new-relay.example.net" });
    expect(updateProviderBody(smtp, { ...form, host: smtp.host ?? "" })).toEqual({});
  });
});

describe("inboundSources", () => {
  const push = acme.inboundSources.find((s) => s.type === "push");
  const imap = acme.inboundSources.find((s) => s.type === "imap");

  it("summarizes a push source by token prefix and others by host:port", () => {
    if (!push || !imap) throw new Error("pinned inbound sources missing");
    expect(inboundSummary(push)).toBe("Push token ins_Ab3d...");
    expect(inboundSummary(imap)).toBe("imap.example.net:993");
  });

  it("builds a push create body with no routing or credentials", () => {
    const body = createInboundSourceBody({ ...emptyInboundSourceForm, name: " Worker push ", host: "ignored.example.net", password: "ignored" });
    expect(body).toEqual({ name: "Worker push", type: "push", enabled: true });
  });

  it("builds an imap create body with trimmed routing and only the filled credential", () => {
    const body = createInboundSourceBody({
      ...emptyInboundSourceForm, name: "Mailbox", type: "imap", domainId: "dom_1",
      host: " imap2.example.net ", port: "993", username: " support@acme.test ", password: "secret",
    });
    expect(body).toEqual({
      name: "Mailbox", type: "imap", enabled: true, domain_id: "dom_1",
      host: "imap2.example.net", port: 993, username: "support@acme.test",
      credentials: { password: "secret" },
    });
  });

  it("builds partial updates: domain unbinds with an empty string, blank credentials keep the stored ones", () => {
    if (!imap) throw new Error("pinned imap source missing");
    const form = { ...emptyInboundSourceForm, name: imap.name, type: "imap" as const, host: imap.host ?? "", port: "993", username: imap.username ?? "" };
    expect(updateInboundSourceBody(imap, form)).toEqual({});
    expect(updateInboundSourceBody(imap, { ...form, domainId: "dom_9" })).toEqual({ domain_id: "dom_9" });
    expect(updateInboundSourceBody(imap, { ...form, password: "new-secret" })).toEqual({ credentials: { password: "new-secret" } });
    if (!push) throw new Error("pinned push source missing");
    const bound = { ...push, domain_id: "dom_9" };
    const pushForm = { ...emptyInboundSourceForm, name: bound.name, type: "push" as const, enabled: bound.enabled };
    expect(updateInboundSourceBody(bound, pushForm)).toEqual({ domain_id: "" });
  });
});

describe("webhook devices", () => {
  const now = Date.parse("2026-12-08T18:42:00Z");
  it("burns the fuse from the first failure", () => {
    const since = new Date(now - (2 * 60 + 14) * 60_000).toISOString();
    const until = new Date(Date.parse(since) + 5 * 86_400_000).toISOString();
    const days = fuseDays(since, until, now);
    expect(days).toHaveLength(5);
    expect(days[0]?.used).toBeCloseTo(134 / 1440, 3);
    expect(days.slice(1).every((d) => d.used === 0)).toBe(true);
  });
  it("marks a slot red while anything in it is still failing", () => {
    const ep = acme.endpoints[0];
    if (!ep) throw new Error("endpoint missing");
    const at = (minAgo: number) => new Date(now - minAgo * 60_000).toISOString();
    const base = acme.deliveries[0];
    if (!base) throw new Error("delivery missing");
    const ticks = slots([{ ...base, created_at: at(5), status: "retrying" }, { ...base, created_at: at(20), status: "delivered" }], now);
    expect(ticks).toHaveLength(96);
    expect(ticks.at(-1)?.tincture).toBe("gules");
    expect(ticks.at(-2)?.tincture).toBe("vert");
    expect(ticks.at(-3)?.tincture).toBe("none");
  });
});
