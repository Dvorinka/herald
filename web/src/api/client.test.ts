import { afterEach, describe, expect, it } from "vitest";

import { ApiError, csrfToken, unwrap } from "./client";

const res = (status: number, headers: Record<string, string> = {}) => new Response(null, { status, headers });

describe("unwrap", () => {
  it("returns data", async () => {
    await expect(unwrap(Promise.resolve({ data: { ok: true }, response: res(200) }))).resolves.toEqual({ ok: true });
  });

  it("treats a successful 204 as empty rather than missing data", async () => {
    await expect(unwrap(Promise.resolve({ response: res(204) }))).resolves.toBeUndefined();
  });

  it("keeps the API's error code and request id", async () => {
    const error = { error: { code: "domain_exists", message: "mail.example.com is already in this project.", request_id: "req_1" } };
    const p = unwrap(Promise.resolve({ error, response: res(409) }));
    await expect(p).rejects.toBeInstanceOf(ApiError);
    await expect(p).rejects.toMatchObject({ status: 409, code: "domain_exists", requestId: "req_1" });
  });

  it("falls back to the status and the x-request-id header", async () => {
    const p = unwrap(Promise.resolve({ error: "Bad Gateway", response: res(502, { "x-request-id": "req_2" }) }));
    await expect(p).rejects.toMatchObject({ code: "http_502", requestId: "req_2" });
  });

  it("names a network failure", async () => {
    await expect(unwrap(Promise.reject(new TypeError("Failed to fetch")))).rejects.toMatchObject({ status: 0, code: "network_error" });
  });
});

// The middleware wiring itself is covered end-to-end: the mock enforces the
// double-submit check on logout, so sign-out only works if the header is sent.
describe("csrfToken", () => {
  afterEach(() => {
    document.cookie = "herald_csrf=; Max-Age=0; path=/";
    document.cookie = "other=1; Max-Age=0; path=/";
  });

  it("reads the herald_csrf cookie among others", () => {
    document.cookie = "other=1; path=/";
    document.cookie = "herald_csrf=tok123; path=/";
    expect(csrfToken()).toBe("tok123");
  });

  it("is undefined without the cookie", () => {
    expect(csrfToken()).toBeUndefined();
  });
});
