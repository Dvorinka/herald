// @vitest-environment node
import { describe, expect, it } from "vitest";

import type { Schemas } from "@/api/client";

import { actorLabel, eventWords, formatDelta, lateNotes } from "./timeline";

type Ev = Schemas["Event"];

const ev = (type: Ev["type"], id: string, subject_id = "em_1"): Ev => ({
  id,
  type,
  subject_type: "email",
  subject_id,
  created_at: "2026-12-11T00:00:00Z",
  detail: null,
  response: null,
});

const flow = (...types: Ev["type"][]) => types.map((t, i) => ev(t, `ev_${i}`));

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

describe("lateNotes", () => {

  it("marks delivery arriving after a bounce as late, status stays Bounced", () => {
    const notes = lateNotes(flow("email.queued", "email.attempted", "email.sent", "email.bounced", "email.delivered"));
    expect([...notes.entries()]).toEqual([["ev_4", "Arrived after a final status. Recorded; status stays Bounced."]]);
  });

  it("leaves forward feedback alone: delivered then complained, delivered then bounced", () => {
    expect(lateNotes(flow("email.queued", "email.sent", "email.delivered", "email.complained")).size).toBe(0);
    expect(lateNotes(flow("email.queued", "email.sent", "email.delivered", "email.bounced")).size).toBe(0);
    expect(lateNotes(flow("email.queued", "email.attempted", "email.sent", "email.delivered")).size).toBe(0);
  });

  it("marks a send after failure as late", () => {
    const notes = lateNotes(flow("email.queued", "email.attempted", "email.failed", "email.sent"));
    expect(notes.get("ev_3")).toContain("status stays Failed.");
  });

  it("tracks each subject on its own in a mixed log", () => {
    const notes = lateNotes([
      ev("email.sent", "a1", "em_a"),
      ev("email.bounced", "a2", "em_a"),
      ev("email.sent", "b1", "em_b"),
      ev("email.delivered", "b2", "em_b"),
      ev("email.delivered", "a3", "em_a"),
    ]);
    expect([...notes.keys()]).toEqual(["a3"]);
  });
});

describe("actorLabel", () => {
  it("names the API key, then the user, else nothing", () => {
    expect(actorLabel({ ...ev("email.queued", "ev_0"), actor_api_key_name: "Billing app" })).toBe("by API key Billing app");
    expect(actorLabel({ ...ev("email.queued", "ev_0"), actor_user_name: "Sam Ortiz" })).toBe("by Sam Ortiz");
    expect(actorLabel(ev("email.attempted", "ev_1"))).toBeNull();
  });

  it("falls back to the id when the name is gone", () => {
    expect(actorLabel({ ...ev("email.canceled", "ev_0"), actor_api_key_id: "key_1" })).toBe("by API key key_1");
    expect(actorLabel({ ...ev("email.canceled", "ev_0"), actor_user_id: "usr_1" })).toBe("by usr_1");
  });
});

describe("eventWords", () => {
  it("describes known events in plain words and echoes unknown types", () => {
    expect(eventWords("email.bounced")).toEqual({ summary: "Bounced", status: "bounced" });
    expect(eventWords("future.custom_event")).toEqual({ summary: "future.custom_event", status: "neutral" });
  });
});
