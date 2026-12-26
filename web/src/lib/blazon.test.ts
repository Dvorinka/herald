// @vitest-environment node
import { describe, expect, it } from "vitest";

import { blazonFor, nameHash } from "./blazon";

describe("blazonFor", () => {
  it("is deterministic", () => {
    expect(blazonFor("Acme Billing")).toEqual(blazonFor("Acme Billing"));
    expect(nameHash("Northwind")).toBe(nameHash("Northwind"));
  });
  it("gives the sample projects different arms", () => {
    const names = ["Acme Billing", "Northwind", "Globex Mail", "Vandelay"];
    const divisions = new Set(names.map((n) => blazonFor(n).division));
    expect(divisions.size).toBe(names.length);
  });
});
