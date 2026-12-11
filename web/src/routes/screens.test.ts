import { describe, expect, it } from "vitest";

import { malformedTemplate, MissingVariables, renderTemplateParts, stores } from "../../mock/data";

import { verifyCopy } from "./domains";
import { rateLimitBody, rateLimitInvalid, rateLimitsChanged, retentionBody, retentionInvalid } from "./settings";
import { retentionBody, retentionInvalid } from "./settings";
import { confirmMatches, deleteBlock, slugValid } from "./projects";
import { emailJourney } from "./email";
import { inboundJourney } from "./inbound-message";
import { templateVariableNames } from "./templates";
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
