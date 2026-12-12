import { describe, expect, it } from "vitest";

import { malformedTemplate, MissingVariables, renderTemplateParts, stores } from "../../mock/data";

import { propertiesOf, propertyColumns } from "../lib/contacts";
import { verifyCopy } from "./domains";
import { canManageMember, rateLimitBody, rateLimitInvalid, rateLimitsChanged, retentionBody, retentionInvalid } from "./settings";
import { confirmMatches, deleteBlock, slugValid } from "./projects";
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
import { templateVariableNames } from "./templates";
import { fuseDays, slots } from "./webhooks";
import { acceptInviteBody } from "./invite-accept";
import { eventTypeParam } from "./events";
import { contactTimelineRow } from "./contacts";

const acme = stores.get("acme-billing");
if (!acme) throw new Error("mock store missing");

describe("emailJourney", () => {
  it("ends a hard bounce on a red terminal step with the SMTP code", () => {
    const e = acme.emails.find((x) => x.id === "em_2xK9fQ7mRw4k");
    if (!e) throw new Error("pinned email missing");
    const steps = emailJourney(e, acme.events.get(e.id) ?? []);
    expect(steps.map((s) => s.label)).toEqual(["Accepted", "Not suppressed", "Sending", "Sent", "Bounced"]);
    expect(steps[2]).toMatchObject({ state: "done", meta: "attempt 1" });
    expect(steps.at(-1)).toMatchObject({ state: "terminal", tincture: "gules", meta: "550 5.1.1, hard" });
  });

  it("leaves Sending unreached on a scheduled email", () => {
    const e = acme.emails.find((x) => x.id === "em_2xK9fQ7mRw4l");
    if (!e) throw new Error("pinned scheduled email missing");
    const steps = emailJourney(e, acme.events.get(e.id) ?? []);
    expect(steps.map((s) => s.label)).toEqual(["Scheduled", "Not suppressed", "Sending", "Sent", "Delivered"]);
    expect(steps[2]).toMatchObject({ state: "pending" });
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

describe("sandbox fixtures", () => {
  it("seeds test-mode mail outside the live list, evented as email.test", () => {
    const testMail = acme.emails.filter((x) => x.mode === "test");
    expect(testMail.map((x) => x.id)).toEqual(["em_7TstBoxA1b2C", "em_8TstBoxD3e4F", "em_9TstBoxG5h6I"]);
    for (const e of testMail) {
      expect(e.status).toBe("test");
      expect(e.provider).toBeNull();
      expect(acme.events.get(e.id)?.map((ev) => ev.type)).toEqual(["email.test"]);
    }
    const live = acme.emails.filter((x) => x.mode !== "test");
    expect(live.some((x) => testMail.some((t) => t.id === x.id))).toBe(false);
  });
});

const domain = (name: string) => {
  const d = acme.domains.find((x) => x.name === name);
  if (!d) throw new Error(`${name} missing`);
  return { d, records: acme.records.get(d.id) ?? [] };
};

describe("contacts seed", () => {
  it("seeds the pinned contact with properties the table can column", () => {
    const jordan = acme.contacts.find((c) => c.email_address === "jordan.lee@example.com");
    if (!jordan) throw new Error("pinned contact missing");
    expect(propertiesOf(jordan)).toMatchObject({ name: "Jordan Lee", plan: "pro", customer: "cus_8812" });
    expect(propertyColumns(acme.contacts)).toContain("plan");
    expect(acme.events.get(jordan.id)?.map((e) => e.type)).toContain("contact.created");
  });
});

describe("contactTimelineRow", () => {
  it("reads a contact event by its label, type and mark", () => {
    expect(contactTimelineRow({ kind: "event", id: "ev_1", occurred_at: "2026-12-01T10:00:00Z", type: "contact.created", data: {} })).toEqual({
      summary: "Contact created",
      meta: "contact.created",
      mark: "found",
      detail: null,
    });
    expect(contactTimelineRow({ kind: "event", id: "ev_2", occurred_at: "2026-12-01T10:00:00Z", type: "contact.unsubscribed" }).summary).toBe("Unsubscribed");
  });

  it("reads an email by subject, status label and sender", () => {
    expect(
      contactTimelineRow({
        kind: "email",
        id: "em_1",
        occurred_at: "2026-12-01T10:00:00Z",
        sender: "Acme <billing@mail.acme.test>",
        subject: "Your invoice is ready",
        status: "bounced",
      }),
    ).toEqual({
      summary: "Your invoice is ready",
      meta: "Bounced",
      mark: "bounced",
      detail: "Acme <billing@mail.acme.test>",
    });
  });

  it("falls back for an unknown app event and for subject-less mail", () => {
    expect(contactTimelineRow({ kind: "event", id: "ev_3", occurred_at: "2026-12-01T10:00:00Z", type: "user.signed_up" })).toEqual({
      summary: "user.signed_up",
      meta: "user.signed_up",
      mark: "none",
      detail: null,
    });
    expect(contactTimelineRow({ kind: "email", id: "em_2", occurred_at: "2026-12-01T10:00:00Z" })).toEqual({
      summary: "(no subject)",
      meta: "",
      mark: "none",
      detail: null,
    });
  });
});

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

describe("templates", () => {
  it("lists variables in first-use order across subject, html and text", () => {
    expect(templateVariableNames(["Hi {{name}}", "{{amount}} and {{ name }}", "{{{link}}} {{amount}}"])).toEqual(["name", "amount", "link"]);
  });

  it("escapes double braces in html, inserts triple braces and text parts raw", () => {
    const out = renderTemplateParts(
      { subject: "Hi {{name}}", html: "<p>{{name}} {{{html}}}</p>", text: "Hi {{name}} {{{html}}}" },
      { name: "<Ada & Co>", html: "<b>raw</b>" },
    );
    expect(out.subject).toBe("Hi <Ada & Co>");
    expect(out.html).toBe("<p>&lt;Ada &amp; Co&gt; <b>raw</b></p>");
    expect(out.text).toBe("Hi <Ada & Co> <b>raw</b>");
    expect(out.variables).toEqual(["name", "html"]);
  });

  it("names every missing variable", () => {
    try {
      renderTemplateParts({ subject: "{{a}}", html: "{{b}} {{a}}", text: null }, { a: "1" });
      throw new Error("render should have failed");
    } catch (e) {
      expect(e).toBeInstanceOf(MissingVariables);
      expect(e).toMatchObject({ names: ["b"] });
    }
  });

  it("rejects stray braces as malformed", () => {
    expect(malformedTemplate(["total: {{ amount"])).toBe(true);
    expect(malformedTemplate(["{{{unclosed}}"])).toBe(true);
    expect(malformedTemplate(["{{ fine }} and {{{raw}}}"])).toBe(false);
  });

  it("seeds the invoice template at version 2 with its variables", () => {
    const t = acme.templates.find((x) => x.name === "invoice-ready");
    if (!t) throw new Error("invoice template missing");
    expect(t.versions.map((v) => v.version)).toEqual([2, 1]);
    expect(t.versions[0]?.variables).toEqual(["invoice", "amount_due", "due_date"]);
    const cur = t.versions[0];
    if (!cur) throw new Error("current version missing");
    const out = renderTemplateParts(cur, { invoice: "INV-2026-0142", amount_due: "1,240.00 EUR", due_date: "20 December 2026" });
    expect(out.subject).toBe("Your invoice INV-2026-0142 is ready");
    expect(out.html).toContain("1,240.00 EUR");
  });
});

describe("projects", () => {
  it("accepts the API slug shape and refuses the rest", () => {
    expect(slugValid("northwind")).toBe(true);
    expect(slugValid("a")).toBe(true);
    expect(slugValid("Acme")).toBe(false);
    expect(slugValid("-acme")).toBe(false);
    expect(slugValid("acme-")).toBe(false);
    expect(slugValid("acme_shop")).toBe(false);
    expect(slugValid("")).toBe(false);
  });
  it("blocks deleting the current project and the last one", () => {
    expect(deleteBlock("acme-billing", "acme-billing", 3)).toContain("project you are in");
    expect(deleteBlock("northwind", "acme-billing", 1)).toContain("last project");
    expect(deleteBlock("northwind", "acme-billing", 2)).toBeNull();
  });
  it("requires typing the exact project name to delete it (ui.md 2.7)", () => {
    expect(confirmMatches("Temp Company", "Temp Company")).toBe(true);
    expect(confirmMatches("temp company", "Temp Company")).toBe(false);
    expect(confirmMatches("Temp Company ", "Temp Company")).toBe(false);
    expect(confirmMatches("", "Temp Company")).toBe(false);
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

describe("retentionBody", () => {
  const cur = { inbound_days: 90, outbound_days: 30 };
  it("sends only the field that changed", () => {
    expect(retentionBody(cur, "90", "45")).toEqual({ outbound_days: 45 });
    expect(retentionBody(cur, "7", "30")).toEqual({ inbound_days: 7 });
    expect(retentionBody(cur, "0", "0")).toEqual({ inbound_days: 0, outbound_days: 0 });
  });
  it("is null when nothing changed or a value is not a whole day count in range", () => {
    expect(retentionBody(cur, "90", "30")).toBeNull();
    expect(retentionBody(cur, "90", "-1")).toBeNull();
    expect(retentionBody(cur, "1.5", "30")).toBeNull();
    expect(retentionBody(cur, "36501", "30")).toBeNull();
    expect(retentionBody(cur, "", "30")).toBeNull();
    expect(retentionInvalid("90", "30")).toBe(false);
    expect(retentionInvalid("abc", "30")).toBe(true);
  });
});

describe("rateLimitBody", () => {
  const cur = { slug: "acme-billing", key_per_minute: 120, project_per_minute: null };
  it("sends a full replace with explicit nulls for empty fields", () => {
    expect(rateLimitBody("120", "")).toEqual({ key_per_minute: 120, project_per_minute: null });
    expect(rateLimitBody("", "0")).toEqual({ key_per_minute: null, project_per_minute: 0 });
    expect(rateLimitBody("600", "3000")).toEqual({ key_per_minute: 600, project_per_minute: 3000 });
  });
  it("is null when a field is not a whole non-negative count, and change detection compares both buckets", () => {
    expect(rateLimitBody("-1", "")).toBeNull();
    expect(rateLimitBody("1.5", "")).toBeNull();
    expect(rateLimitBody("abc", "")).toBeNull();
    expect(rateLimitInvalid("", "")).toBe(false);
    expect(rateLimitInvalid("", "-1")).toBe(true);
    expect(rateLimitsChanged(cur, { key_per_minute: 120, project_per_minute: null })).toBe(false);
    expect(rateLimitsChanged(cur, { key_per_minute: null, project_per_minute: null })).toBe(true);
    expect(rateLimitsChanged(cur, { key_per_minute: 120, project_per_minute: 0 })).toBe(true);
  });
});

describe("eventTypeParam", () => {
  it("keeps an offered facet and drops anything else to all events", () => {
    expect(eventTypeParam("email.*")).toBe("email.*");
    expect(eventTypeParam("")).toBe("");
    expect(eventTypeParam(null)).toBe("");
    expect(eventTypeParam("inbound.failed")).toBe("");
    expect(eventTypeParam("bogus")).toBe("");
  });
});

describe("canManageMember", () => {
  const me = { id: "usr_me", name: "Me", email: "me@example.com", role: "owner" as const, created_at: "2026-01-01T00:00:00Z" };
  const otherOwner = { ...me, id: "usr_other", role: "owner" as const };
  const admin = { ...me, id: "usr_admin", role: "admin" as const };
  const dev = { ...me, id: "usr_dev", role: "developer" as const };
  it("lets owners manage owners and admins manage everyone else", () => {
    expect(canManageMember("owner", me.id, otherOwner)).toBe(true);
    expect(canManageMember("owner", me.id, admin)).toBe(true);
    expect(canManageMember("owner", me.id, dev)).toBe(true);
    expect(canManageMember("admin", me.id, dev)).toBe(true);
    expect(canManageMember("admin", me.id, otherOwner)).toBe(false);
  });
  it("never lets anyone manage themselves or lets non-admins manage anyone", () => {
    expect(canManageMember("owner", me.id, me)).toBe(false);
    expect(canManageMember("developer", me.id, dev)).toBe(false);
    expect(canManageMember("viewer", me.id, dev)).toBe(false);
    expect(canManageMember("", me.id, dev)).toBe(false);
  });
});

describe("acceptInviteBody", () => {
  it("sends the token alone when signed in", () => {
    expect(acceptInviteBody("tok", "Ignored Name", "ignored-password", true)).toEqual({ token: "tok" });
  });
  it("adds the trimmed name and password when creating an account", () => {
    expect(acceptInviteBody("tok", "  Sam Ortiz  ", "correct horse battery", false)).toEqual({ token: "tok", name: "Sam Ortiz", password: "correct horse battery" });
  });
});
