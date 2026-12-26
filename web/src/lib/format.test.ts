// @vitest-environment node
import { describe, expect, it } from "vitest";

import { formatBytes, formatCountdown, formatDateTime, formatFacetCount, formatPercent, formatRelative, formatRetention, formatTime, setDisplayTimeZone } from "./format";

const now = Date.parse("2026-12-08T17:00:00Z");
const at = (seconds: number) => new Date(now + seconds * 1000).toISOString();

describe("formatRelative", () => {
  it("reads in short units, past and future", () => {
    expect(formatRelative(at(-3), now)).toBe("just now");
    expect(formatRelative(at(-40), now)).toBe("40 s ago");
    expect(formatRelative(at(-125), now)).toBe("2 min ago");
    expect(formatRelative(at(-(2 * 3600 + 59)), now)).toBe("2 h ago");
    expect(formatRelative(at(-3 * 86400), now)).toBe("3 d ago");
    expect(formatRelative(at(90), now)).toBe("in 1 min");
  });
  it("falls back to a date after a week", () => {
    expect(formatRelative(at(-9 * 86400), now)).toBe("Nov 29");
  });
});

describe("formatCountdown", () => {
  it("keeps the two largest units", () => {
    expect(formatCountdown(at(4 * 86400 + 21 * 3600 + 120), now)).toBe("4d 21h");
    expect(formatCountdown(at(3 * 3600 + 12 * 60), now)).toBe("3h 12m");
    expect(formatCountdown(at(-30), now)).toBe("0m");
  });
});

describe("formatPercent", () => {
  it("shows enough digits for a non-zero rate", () => {
    expect(formatPercent(0)).toBe("0");
    expect(formatPercent(0.0002)).toBe("0.02");
    expect(formatPercent(0.0112)).toBe("1.1");
    expect(formatPercent(0.905)).toBe("90.5");
    expect(formatPercent(0.5)).toBe("50");
  });
});

describe("formatFacetCount", () => {
  it("is exact up to 10,000 and capped past that", () => {
    expect(formatFacetCount(0)).toBe("0");
    expect(formatFacetCount(42)).toBe("42");
    expect(formatFacetCount(10000)).toBe("10,000");
    expect(formatFacetCount(10001)).toBe("10,000+");
  });
});

describe("formatRetention", () => {
  it("reads the window while the body is stored, Removed after the sweep", () => {
    expect(formatRetention(30, true)).toBe("30 days");
    expect(formatRetention(1, true)).toBe("1 day");
    expect(formatRetention(0, true)).toBe("0 days");
    expect(formatRetention(30, false)).toBe("Removed");
    expect(formatRetention(undefined, undefined)).toBe("—");
  });
});

describe("display time zone preference", () => {
  it("renders absolute times in the preferred zone and clears with empty", () => {
    const iso = "2026-12-08T17:00:00Z";
    setDisplayTimeZone("America/New_York");
    expect(formatTime(iso)).toBe("12:00:00");
    expect(formatDateTime(iso)).toContain("12:00");
    setDisplayTimeZone("UTC");
    expect(formatTime(iso)).toBe("17:00:00");
    setDisplayTimeZone("");
  });
});

describe("formatBytes", () => {
  it("picks the unit", () => {
    expect(formatBytes(512)).toBe("512 B");
    expect(formatBytes(1536)).toBe("1.5 KB");
    expect(formatBytes(3 * 1024 * 1024)).toBe("3.0 MB");
  });
});
