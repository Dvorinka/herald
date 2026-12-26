// @vitest-environment node
import { describe, expect, it } from "vitest";

import {
  definitionToRows,
  equalsText,
  filterObjectToRows,
  filterRowsToObject,
  formatDelay,
  parseEqualsValue,
  rowsToDefinition,
  summarizeDefinition,
  type SegmentRows,
} from "./audience";

describe("parseEqualsValue", () => {
  it("reads booleans and numbers as JSON, everything else as text", () => {
    expect(parseEqualsValue("true")).toBe(true);
    expect(parseEqualsValue("false")).toBe(false);
    expect(parseEqualsValue("42")).toBe(42);
    expect(parseEqualsValue("2.5")).toBe(2.5);
    expect(parseEqualsValue("pro")).toBe("pro");
    expect(equalsText(true)).toBe("true");
    expect(equalsText(42)).toBe("42");
    expect(equalsText("pro")).toBe("pro");
  });
});

describe("segment rows round trip", () => {
  const rows: SegmentRows = {
    emailContains: "Example.COM",
    properties: [
      { key: "plan", op: "equals", value: "pro" },
      { key: "region", op: "exists", value: "" },
      { key: "company", op: "not-exists", value: "" },
      { key: "seats", op: "equals", value: "12" },
      { key: " ", op: "equals", value: "ignored" },
      { key: "empty", op: "equals", value: " " },
    ],
    topicId: "top_1",
    topicStatus: "unsubscribed",
    eventType: "email.opened",
    eventWithinDays: "30",
  };

  it("builds a definition with only the filled conditions", () => {
    expect(rowsToDefinition(rows)).toEqual({
      email_contains: "Example.COM",
      properties: {
        plan: { equals: "pro" },
        region: { exists: true },
        company: { exists: false },
        seats: { equals: 12 },
      },
      topic: { topic_id: "top_1", status: "unsubscribed" },
      event: { type: "email.opened", within_days: 30 },
    });
  });

  it("reads a definition back into rows", () => {
    const back = definitionToRows(rowsToDefinition(rows));
    expect(back.emailContains).toBe("Example.COM");
    expect(back.topicId).toBe("top_1");
    expect(back.topicStatus).toBe("unsubscribed");
    expect(back.eventType).toBe("email.opened");
    expect(back.eventWithinDays).toBe("30");
    expect(back.properties).toEqual([
      { key: "plan", op: "equals", value: "pro" },
      { key: "region", op: "exists", value: "" },
      { key: "company", op: "not-exists", value: "" },
      { key: "seats", op: "equals", value: "12" },
    ]);
  });

  it("summarizes an empty definition as every contact", () => {
    expect(summarizeDefinition({}, () => "unused")).toBe("Every contact");
    expect(summarizeDefinition(rowsToDefinition(rows), () => "Product news")).toContain("topic Product news is unsubscribed");
    expect(summarizeDefinition(rowsToDefinition(rows), () => "Product news")).toContain("event email.opened in the last 30 days");
  });
});

describe("trigger filter rows", () => {
  it("builds an equality object and reads it back", () => {
    const filter = filterRowsToObject([
      { key: "plan", value: "pro" },
      { key: "amount", value: "0" },
      { key: " ", value: "ignored" },
    ]);
    expect(filter).toEqual({ plan: "pro", amount: 0 });
    // SAFETY: the generated Trigger.filter is Record<string, never>; the fixture builds the same plain object.
    const rows = filterObjectToRows(filter as never);
    expect(rows).toEqual([
      { key: "plan", value: "pro" },
      { key: "amount", value: "0" },
    ]);
  });
});

describe("formatDelay", () => {
  it("formats the ranges the builder offers", () => {
    expect(formatDelay(0)).toBe("immediately");
    expect(formatDelay(900)).toBe("15 min");
    expect(formatDelay(3600)).toBe("1 h");
    expect(formatDelay(5400)).toBe("1 h 30 min");
    expect(formatDelay(86_400)).toBe("1 d");
    expect(formatDelay(90_000)).toBe("1 d 1 h");
  });
});
