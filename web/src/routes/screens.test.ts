// @vitest-environment node
import { describe, expect, it } from "vitest";

import { malformedTemplate, MissingVariables, renderTemplateParts, stores } from "../../mock/data";

import type { Schemas } from "../api/client";
import { propertiesOf, propertyColumns } from "../lib/contacts";
import { tlsrptBreakdown, tlsrptFailureTotal, tlsrptPeriodLabel, verifyCopy } from "./domains";
import { canManageMember, rateLimitBody, rateLimitInvalid, rateLimitsChanged, retentionBody, retentionInvalid, trackingBody, trackingDomainValid } from "./settings";
import { confirmMatches, deleteBlock, slugValid } from "./projects";
import { emailJourney } from "./email";
import { inboundJourney } from "./inbound-message";
import {
  cooldownLabel,
  createInboundSourceBody,
  createProviderBody,
  emptyInboundSourceForm,
  emptyProviderForm,
  emptyWarmupForm,
  inboundSummary,
  routingSummary,
  updateInboundSourceBody,
  updateProviderBody,
  warmupBody,
  warmupFormFrom,
  warmupFormValid,
} from "./providers";
import { bitting } from "../components/brand/key-art";
import { fillDraft, templateVariableNames } from "./templates";
import { fuseDays, slots } from "./webhooks";
import { acceptInviteBody } from "./invite-accept";
import { eventTypeParam } from "./events";
import { actionSummary, conditionsFromForm, conditionsSummary, createRouteBody, emptyRouteForm, emptyRouteTestForm, formFromRoute, swapAssignments, testSampleBody, updateRouteBody } from "./routes";
import { contactTimelineRow } from "./contacts";
import { dmarcAlignedRate, rateOf, rateSeries, ratesOf, thresholdState } from "./analytics";

const acme = stores.get("acme-billing");
if (!acme) throw new Error("mock store missing");

describe("tracking settings", () => {
  const cur: Schemas["TrackingSettings"] = {
    tracking_enabled: false,
    tracking_open: false,
    tracking_click: false,
    tracking_plaintext: false,
    tracking_metadata: false,
    tracking_require_consent: false,
    tracking_domain: "track.example.com",
    tracking_domain_status: "pending",
    tracking_domain_checked_at: null,
    tracking_target_host: "mail.example.com",
  };
  const off = { open: false, click: false, plaintext: false, metadata: false, requireConsent: false };
  it("builds partial updates: changed fields only, blank domain clears", () => {
    expect(trackingBody(cur, off, "track.example.com")).toBeNull();
    expect(trackingBody(cur, { ...off, open: true }, "track.example.com")).toEqual({ tracking_open: true });
    expect(trackingBody(cur, { ...off, click: true, metadata: true }, "track.example.com")).toEqual({ tracking_click: true, tracking_metadata: true });
    expect(trackingBody(cur, { ...off, click: true, plaintext: true }, "track.example.com")).toEqual({ tracking_click: true, tracking_plaintext: true });
    expect(trackingBody(cur, off, "  ")).toEqual({ tracking_domain: null });
    expect(trackingBody(cur, off, "New.Example.NET.")).toEqual({ tracking_domain: "new.example.net" });
  });
  it("narrows dependent flags: plaintext needs clicks, metadata needs open or click", () => {
    expect(trackingBody(cur, { ...off, plaintext: true, metadata: true }, "track.example.com")).toBeNull();
    expect(trackingBody(cur, { ...off, open: true, plaintext: true }, "track.example.com")).toEqual({ tracking_open: true });
  });
  it("validates hostnames: blank clears, junk is invalid", () => {
    expect(trackingDomainValid("")).toBe(true);
    expect(trackingDomainValid("track.example.com")).toBe(true);
    expect(trackingDomainValid("not a host!")).toBe(false);
    expect(trackingDomainValid("localhost")).toBe(false);
  });
});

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
  it("explains receiving-only domains with and without MX records", () => {
    const { d, records } = domain("in.acme.test");
    expect(verifyCopy(d, records).title).toBe("in.acme.test is verified");
    expect(verifyCopy(d, records).text).toBe("The MX record resolves, so mail to in.acme.test reaches herald.");
    const noMx = { ...d, records_required: 0, records_found: 0 };
    expect(verifyCopy(noMx, []).text).toBe("Receiving is enabled for in.acme.test via inbound sources.");
    const mismatch = records.map((r) => ({ ...r, found: "10 inbound-smtp.eu-west-1.amazonaws.com", value: "10 mx.herald.example", state: "mismatch" as const }));
    const copy = verifyCopy({ ...d, status: "failing" }, mismatch);
    expect(copy.title).toBe("Inbound mail points elsewhere");
    expect(copy.text).toContain("10 inbound-smtp.eu-west-1.amazonaws.com");
    expect(copy.text).toContain("10 mx.herald.example");
  });
});

describe("direct warm-up form", () => {
  it("validates caps and builds a normalized create body", () => {
    expect(warmupFormValid(emptyWarmupForm)).toBe(false);
    const form = { ...emptyWarmupForm, target: " Example.COM ", initialCap: "5", dailyIncrement: "2", maxCap: "20" };
    expect(warmupFormValid(form)).toBe(true);
    expect(warmupBody(form)).toMatchObject({
      scope: "domain", target: "Example.COM", initial_cap: 5, daily_increment: 2, max_cap: 20, enabled: true,
    });
    expect(warmupFormValid({ ...form, maxCap: "4" })).toBe(false);
    expect(warmupFormValid({ ...form, initialCap: "x" })).toBe(false);
    expect(warmupFormFrom({
      id: "wus_1", scope: "ip", target: "203.0.113.5", start_date: "2026-01-02",
      initial_cap: 1, daily_increment: 2, max_cap: 9, enabled: false, today_used: 0, today_cap: 1,
      created_at: "2026-01-01T00:00:00Z", updated_at: "2026-01-01T00:00:00Z",
    })).toMatchObject({ scope: "ip", target: "203.0.113.5", startDate: "2026-01-02", initialCap: "1", maxCap: "9", enabled: false });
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

  it("renders a cooldown remainder in seconds under a minute, minutes above", () => {
    expect(cooldownLabel(45)).toBe("45s left");
    expect(cooldownLabel(240)).toBe("4m left");
    expect(cooldownLabel(61)).toBe("2m left");
  });

  it("builds partial updates: changed fields only, blank credentials keep the stored ones", () => {
    if (!smtp) throw new Error("pinned smtp provider missing");
    const form = { ...emptyProviderForm, name: smtp.name, type: "smtp" as const, host: "new-relay.example.net", port: "587", security: smtp.security ?? "starttls" };
    expect(updateProviderBody(smtp, form)).toEqual({ host: "new-relay.example.net" });
    expect(updateProviderBody(smtp, { ...form, host: smtp.host ?? "" })).toEqual({});
  });

  it("exposes cloudflare, resend, sendgrid and direct create and update bodies", () => {
    expect(createProviderBody({ ...emptyProviderForm, name: " CF ", type: "cloudflare", apiToken: "cf-token", accountId: " acct123 " })).toMatchObject({
      name: "CF", type: "cloudflare", api_token: "cf-token", account_id: "acct123",
    });
    expect(createProviderBody({ ...emptyProviderForm, name: "Re", type: "resend", apiKey: "re-key", signingKey: "whsec_1" })).toMatchObject({
      type: "resend", api_key: "re-key", signing_key: "whsec_1",
    });
    expect(createProviderBody({ ...emptyProviderForm, name: "SG", type: "sendgrid", apiKey: "sg-key" })).toMatchObject({
      type: "sendgrid", api_key: "sg-key",
    });
    expect(createProviderBody({ ...emptyProviderForm, name: "Direct", type: "direct", helo: " mail.example.test " })).toEqual({
      name: "Direct", type: "direct", port: 587, security: "starttls", helo: "mail.example.test",
    });

    const base = { id: "pv_x", name: "x", region: null, host: null, port: null, security: null, helo: null, credentials_set: true, created_at: "", updated_at: "" };
    // SAFETY: test fixture supplies the generated Provider fields and only varies the discriminant used by routingSummary.
    const cfProvider = { ...base, type: "cloudflare" as const } as Schemas["Provider"];
    expect(updateProviderBody(cfProvider, { ...emptyProviderForm, name: "x", type: "cloudflare", apiToken: "new-token" })).toEqual({ api_token: "new-token" });
    // SAFETY: test fixture supplies the generated Provider fields and only varies the discriminant used by routingSummary.
    const directProvider = { ...base, type: "direct" as const } as Schemas["Provider"];
    expect(updateProviderBody(directProvider, { ...emptyProviderForm, name: "x", type: "direct", helo: "mx.example.test" })).toEqual({ helo: "mx.example.test" });
    expect(routingSummary({ ...cfProvider, host: null })).toBe("Cloudflare Email Service");
    expect(routingSummary({ ...directProvider, helo: null })).toBe("Direct delivery");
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

  it("fills typed draft values safely and leaves untyped placeholders intact", () => {
    expect(fillDraft("<p>{{name}} {{{raw}}} {{missing}}</p>", { name: "<Ada & Co>", raw: "<b>ok</b>" })).toBe("<p>&lt;Ada &amp; Co&gt; <b>ok</b> {{missing}}</p>");
  });

  it("cuts deterministic 9-tooth keys within range 1 to 4", () => {
    const a = bitting("key_alpha1");
    expect(a).toEqual(bitting("key_alpha1"));
    expect(a).toHaveLength(9);
    expect(a.every((d) => d >= 1 && d <= 4)).toBe(true);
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
  it("blocks deleting the current project and leaves instance-count enforcement to the API", () => {
    expect(deleteBlock("acme-billing", "acme-billing")).toContain("project you are in");
    expect(deleteBlock("northwind", "acme-billing")).toBeNull();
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

  it("renders a cooldown remainder in seconds under a minute, minutes above", () => {
    expect(cooldownLabel(45)).toBe("45s left");
    expect(cooldownLabel(240)).toBe("4m left");
    expect(cooldownLabel(61)).toBe("2m left");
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

const routeFixture = (over: Partial<Schemas["InboundRoute"]> = {}): Schemas["InboundRoute"] => ({
  id: "inr_1", position: 0, enabled: true, name: "Billing",
  conditions: { recipient: "billing@in.example.com" }, action: "webhook",
  action_config: { endpoint_id: "we_1" },
  created_at: "2026-12-01T10:00:00Z", updated_at: "2026-12-01T10:00:00Z",
  ...over,
});

describe("inboundRoutes", () => {
  const route = routeFixture;

  it("builds conditions from the form, trimming and omitting blanks", () => {
    expect(conditionsFromForm({ ...emptyRouteForm, recipient: " a@b.example ", subjectContains: " invoice " })).toEqual({
      recipient: "a@b.example", subject_contains: "invoice",
    });
    expect(conditionsFromForm({ ...emptyRouteForm, headerName: " X-Route " })).toEqual({ header: { name: "X-Route" } });
    expect(conditionsFromForm({ ...emptyRouteForm, headerName: "X-Route", headerValue: " ops " })).toEqual({
      header: { name: "X-Route", value_contains: "ops" },
    });
    expect(conditionsFromForm(emptyRouteForm)).toEqual({});
  });

  it("builds create bodies: webhook carries its endpoint, store and drop carry no config", () => {
    const form = { ...emptyRouteForm, name: "Ops", action: "webhook" as const, endpointId: "we_9" };
    expect(createRouteBody(form)).toEqual({
      name: "Ops", enabled: true, conditions: {}, action: "webhook", action_config: { endpoint_id: "we_9" },
    });
    expect(createRouteBody({ ...form, action: "drop" as const })).toEqual({
      name: "Ops", enabled: true, conditions: {}, action: "drop",
    });
  });

  it("builds partial updates: unchanged form is empty, clearing a condition sends the replacement", () => {
    const r = route();
    expect(updateRouteBody(r, formFromRoute(r))).toEqual({});
    expect(updateRouteBody(r, { ...formFromRoute(r), recipient: "" })).toEqual({ conditions: {} });
    expect(updateRouteBody(r, { ...formFromRoute(r), enabled: false })).toEqual({ enabled: false });
  });

  it("switching a webhook rule to store clears the endpoint config in the same PATCH", () => {
    const r = route();
    expect(updateRouteBody(r, { ...formFromRoute(r), action: "store" })).toEqual({ action: "store", action_config: {} });
    expect(updateRouteBody(r, { ...formFromRoute(r), endpointId: "we_2" })).toEqual({
      action: "webhook", action_config: { endpoint_id: "we_2" },
    });
    const stored = route({ action: "store", action_config: {} });
    expect(updateRouteBody(stored, { ...formFromRoute(stored), action: "webhook", endpointId: "we_3" })).toEqual({
      action: "webhook", action_config: { endpoint_id: "we_3" },
    });
  });

  it("swaps neighbour positions, steps apart on a tie, and stops at the ends", () => {
    const rules = [route({ id: "inr_a", position: 0 }), route({ id: "inr_b", position: 5 }), route({ id: "inr_c", position: 9 })];
    expect(swapAssignments(rules, 1, -1)).toEqual([
      { id: "inr_b", position: 0 },
      { id: "inr_a", position: 5 },
    ]);
    expect(swapAssignments(rules, 0, 1)).toEqual([
      { id: "inr_a", position: 5 },
      { id: "inr_b", position: 0 },
    ]);
    expect(swapAssignments(rules, 0, -1)).toEqual([]);
    expect(swapAssignments(rules, 2, 1)).toEqual([]);

    const tied = [route({ id: "inr_a", position: 3 }), route({ id: "inr_b", position: 3 })];
    expect(swapAssignments(tied, 1, -1)).toEqual([
      { id: "inr_b", position: 2 },
      { id: "inr_a", position: 4 },
    ]);
    expect(swapAssignments(tied, 0, 1)).toEqual([
      { id: "inr_a", position: 4 },
      { id: "inr_b", position: 2 },
    ]);
  });

  it("builds a test sample: recipient required, blanks omitted, one header pair", () => {
    expect(testSampleBody(emptyRouteTestForm)).toEqual({ recipients: [] });
    expect(testSampleBody({ ...emptyRouteTestForm, recipient: " a@b.example ", subject: " invoice " })).toEqual({
      recipients: ["a@b.example"], subject: "invoice",
    });
    expect(testSampleBody({ ...emptyRouteTestForm, recipient: "a@b.example", from: " c@d.example ", headerName: " X-Route ", headerValue: " ops " })).toEqual({
      recipients: ["a@b.example"], from: "c@d.example", headers: [{ name: "X-Route", value: "ops" }],
    });
    expect(testSampleBody({ ...emptyRouteTestForm, recipient: "a@b.example", headerName: " ", headerValue: "ops" })).toEqual({
      recipients: ["a@b.example"],
    });
  });

  it("summarizes conditions and actions in one line", () => {
    expect(conditionsSummary({})).toBe("Matches every message");
    expect(conditionsSummary({ recipient: "a@b.example", subject_contains: "invoice", header: { name: "X-Route" } }))
      .toBe("to a@b.example · subject contains “invoice” · has header X-Route");
    const eps = [{ id: "we_1", url: "https://hooks.example/x", description: "Ops hook", events: [], payload_format: "herald" as const, status: "enabled" as const, waiting: 0, created_at: "2026-12-01T10:00:00Z" }];
    expect(actionSummary(route(), eps)).toBe("Webhook → Ops hook");
    expect(actionSummary(route({ action: "drop", action_config: {} }), eps)).toBe("Drop, no event");
  });
});

describe("analytics rates", () => {
  const counts = { sent: 200, delivered: 190, bounced: 6, complained: 1, failed: 2, suppressed: 1, opened: 0, clicked: 0 };
  const thresholds = { bounce_rate: 0.02, complaint_rate: 0.001 };

  it("computes each rate against sent and guards a zero-sent bucket", () => {
    expect(rateOf(6, 200)).toBeCloseTo(0.03);
    expect(rateOf(6, 0)).toBe(0);
    expect(ratesOf(counts)).toEqual({ delivered: 0.95, bounced: 0.03, complained: 0.005, failed: 0.01, suppressed: 0.005 });
    expect(ratesOf({ sent: 0, delivered: 0, bounced: 0, complained: 0, failed: 0, suppressed: 0, opened: 0, clicked: 0 })).toEqual({
      delivered: 0, bounced: 0, complained: 0, failed: 0, suppressed: 0,
    });
  });

  it("shapes buckets into an ordered rate series", () => {
    const series = rateSeries([
      { start: "2026-12-11T00:00:00Z", ...counts },
      { start: "2026-12-12T00:00:00Z", sent: 0, delivered: 0, bounced: 0, complained: 0, failed: 0, suppressed: 0, opened: 0, clicked: 0 },
    ]);
    expect(series.map((s) => s.start)).toEqual(["2026-12-11T00:00:00Z", "2026-12-12T00:00:00Z"]);
    expect(series[0]?.bounced).toBeCloseTo(0.03);
    expect(series[1]).toMatchObject({ delivered: 0, bounced: 0, complained: 0 });
  });

  it("computes the DMARC aligned share and guards zero messages", () => {
    const row = { domain: "acme.test", reports: 2, messages: 200, spf_pass: 120, dkim_pass: 150, aligned: 180, disposition_none: 190, disposition_quarantine: 7, disposition_reject: 3, top_failing_sources: [] };
    expect(dmarcAlignedRate(row)).toBeCloseTo(0.9);
    expect(dmarcAlignedRate({ ...row, messages: 0, aligned: 0 })).toBe(0);
  });

  it("flags a breach only when a rate crosses its threshold and meets min_sample_size", () => {
    expect(thresholdState(counts, thresholds)).toMatchObject({ bounceBreached: true, complaintBreached: true, breached: true });
    expect(thresholdState({ ...counts, bounced: 4, complained: 0 }, thresholds)).toMatchObject({
      bounceRate: 0.02, bounceBreached: false, complaintBreached: false, breached: false,
    });
    expect(thresholdState({ ...counts, sent: 15, bounced: 1, complained: 1 }, { ...thresholds, min_sample_size: 50 })).toMatchObject({
      belowMinSample: true, bounceBreached: false, complaintBreached: false, rawBounceOver: true, rawComplaintOver: true, breached: false,
    });
    expect(thresholdState({ ...counts, sent: 0, bounced: 0, complained: 0 }, thresholds).breached).toBe(false);
  });
});

describe("tlsrpt helpers", () => {
  const report: Schemas["TlsrptReport"] = {
    id: "tlr_1",
    policy_domain: "acme.test",
    org_name: "Google LLC",
    report_id: "mock-google-tls-1",
    period_start: "2026-12-11T00:00:00Z",
    period_end: "2026-12-12T00:00:00Z",
    inbound_id: null,
    policy_string: ["v=TLSRPTv1; rua=mailto:tlsrpt@acme.test"],
    failure_count: 4,
    failures_by_result_type: { "tlsa-invalid": 1, "starttls-received": 2, "cert-expired": 1 },
    failures: [],
    created_at: "2026-12-12T01:00:00Z",
  };

  it("breaks failures down by result type, largest first with the name breaking ties", () => {
    expect(tlsrptBreakdown(report)).toEqual([
      { resultType: "starttls-received", count: 2 },
      { resultType: "cert-expired", count: 1 },
      { resultType: "tlsa-invalid", count: 1 },
    ]);
  });

  it("tallies the failure rows when the report carries no breakdown", () => {
    const bare: Schemas["TlsrptReport"] = {
      ...report,
      failures_by_result_type: {},
      failures: [
        { sending_mta_ip: "203.0.113.10", receiving_mta_ip: "198.51.100.20", mx_host: "mx1.acme.test", receiving_mx_port: 25, result_type: "starttls-no-certificate" },
        { sending_mta_ip: "203.0.113.10", receiving_mta_ip: "198.51.100.20", mx_host: "mx1.acme.test", receiving_mx_port: null, result_type: "starttls-no-certificate" },
      ],
    };
    expect(tlsrptBreakdown(bare)).toEqual([{ resultType: "starttls-no-certificate", count: 2 }]);
    expect(tlsrptBreakdown({ ...bare, failures: [] })).toEqual([]);
  });

  it("labels the reporting period by its calendar dates and totals failures across reports", () => {
    expect(tlsrptPeriodLabel(report)).toBe("2026-12-11 - 2026-12-12");
    expect(tlsrptFailureTotal([report, { ...report, failure_count: 1 }])).toBe(5);
    expect(tlsrptFailureTotal([])).toBe(0);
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
