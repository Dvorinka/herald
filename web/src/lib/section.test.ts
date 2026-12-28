import { describe, expect, it } from "vitest";

import { sectionFor } from "./section";

describe("sectionFor", () => {
  it("gives a sub-page its hub's arms and its own icon", () => {
    const contacts = sectionFor("/p/acme/contacts");
    const broadcasts = sectionFor("/p/acme/broadcasts/bc_1");
    expect(contacts).toMatchObject({ tincture: "purpure", line: "engrailed" });
    expect(broadcasts).toMatchObject({ tincture: contacts.tincture, line: contacts.line });
    expect(broadcasts.icon).not.toBeNull();
  });

  it("falls back to sable, and never flies gules", () => {
    expect(sectionFor("/p/acme/settings").tincture).toBe("sable");
    expect(sectionFor("/nowhere").tincture).toBe("sable");
    for (const path of ["emails", "contacts", "sms", "voice", "domains", "analytics"]) expect(sectionFor(`/p/acme/${path}`).tincture).not.toBe("gules");
  });
});
