import { describe, expect, it } from "vitest";

import type { Schemas } from "@/api/client";

import { parseSuppressionCsv, previewSuppressionImport, suppressionsToCsv } from "./suppression-import";

describe("parseSuppressionCsv", () => {
  it("reads a header row in any column order and normalizes targets", () => {
    const rows = parseSuppressionCsv(
      [
        "reason,domain,address,type,notes",
        '"hard bounce, 550",,Jordan <JORDAN@Example.COM>,bounce,first',
        "gone,Inactive.Example,,manual,",
      ].join("\n"),
    );
    expect(rows).toHaveLength(2);
    expect(rows[0]).toMatchObject({
      line: 2,
      error: null,
      target: "a:jordan@example.com",
      entry: { address: "jordan@example.com", type: "bounce", reason: "hard bounce, 550", notes: "first" },
    });
    expect(rows[1]).toMatchObject({
      line: 3,
      target: "d:inactive.example",
      entry: { domain: "inactive.example", type: "manual", reason: "gone" },
    });
  });

  it("reads headerless target rows, @ deciding address vs domain", () => {
    const rows = parseSuppressionCsv("one@example.com\nmail.example.net\n\ntwo@example.com,bounce");
    expect(rows.map((r) => r.target)).toEqual(["a:one@example.com", "d:mail.example.net", "a:two@example.com"]);
    expect(rows[0]?.entry).toEqual({ address: "one@example.com", type: "manual", reason: "Imported from CSV" });
    expect(rows[2]?.entry?.type).toBe("bounce");
    // Blank lines do not become rows or shift the line numbers of real ones.
    expect(rows.map((r) => r.line)).toEqual([1, 2, 4]);
  });

  it("rejects rows the API would reject, with the row's line", () => {
    const rows = parseSuppressionCsv(
      ["address,type,reason", "not-an-address,manual,x", "ok@example.com,unknown,x", ",manual,x"].join("\n"),
    );
    expect(rows.map((r) => r.error)).toEqual([
      "address must be a valid email address.",
      "type must be bounce, complaint or manual.",
      "Give exactly one of address or domain.",
    ]);
    expect(rows.every((r) => r.entry === null)).toBe(true);
  });

  it("rejects a row carrying both an address and a domain", () => {
    const rows = parseSuppressionCsv("address,domain,reason\na@example.com,example.com,x");
    expect(rows[0]?.error).toBe("Give exactly one of address or domain.");
  });
});

describe("previewSuppressionImport", () => {
  const existing: Pick<Schemas["Suppression"], "address" | "domain">[] = [
    { address: "jordan.lee@example.com", domain: null },
  ];

  it("counts rows to add, already suppressed, repeated in the file, and rejected", () => {
    const rows = parseSuppressionCsv(
      [
        "address,type,reason",
        "jordan.lee@example.com,bounce,already",
        "new@example.com,manual,fresh",
        "NEW@example.com,manual,same batch again",
        "broken,manual,nope",
      ].join("\n"),
    );
    const preview = previewSuppressionImport(rows, existing);
    expect(preview.total).toBe(4);
    expect(preview.toAdd.map((r) => r.target)).toEqual(["a:new@example.com"]);
    expect(preview.skipped).toBe(2);
    expect(preview.invalid.map((r) => r.line)).toEqual([5]);
  });
});

describe("suppressionsToCsv", () => {
  it("writes a header row and quotes cells that need it", () => {
    const csv = suppressionsToCsv([
      {
        id: "sup_1",
        type: "bounce",
        address: "a@example.com",
        domain: null,
        reason: 'said "no", loudly',
        notes: null,
        created_at: "2026-12-01T00:00:00Z",
      },
    ]);
    expect(csv).toBe(
      'address,domain,type,reason,notes,created_at\na@example.com,,bounce,"said ""no"", loudly",,2026-12-01T00:00:00Z\n',
    );
  });
});
