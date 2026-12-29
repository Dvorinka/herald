import { describe, expect, it } from "vitest";

import { sampleAt, shareCells } from "./cells";

describe("shareCells", () => {
  it("fills every cell and never hides something that happened", () => {
    const cells = shareCells([10_085, 102, 3, 20, 0], 240);
    expect(cells.reduce((a, b) => a + b, 0)).toBe(240);
    expect(cells[2]).toBe(1);
    expect(cells[4]).toBe(0);
  });
  it("is empty when nothing was sent", () => {
    expect(shareCells([0, 0], 240)).toEqual([0, 0]);
  });
});

describe("sampleAt", () => {
  it("meets the values and stays between them", () => {
    expect(sampleAt([10, 20], 0)).toBe(10);
    expect(sampleAt([10, 20], 1)).toBe(20);
    expect(sampleAt([10, 20], 0.5)).toBe(15);
    expect(sampleAt([10, 20], -3)).toBe(10);
    expect(sampleAt([], 1)).toBe(0);
  });
});
