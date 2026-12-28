// @vitest-environment node
import { describe, expect, it } from "vitest";

import type { Schemas } from "@/api/client";

import { diffTail, mergedSpfValue, outstanding, zoneFile } from "./dns";

const rec = (over: Partial<Schemas["DnsRecord"]>): Schemas["DnsRecord"] => ({
  purpose: "SPF", type: "TXT", host: "bounce.mail.example.com", value: "v=spf1 include:amazonses.com ~all", required: true, state: "found", found: null, ...over,
});

describe("zoneFile", () => {
  it("writes BIND lines with absolute names and quoted TXT", () => {
    const out = zoneFile([
      rec({ type: "MX", value: "10 feedback-smtp.eu-west-1.amazonses.com" }),
      rec({}),
      rec({ type: "CNAME", host: "k1._domainkey.mail.example.com", value: "k1.dkim.amazonses.com" }),
    ]);
    const lines = out.trim().split("\n");
    expect(lines[0]).toMatch(/^bounce\.mail\.example\.com\.\s+3600\s+IN\s+MX\s+10 feedback-smtp\.eu-west-1\.amazonses\.com\.$/);
    expect(lines[1]).toMatch(/TXT\s+"v=spf1 include:amazonses\.com ~all"$/);
    expect(lines[2]).toMatch(/^k1\._domainkey\.mail\.example\.com\.\s+3600\s+IN\s+CNAME\s+k1\.dkim\.amazonses\.com\.$/);
  });
});

describe("diffTail", () => {
  it("splits off what the found value lacks", () => {
    expect(diffTail("v=DMARC1; p=none", "v=DMARC1; p=none; rua=mailto:d@example.com")).toEqual(["v=DMARC1; p=none", "; rua=mailto:d@example.com"]);
  });
});

describe("outstanding", () => {
  it("counts only required records that are not found", () => {
    const list = [rec({}), rec({ state: "missing" }), rec({ state: "mismatch", required: false })];
    expect(outstanding(list)).toHaveLength(1);
  });
});

const merge = (actual: string) => mergedSpfValue(actual, "v=spf1 include:amazonses.com ~all");

it("offers safe SPF merges only and preserves the published fallback", () => {
  expect(merge("v=spf1 include:small -all")).toBe("v=spf1 include:small include:amazonses.com -all");
  expect(merge("v=spf1 mx")).toBe("v=spf1 mx include:amazonses.com");
  expect(merge("v=spf1 mx redirect=example.org")).toBe("v=spf1 mx include:amazonses.com redirect=example.org");
  expect(merge("v=spf1 -include:amazonses.com -all")).toBeNull();
  expect(merge("v=spf1 mx\nv=spf1 a")).toBeNull();
});
