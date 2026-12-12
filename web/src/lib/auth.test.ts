import { describe, expect, it } from "vitest";

import { ApiError } from "@/api/client";

import { authGate, safeNext } from "./auth";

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
