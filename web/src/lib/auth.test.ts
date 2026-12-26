// @vitest-environment node
import { describe, expect, it } from "vitest";

import { ApiError } from "@/api/client";

import { authGate, oidcErrorMessage, safeNext, ssoStartPath } from "./auth";

describe("authGate", () => {
  it("sends a userless instance to bootstrap", () => {
    expect(authGate(new ApiError(401, "bootstrap_required", "no users"))).toBe("bootstrap");
  });

  it("sends a signed-out browser to login", () => {
    expect(authGate(new ApiError(401, "unauthorized", "sign in"))).toBe("login");
  });

  it("leaves other errors alone", () => {
    expect(authGate(new ApiError(500, "unavailable", "down"))).toBeNull();
    expect(authGate(new Error("boom"))).toBeNull();
    expect(authGate(undefined)).toBeNull();
  });
});

describe("safeNext", () => {
  it("keeps same-origin paths", () => {
    expect(safeNext("/p/acme-billing/emails?status=sent")).toBe("/p/acme-billing/emails?status=sent");
    expect(safeNext("/")).toBe("/");
  });

  it("rejects off-origin and empty values", () => {
    expect(safeNext("//evil.example/phish")).toBe("/");
    expect(safeNext("/\\evil.example")).toBe("/");
    expect(safeNext("https://evil.example")).toBe("/");
    expect(safeNext("")).toBe("/");
    expect(safeNext(null)).toBe("/");
    expect(safeNext(undefined)).toBe("/");
  });

  it("never bounces back into the auth pages", () => {
    expect(safeNext("/login")).toBe("/");
    expect(safeNext("/login?next=/p/acme-billing/emails")).toBe("/");
    expect(safeNext("/bootstrap?next=/")).toBe("/");
  });
});

describe("oidcErrorMessage", () => {
  it("explains the SSO callback's generic refusal", () => {
    expect(oidcErrorMessage("oidc_failed")).toContain("SSO sign-in did not complete");
  });

  it("stays quiet for any other value", () => {
    expect(oidcErrorMessage(null)).toBeNull();
    expect(oidcErrorMessage(undefined)).toBeNull();
    expect(oidcErrorMessage("")).toBeNull();
    expect(oidcErrorMessage("something-else")).toBeNull();
  });
});

describe("ssoStartPath", () => {
  it("points at the server login redirect", () => {
    expect(ssoStartPath(null)).toBe("/v1/auth/oidc/login");
    expect(ssoStartPath("/")).toBe("/v1/auth/oidc/login");
  });

  it("carries a validated next destination", () => {
    expect(ssoStartPath("/p/acme-billing/emails")).toBe(`/v1/auth/oidc/login?next=${encodeURIComponent("/p/acme-billing/emails")}`);
  });

  it("drops off-origin and auth-page destinations", () => {
    expect(ssoStartPath("https://evil.example")).toBe("/v1/auth/oidc/login");
    expect(ssoStartPath("//evil.example")).toBe("/v1/auth/oidc/login");
    expect(ssoStartPath("/login?next=/p/acme-billing/emails")).toBe("/v1/auth/oidc/login");
  });
});
