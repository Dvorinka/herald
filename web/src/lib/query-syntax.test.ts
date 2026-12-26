// @vitest-environment node
import { describe, expect, it } from "vitest";

import { EMAIL_QUERY_KEYS, paramsToTokens, parseQuery, queryTokenLabel, tokensToParams } from "./query-syntax";

describe("parseQuery", () => {
  it("splits tokens from free text", () => {
    expect(parseQuery("status:bounced to:jordan.lee@example.com invoice", EMAIL_QUERY_KEYS)).toEqual({
      tokens: [
        { key: "status", value: "bounced" },
        { key: "to", value: "jordan.lee@example.com" },
      ],
      text: "invoice",
    });
  });

  it("keeps quoted values together", () => {
    expect(parseQuery('subject:"invoice overdue" tag:invoice=INV-1', EMAIL_QUERY_KEYS)).toEqual({
      tokens: [
        { key: "subject", value: "invoice overdue" },
        { key: "tag", value: "invoice=INV-1" },
      ],
      text: "",
    });
  });

  it("leaves unknown keys and empty values as free text", () => {
    expect(parseQuery("color:gules subject: hello", EMAIL_QUERY_KEYS)).toEqual({
      tokens: [],
      text: "color:gules subject: hello",
    });
  });

  it("round-trips through params, last value per key wins", () => {
    const { tokens } = parseQuery("domain:a.example domain:b.example provider:ses", EMAIL_QUERY_KEYS);
    const params = tokensToParams(tokens);
    expect(params.get("domain")).toBe("b.example");
    expect(paramsToTokens(params, EMAIL_QUERY_KEYS)).toEqual([
      { key: "domain", value: "b.example" },
      { key: "provider", value: "ses" },
    ]);
  });

  it("parses the underscore API-key filter token", () => {
    const { tokens } = parseQuery("api_key_id:key_7Hq2mPx4K9 status:delivered", EMAIL_QUERY_KEYS);
    expect(tokens).toEqual([
      { key: "api_key_id", value: "key_7Hq2mPx4K9" },
      { key: "status", value: "delivered" },
    ]);
    expect(paramsToTokens(tokensToParams(tokens), EMAIL_QUERY_KEYS)).toEqual([
      { key: "status", value: "delivered" },
      { key: "api_key_id", value: "key_7Hq2mPx4K9" },
    ]);
  });

  it("quotes labels whose value contains a space", () => {
    expect(queryTokenLabel({ key: "subject", value: "invoice overdue" })).toBe('subject:"invoice overdue"');
    expect(queryTokenLabel({ key: "status", value: "bounced" })).toBe("status:bounced");
  });
});
