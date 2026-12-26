// @vitest-environment node
import { describe, expect, it } from "vitest";

import { buildLineOffsets, visibleLineRange } from "./raw-window";

describe("buildLineOffsets", () => {
  it("spaces unmeasured lines by the estimate and ends at the total height", () => {
    const offsets = buildLineOffsets(4, 21);
    expect(Array.from(offsets)).toEqual([0, 21, 42, 63, 84]);
  });

  it("uses measured heights where available", () => {
    const offsets = buildLineOffsets(4, 20, new Map([[1, 55], [3, 30]]));
    expect(Array.from(offsets)).toEqual([0, 20, 75, 95, 125]);
  });

  it("handles empty documents and bad estimates", () => {
    expect(Array.from(buildLineOffsets(0, 21))).toEqual([0]);
    expect(Array.from(buildLineOffsets(2, 0))).toEqual([0, 1, 2]);
  });
});

describe("visibleLineRange", () => {
  const offsets = buildLineOffsets(10_000, 21);

  it("covers the viewport plus overscan near the top", () => {
    expect(visibleLineRange(offsets, 0, 210, 2)).toEqual({ start: 0, end: 12 });
  });

  it("tracks the middle of a very large document without scanning it", () => {
    const range = visibleLineRange(offsets, 21_000, 210, 3);
    expect(range.start).toBe(997);
    expect(range.end).toBe(1013);
  });

  it("clamps at the end and handles an empty document", () => {
    expect(visibleLineRange(offsets, 1_000_000, 210, 5)).toEqual({ start: 9_994, end: 10_000 });
    expect(visibleLineRange(buildLineOffsets(0, 21), 0, 500)).toEqual({ start: 0, end: 0 });
    expect(visibleLineRange(offsets, -50, 0, 0)).toEqual({ start: 0, end: 1 });
  });

  it("uses measured heights for wrapped rows", () => {
    const wrapped = buildLineOffsets(5, 21, new Map([[1, 63], [2, 42]]));
    expect(visibleLineRange(wrapped, 63, 42, 0)).toEqual({ start: 1, end: 3 });
  });
});
