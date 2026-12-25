import { describe, expect, it } from "vitest";

import type { Schemas } from "@/api/client";

import { ADVISOR_IDS, selfHostingAdvice } from "./advisor";
import { deliveryLatency, formatLatency } from "@/components/live-ops-pulse";
import { cs } from "./messages-cs";

const POSTURE_IDS = ["database", "storage", "auth", "outbound_mail", "inbound_mail", "sms", "push", "voice", "observability", "network_helpers"];

const email = (id: string, created: string, last: string | null, status: Schemas["EmailSummary"]["status"] = "delivered"): Schemas["EmailSummary"] => ({
  id,
  status,
  mode: "live",
  from: "a@example.test",
  to: ["b@example.test"],
  subject: "x",
  tags: {},
  created_at: created,
  last_event_at: last,
});

describe("self-hosting advisor", () => {
  it("covers every posture subsystem with actionable steps and Czech translations", () => {
    expect([...ADVISOR_IDS].toSorted()).toEqual([...POSTURE_IDS].toSorted());
    for (const id of POSTURE_IDS) {
      const advice = selfHostingAdvice(id);
      expect(advice.steps.length).toBeGreaterThanOrEqual(2);
      for (const step of advice.steps) {
        expect(Object.hasOwn(cs, step), `missing Czech translation for advisor step: ${step}`).toBe(true);
      }
    }
    expect(selfHostingAdvice("unknown").steps).toHaveLength(1);
  });
});

describe("delivery latency", () => {
  it("computes median and p95 over delivered emails", () => {
    const emails = [
      email("em_1", "2026-12-25T10:00:00Z", "2026-12-25T10:00:01Z"),
      email("em_2", "2026-12-25T10:00:00Z", "2026-12-25T10:00:03Z"),
      email("em_3", "2026-12-25T10:00:00Z", "2026-12-25T10:00:10Z"),
      email("em_4", "2026-12-25T10:00:00Z", null),
      email("em_5", "2026-12-25T10:00:00Z", "2026-12-25T10:00:01Z", "failed"),
    ];
    expect(deliveryLatency(emails)).toEqual({ medianMs: 3000, p95Ms: 10000, count: 3 });
    expect(deliveryLatency([])).toBeNull();
  });

  it("formats milliseconds, seconds and minutes cleanly", () => {
    expect(formatLatency(420)).toBe("420 ms");
    expect(formatLatency(1500)).toBe("1.5 s");
    expect(formatLatency(90_000)).toBe("1 m 30 s");
  });
});
