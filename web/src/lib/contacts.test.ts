// @vitest-environment node
import { describe, expect, it } from "vitest";

import type { Schemas } from "@/api/client";

import { columnTitle, contactName, parsePropertiesJson, patchProperties, propertiesOf, propertyColumns, propertyValueText, type ContactProperties } from "./contacts";

// SAFETY: the generated schema types free-form properties as Record<string, never>; these literals are that runtime object.
const contact = (properties: ContactProperties): Schemas["Contact"] => ({
  id: "ct_1",
  email_address: "a@example.com",
  properties: properties as Schemas["Contact"]["properties"],
  created_at: "2026-12-01T00:00:00Z",
  updated_at: "2026-12-01T00:00:00Z",
});

describe("propertiesOf", () => {
  it("reads the stored object back", () => {
    expect(propertiesOf(contact({ plan: "pro" }))).toEqual({ plan: "pro" });
  });
  it("falls back to {} for a non-object", () => {
    // SAFETY: JSON.parse returns any; this test feeds a non-object where the schema promises an object.
    expect(propertiesOf({ properties: JSON.parse('"nope"') as Schemas["Contact"]["properties"] })).toEqual({});
  });
});

describe("propertyColumns", () => {
  it("unions keys most-frequent first, ties alphabetical, capped", () => {
    const cols = propertyColumns(
      [contact({ plan: "pro", name: "A" }), contact({ plan: "free", city: "Prague" }), contact({ name: "B", zip: "1" })],
      3,
    );
    expect(cols).toEqual(["plan", "city", "zip"]);
  });
  it("returns nothing when no contact has properties", () => {
    expect(propertyColumns([contact({})])).toEqual([]);
  });
});

describe("contactName", () => {
  it("prefers the full name, then joins the parts", () => {
    expect(contactName(contact({ name: "Ada Lovelace", first_name: "A" }))).toBe("Ada Lovelace");
    expect(contactName(contact({ first_name: "Ada" }))).toBe("Ada");
    expect(contactName(contact({ plan: "pro" }))).toBe("");
  });
  it("reads property keys as words", () => {
    expect(columnTitle("signup_date")).toBe("Signup date");
  });
});

describe("propertyValueText", () => {
  it("renders scalars plainly and objects as JSON", () => {
    expect(propertyValueText("pro")).toBe("pro");
    expect(propertyValueText(42)).toBe("42");
    expect(propertyValueText(true)).toBe("true");
    expect(propertyValueText(null)).toBe("");
    expect(propertyValueText(undefined)).toBe("");
    expect(propertyValueText({ a: 1 })).toBe('{"a":1}');
  });
});

describe("parsePropertiesJson", () => {
  it("treats blank text as no properties", () => {
    expect(parsePropertiesJson("  ")).toEqual({ properties: {}, error: null });
  });
  it("parses an object", () => {
    expect(parsePropertiesJson('{"plan":"pro"}')).toEqual({ properties: { plan: "pro" }, error: null });
  });
  it("rejects invalid JSON and non-objects", () => {
    expect(parsePropertiesJson("{nope").error).toBe("Properties must be a JSON object.");
    expect(parsePropertiesJson("[1,2]").error).toBe("Properties must be a JSON object.");
    expect(parsePropertiesJson('"x"').error).toBe("Properties must be a JSON object.");
  });
});

describe("patchProperties", () => {
  it("sends changed and new keys, and null for removed keys", () => {
    expect(patchProperties({ a: 1, b: 2, c: 3 }, { a: 1, b: 20, d: 4 })).toEqual({ b: 20, c: null, d: 4 });
  });
  it("is empty when nothing changed", () => {
    expect(patchProperties({ a: [1, 2] }, { a: [1, 2] })).toEqual({});
  });
});
