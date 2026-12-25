// @vitest-environment node
import { describe, expect, it } from "vitest";

import { buildCallField, callAt, paintCall } from "./dither";

describe("the call", () => {
  const f = buildCallField(120, 60, { ox: 20, oy: 30, cell: 3 });

  it("sizes the field in cells", () => {
    expect(f.cols).toBe(40);
    expect(f.rows).toBe(20);
  });

  it("is silent behind the bell and before it sounds", () => {
    expect(f.k[10 * f.cols + 0]).toBe(0);
    for (let i = 0; i < f.cols * f.rows; i++) expect(callAt(f, i, 0, 0)).toBe(0);
  });

  it("paints only the ink colour, and some of it once sounded", () => {
    const out = new Uint32Array(120 * 60);
    paintCall(f, out, 120, 0xff111111, 0, 1);
    const lit = out.filter((p) => p !== 0);
    expect(lit.length).toBeGreaterThan(0);
    expect(new Set(lit)).toEqual(new Set([0xff111111]));
  });
});
