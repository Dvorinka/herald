// @vitest-environment node
import { describe, expect, it } from "vitest";

import { exceptionLayers, niceMax } from "./volume-chart";

describe("niceMax", () => {
  it("rounds the axis top up to a clean step", () => {
    expect(niceMax(908)).toBe(1000);
    expect(niceMax(27)).toBe(30);
    expect(niceMax(1200)).toBe(1500);
    expect(niceMax(0)).toBe(10);
  });
});

describe("exceptionLayers", () => {
  it("puts every kind of exception on one shared scale", () => {
    const b = { start: "2026-01-01T00:00:00Z", sent: 100, delivered: 80, bounced: 10, complained: 2, failed: 3, suppressed: 5, opened: 0, clicked: 0 };
    const { max, layers } = exceptionLayers([b], 12);
    expect(max).toBe(20);
    expect(layers.map((l) => l.values[0])).toEqual([10, 2, 8]);
  });
});
