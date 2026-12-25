// @vitest-environment node
import { describe, expect, it } from "vitest";

import { splitArrivals } from "./arrivals";

const rows = [
  { id: "c", at: "2026-12-08T12:00:02Z" },
  { id: "b", at: "2026-12-08T12:00:01Z" },
  { id: "a", at: "2026-12-08T12:00:00Z" },
];

describe("splitArrivals", () => {
  it("shows every row while no baseline is set", () => {
    const { fresh, shown } = splitArrivals(rows, (r) => r.at, null);
    expect(fresh).toEqual([]);
    expect(shown.map((r) => r.id)).toEqual(["c", "b", "a"]);
  });

  it("holds rows newer than since and shows the rest, in order", () => {
    const { fresh, shown } = splitArrivals(rows, (r) => r.at, "2026-12-08T12:00:00Z");
    expect(fresh.map((r) => r.id)).toEqual(["c", "b"]);
    expect(shown.map((r) => r.id)).toEqual(["a"]);
  });

  it("counts a row exactly at since as shown, not fresh", () => {
    const { fresh, shown } = splitArrivals(rows, (r) => r.at, "2026-12-08T12:00:02Z");
    expect(fresh).toEqual([]);
    expect(shown).toHaveLength(3);
  });

  it("handles an empty list", () => {
    expect(splitArrivals([], (r: { at: string }) => r.at, "2026-12-08T12:00:00Z")).toEqual({ fresh: [], shown: [] });
  });
});
