// @vitest-environment node
import { describe, expect, it } from "vitest";

import { routeForId } from "../src/shell/nav";

import { broadcastAudience, broadcastOut, fanOut, matchesSegment, segmentMatches, stores } from "./data";

const acme = stores.get("acme-billing");
if (!acme) throw new Error("mock store missing");

const contact = (email: string) => {
  const c = acme.contacts.find((x) => x.email_address === email);
  if (!c) throw new Error(`${email} missing`);
  return c;
};

describe("matchesSegment", () => {
  it("matches email_contains case-insensitively", () => {
    expect(matchesSegment(acme, contact("jordan.lee@example.com"), { email_contains: "EXAMPLE.COM" })).toBe(true);
    expect(matchesSegment(acme, contact("morgan.diaz@example.net"), { email_contains: "EXAMPLE.COM" })).toBe(false);
  });

  it("matches property equals and exists", () => {
    const pro = { properties: { plan: { equals: "pro" } } };
    expect(matchesSegment(acme, contact("quinn.harper@example.net"), pro)).toBe(true);
    expect(matchesSegment(acme, contact("morgan.diaz@example.net"), pro)).toBe(false);
    expect(matchesSegment(acme, contact("rowan.price@example.org"), { properties: { company: { exists: true } } })).toBe(true);
    expect(matchesSegment(acme, contact("rowan.price@example.org"), { properties: { first_name: { exists: true } } })).toBe(false);
    expect(matchesSegment(acme, contact("rowan.price@example.org"), { properties: { first_name: { exists: false } } })).toBe(true);
  });

  it("requires an explicit subscription row for the topic status", () => {
    const topic = acme.topics.find((t) => t.name === "Product news");
    if (!topic) throw new Error("topic missing");
    const subscribed = { topic: { topic_id: topic.id, status: "subscribed" as const } };
    const unsubscribed = { topic: { topic_id: topic.id, status: "unsubscribed" as const } };
    expect(matchesSegment(acme, contact("jamie.patel@example.com"), subscribed)).toBe(true);
    expect(matchesSegment(acme, contact("alex.kim@example.org"), unsubscribed)).toBe(true);
    // taylor.brooks has no row at all: neither status matches her.
    expect(matchesSegment(acme, contact("taylor.brooks@example.org"), subscribed)).toBe(false);
    expect(matchesSegment(acme, contact("taylor.brooks@example.org"), unsubscribed)).toBe(false);
    expect(segmentMatches(acme, subscribed).map((c) => c.email_address)).toContain("sky.martin@example.com");
  });

  it("matches event conditions directly on the contact, bounded by within_days", () => {
    // The contacts-screen seed records a contact.created event for its six
    // contacts (jordan's 20 days ago); audience-only contacts have none.
    expect(matchesSegment(acme, contact("jordan.lee@example.com"), { event: { type: "contact.created" } })).toBe(true);
    expect(matchesSegment(acme, contact("jordan.lee@example.com"), { event: { type: "contact.created", within_days: 30 } })).toBe(true);
    expect(matchesSegment(acme, contact("jordan.lee@example.com"), { event: { type: "contact.created", within_days: 1 } })).toBe(false);
    expect(matchesSegment(acme, contact("sky.martin@example.com"), { event: { type: "contact.created" } })).toBe(false);
    expect(matchesSegment(acme, contact("jordan.lee@example.com"), { event: { type: "contact.unsubscribed" } })).toBe(false);
  });

  it("counts the seeded Pro plan segment from live contacts", () => {
    const seg = acme.segments.find((s) => s.name === "Pro plan");
    if (!seg) throw new Error("segment missing");
    expect(segmentMatches(acme, seg.definition)).toHaveLength(5);
  });
});

describe("broadcasts", () => {
  it("derives stats for the seeded completed broadcast from its sends", () => {
    const done = acme.broadcasts.find((b) => b.id === "bc_2xK9fQ7mRw4k");
    if (!done) throw new Error("seeded broadcast missing");
    const out = broadcastOut(acme, done);
    // Product-news subscribers: jordan (suppressed) and casey (suppressed) are recorded without emails,
    // rowan (no first_name) fails the render, and the other four get real emails.
    expect(out.recipient_count).toBe(7);
    expect(out.suppressed_count).toBe(2);
    expect(out.failed_count).toBe(1);
    expect(out.bounced_count).toBe(1);
    expect(out.complained_count).toBe(1);
    expect(out.sent_count + out.delivered_count + out.pending_count).toBe(2);
    // No recipient of the completed broadcast holds an unsubscribed row, and
    // the mock records no opens or clicks for its sends.
    expect(out.unsubscribed_count).toBe(0);
    expect(out.opened_count).toBe(0);
    expect(out.clicked_count).toBe(0);
  });

  it("intersects segment and topic audiences", () => {
    const pro = acme.segments.find((s) => s.name === "Pro plan");
    const topic = acme.topics.find((t) => t.name === "Product news");
    if (!pro || !topic) throw new Error("fixtures missing");
    const emails = broadcastAudience(acme, pro.id, topic.id).map((c) => c.email_address).toSorted();
    expect(emails).toEqual(["jamie.patel@example.com", "jordan.lee@example.com", "quinn.harper@example.net", "sky.martin@example.com"]);
  });

  it("fans out a draft on start without duplicating sends", () => {
    const draft = acme.broadcasts.find((b) => b.status === "draft");
    if (!draft) throw new Error("draft missing");
    fanOut(acme, draft);
    const first = broadcastOut(acme, draft);
    expect(first.recipient_count).toBeGreaterThan(0);
    // alex.kim is in the Pro audience and holds an explicit unsubscribed row.
    expect(first.unsubscribed_count).toBe(1);
    fanOut(acme, draft);
    expect(broadcastOut(acme, draft).recipient_count).toBe(first.recipient_count);
  });
});

describe("routeForId", () => {
  it("routes audience ids to their screens", () => {
    expect(routeForId("bc_2xK9fQ7mRw4k")).toBe("broadcasts/bc_2xK9fQ7mRw4k");
    expect(routeForId("trg_2xK9fQ7mRw4k")).toBe("triggers/trg_2xK9fQ7mRw4k");
    expect(routeForId("sg_2xK9fQ7mRw4k")).toBe("segments/sg_2xK9fQ7mRw4k");
    expect(routeForId("top_2xK9fQ7mRw4k")).toBe("segments?tab=topics");
  });
});
