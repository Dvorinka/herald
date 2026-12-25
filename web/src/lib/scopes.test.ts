// @vitest-environment node
import { describe, expect, it } from "vitest";

import { ALL_SCOPES, LEGACY_SCOPES, SCOPE_GROUPS, isKnownScope, scopeLabel, toggleScope } from "./scopes";

describe("scope vocabulary", () => {
  it("starts with the four legacy bundles, in spec order", () => {
    expect(ALL_SCOPES.slice(0, 4)).toEqual(["send", "read", "inbound", "admin"]);
    expect(LEGACY_SCOPES.map((s) => s.value)).toEqual(["send", "read", "inbound", "admin"]);
  });

  it("has exactly the documented granular scopes, no wildcards or duplicates", () => {
    expect(ALL_SCOPES.length).toBe(50);
    expect(new Set(ALL_SCOPES).size).toBe(ALL_SCOPES.length);
    for (const group of SCOPE_GROUPS) {
      for (const scope of group.scopes) {
        expect(scope.value).toMatch(new RegExp(`^${group.resource}:(read|write|send|admin)$`));
      }
    }
    expect(isKnownScope("emails:read")).toBe(true);
    expect(isKnownScope("apikeys:admin")).toBe(true);
    expect(isKnownScope("emails:*")).toBe(false);
    expect(isKnownScope("*")).toBe(false);
    expect(isKnownScope("emails:write")).toBe(false);
    expect(isKnownScope("owner")).toBe(false);
  });

  it("labels legacy scopes honestly and granular ones by resource", () => {
    expect(scopeLabel("send")).toBe("send");
    expect(scopeLabel("admin")).toBe("admin");
    expect(scopeLabel("emails:read")).toBe("emails: read");
    expect(scopeLabel("bogus")).toBe("bogus");
  });
});

describe("toggleScope", () => {
  it("adds a granular scope once and removes it on the second toggle", () => {
    const once = toggleScope(["send"], "emails:read");
    expect(once).toEqual(["send", "emails:read"]);
    expect(toggleScope(once, "emails:read")).toEqual(["send"]);
  });

  it("composes a granular-only selection", () => {
    const scopes = toggleScope(toggleScope([], "domains:write"), "emails:send");
    expect(scopes).toEqual(["domains:write", "emails:send"]);
  });
});
