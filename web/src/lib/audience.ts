import type { Schemas } from "@/api/client";

import { t, tn } from "./i18n";

export type SegmentDefinition = Schemas["SegmentDefinition"];
export type PropertyOp = "equals" | "exists" | "not-exists";

export interface PropertyRow {
  key: string;
  op: PropertyOp;
  /** Raw text for equals; parsed to JSON on build. */
  value: string;
}

export interface SegmentRows {
  emailContains: string;
  properties: PropertyRow[];
  topicId: string;
  topicStatus: Schemas["SubscriptionStatus"];
  /** Event type the contact must have (directly, or on an email to them); blank matches any. */
  eventType: string;
  /** Optional recency bound in days for the event condition, as typed text. */
  eventWithinDays: string;
}

export const emptyRows = (): SegmentRows => ({ emailContains: "", properties: [], topicId: "", topicStatus: "subscribed", eventType: "", eventWithinDays: "" });

/** "true"/"false" and numbers become JSON values; anything else stays a string. */
export function parseEqualsValue(raw: string) {
  const v = raw.trim();
  if (v === "true") return true;
  if (v === "false") return false;
  if (v !== "" && Number.isFinite(Number(v))) return Number(v);
  return v;
}

/** The inverse for editing: JSON values back to the text the builder showed. */
export function equalsText(value: unknown): string {
  return typeof value === "string" ? value : JSON.stringify(value);
}

export function rowsToDefinition(rows: SegmentRows): SegmentDefinition {
  const def: SegmentDefinition = {};
  if (rows.emailContains.trim() !== "") def.email_contains = rows.emailContains.trim();
  const properties: NonNullable<SegmentDefinition["properties"]> = {};
  for (const row of rows.properties) {
    const key = row.key.trim();
    if (key === "") continue;
    if (row.op === "equals") {
      if (row.value.trim() === "") continue;
      properties[key] = { equals: parseEqualsValue(row.value) };
    } else {
      properties[key] = { exists: row.op === "exists" };
    }
  }
  if (Object.keys(properties).length > 0) def.properties = properties;
  if (rows.topicId !== "") def.topic = { topic_id: rows.topicId, status: rows.topicStatus };
  if (rows.eventType.trim() !== "") {
    const days = Number(rows.eventWithinDays.trim());
    def.event =
      rows.eventWithinDays.trim() !== "" && Number.isInteger(days)
        ? { type: rows.eventType.trim(), within_days: days }
        : { type: rows.eventType.trim() };
  }
  return def;
}

export function definitionToRows(def: SegmentDefinition): SegmentRows {
  const properties: PropertyRow[] = Object.entries(def.properties ?? {}).map(([key, cond]): PropertyRow =>
    "equals" in cond && cond.equals !== undefined
      ? { key, op: "equals", value: equalsText(cond.equals) }
      : { key, op: cond.exists ? "exists" : "not-exists", value: "" },
  );
  return {
    emailContains: def.email_contains ?? "",
    properties,
    topicId: def.topic?.topic_id ?? "",
    topicStatus: def.topic?.status ?? "subscribed",
    eventType: def.event?.type ?? "",
    eventWithinDays: def.event?.within_days !== undefined ? String(def.event.within_days) : "",
  };
}

/** A one-line account of a definition for lists: "plan equals pro · topic Product news is subscribed". */
export function summarizeDefinition(def: SegmentDefinition, topicName: (id: string) => string): string {
  const parts: string[] = [];
  if (def.email_contains) parts.push(t('email contains "{value}"', { value: def.email_contains }));
  for (const [key, cond] of Object.entries(def.properties ?? {})) {
    if ("equals" in cond && cond.equals !== undefined) parts.push(t("{key} equals {value}", { key, value: equalsText(cond.equals) }));
    else parts.push(cond.exists ? t("{key} exists", { key }) : t("{key} does not exist", { key }));
  }
  if (def.topic) parts.push(t("topic {name} is {status}", { name: topicName(def.topic.topic_id), status: def.topic.status }));
  if (def.event) parts.push(def.event.within_days !== undefined ? tn(def.event.within_days, "event {type} in the last {count} day", { type: def.event.type }) : t("event {type}", { type: def.event.type }));
  return parts.length > 0 ? parts.join(" · ") : t("Every contact");
}

export interface FilterRow {
  key: string;
  value: string;
}

/** Trigger filters are event-property equality, so values go through the same text parsing. */
export function filterRowsToObject(rows: FilterRow[]) {
  return Object.fromEntries(
    rows.flatMap((row) => {
      const key = row.key.trim();
      return key === "" || row.value.trim() === "" ? [] : [[key, parseEqualsValue(row.value)] as const];
    }),
  );
}

export function filterObjectToRows(filter: Schemas["Trigger"]["filter"]): FilterRow[] {
  if (!filter || typeof filter !== "object") return [];
  return Object.entries(filter).map(([key, value]) => ({ key, value: equalsText(value) }));
}

const DAY = 86_400;

/** 0 -> "immediately", 3600 -> "1 h", 90000 -> "1 d 1 h". */
export function formatDelay(seconds: number): string {
  if (seconds <= 0) return t("immediately");
  const d = Math.floor(seconds / DAY);
  const h = Math.floor((seconds % DAY) / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  if (d > 0) return h > 0 ? `${d} d ${h} h` : `${d} d`;
  if (h > 0) return m > 0 ? `${h} h ${m} min` : `${h} h`;
  return m > 0 ? `${m} min` : `${seconds} s`;
}
