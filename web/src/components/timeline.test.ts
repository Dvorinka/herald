import { describe, expect, it } from "vitest";

import { formatDelta } from "./timeline";

describe("formatDelta", () => {
  it("shows seconds, then minutes and seconds, then hours", () => {
    expect(formatDelta(0)).toBe("+0 s");
    expect(formatDelta(9_000)).toBe("+9 s");
    expect(formatDelta(120_000)).toBe("+2 m 0 s");
    expect(formatDelta(3_720_000)).toBe("+1 h 2 m");
  });

  it("never goes negative", () => {
    expect(formatDelta(-5_000)).toBe("+0 s");
  });
});
