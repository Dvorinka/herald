import { describe, expect, it } from "vitest";

import { stores } from "./data";

describe("scratch inspect", () => {
  it("dumps template seeds", () => {
    const acme = stores.get("acme-billing");
    expect(acme).toBeTruthy();
    const summary = (acme?.templates ?? []).map((t) => ({
      id: t.id,
      name: t.name,
      versions: t.versions.map((v) => ({ version: v.version, subject: v.subject, htmlStart: (v.html ?? "").slice(0, 60), textStart: (v.text ?? "").slice(0, 40) })),
    }));
    expect(JSON.stringify(summary)).toBe("SHOW_ME");
  });
});
