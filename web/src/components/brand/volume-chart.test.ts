// @vitest-environment node
import { describe, expect, it } from "vitest";

import { niceMax, smoothPath } from "./volume-chart";

describe("niceMax", () => {
  it("rounds the axis top up to a clean step", () => {
    expect(niceMax(908)).toBe(1000);
    expect(niceMax(27)).toBe(30);
    expect(niceMax(1200)).toBe(1500);
    expect(niceMax(0)).toBe(10);
  });
});

describe("smoothPath", () => {
  it("draws one curve per gap and never dips below the floor", () => {
    expect(smoothPath([])).toBe("");
    const d = smoothPath([[0, 50], [10, 100], [20, 0]]);
    expect(d.startsWith("M0 50")).toBe(true);
    expect(d.match(/ C/g)).toHaveLength(2);
    const ys = [...d.matchAll(/(-?\d+\.\d+) (-?\d+\.\d+)/g)].map((m) => Number(m[2]));
    expect(Math.max(...ys)).toBeLessThanOrEqual(100);
  });
});
