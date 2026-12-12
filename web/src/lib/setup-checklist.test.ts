import { describe, expect, it } from "vitest";

import type { Schemas } from "@/api/client";

import { setupSteps, type SetupInputs } from "./setup-checklist";

const domain = (over: Partial<Schemas["Domain"]>): Schemas["Domain"] => ({
  id: "dom_1",
  name: "mail.acme.test",
  status: "verified",
  sending: true,
  receiving: false,
  records_required: 4,
  records_found: 4,
  created_at: "2026-12-01T00:00:00Z",
  ...over,
});

const key = (over: Partial<Schemas["ApiKey"]>): Schemas["ApiKey"] => ({
  id: "key_1",
  name: "Billing app",
  prefix: "hk_live_9f2c1a",
  mode: "live",
  scopes: ["send", "read"],
  created_at: "2026-12-01T00:00:00Z",
  ...over,
});

// SAFETY: the checklist only reads the endpoint count.
const endpoint = { id: "we_1" } as Schemas["WebhookEndpoint"];

const empty: SetupInputs = { domains: [], apiKeys: [], endpoints: [], inboundReceived: 0 };
const complete: SetupInputs = { domains: [domain({})], apiKeys: [key({})], endpoints: [endpoint], inboundReceived: 3 };

describe("setupSteps", () => {
  it("is null while any input is loading", () => {
    expect(setupSteps("northwind", { ...complete, domains: undefined })).toBeNull();
    expect(setupSteps("northwind", { ...complete, apiKeys: undefined })).toBeNull();
    expect(setupSteps("northwind", { ...complete, endpoints: undefined })).toBeNull();
    expect(setupSteps("northwind", { ...complete, inboundReceived: undefined })).toBeNull();
  });

  it("shows every step pending for an empty project", () => {
    const steps = setupSteps("northwind", empty);
    expect(steps?.map((s) => [s.key, s.done])).toEqual([
      ["domain", false],
      ["api-key", false],
      ["webhook", false],
      ["inbound", false],
    ]);
    const byKey = new Map(steps?.map((s) => [s.key, s]));
    expect(byKey.get("domain")?.to).toBe("/p/northwind/setup");
    expect(byKey.get("webhook")?.to).toBe("/p/northwind/webhooks");
    expect(byKey.get("inbound")?.to).toBe("/p/northwind/inbound");
    // No API keys screen on this release yet: the step carries no link.
    expect(byKey.get("api-key")?.to).toBeUndefined();
  });

  it("marks every step done for a set-up project", () => {
    const steps = setupSteps("acme-billing", complete);
    expect(steps).toHaveLength(4);
    expect(steps?.every((s) => s.done)).toBe(true);
  });

  it("links an unverified sending domain to its DNS page with the missing count", () => {
    const steps = setupSteps("acme-billing", {
      ...complete,
      domains: [domain({ status: "pending", records_found: 3 })],
    });
    const step = steps?.find((s) => s.key === "domain");
    expect(step?.done).toBe(false);
    expect(step?.to).toBe("/p/acme-billing/domains/dom_1");
    expect(step?.detail).toContain("waiting on 1 DNS record.");
  });

  it("does not count a receiving-only domain as a sending domain", () => {
    const steps = setupSteps("acme-billing", { ...complete, domains: [domain({ sending: false, receiving: true })] });
    expect(steps?.find((s) => s.key === "domain")?.to).toBe("/p/acme-billing/setup");
  });

  it("counts only active keys", () => {
    const steps = setupSteps("acme-billing", {
      ...complete,
      apiKeys: [key({ revoked_at: "2026-12-05T00:00:00Z" })],
    });
    expect(steps?.find((s) => s.key === "api-key")?.done).toBe(false);
  });

  it("omits the API key step when the list cannot be read", () => {
    const steps = setupSteps("acme-billing", { ...complete, apiKeys: null });
    expect(steps?.map((s) => s.key)).toEqual(["domain", "webhook", "inbound"]);
    expect(steps?.every((s) => s.done)).toBe(true);
  });
});
