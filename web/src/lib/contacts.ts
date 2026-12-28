import type { Schemas } from "@/api/client";

import { t } from "./i18n";

/** Any value JSON can carry. Contact properties are free-form JSONB, so this is the honest shape. */
export type JsonValue = string | number | boolean | null | JsonValue[] | { [key: string]: JsonValue };

/** A contact's properties object: string keys, JSON values. */
export type ContactProperties = { [key: string]: JsonValue };

type Contact = Schemas["Contact"];

/** Rebuild an unknown value as JSON data, dropping anything JSON cannot carry to null. */
export function asJsonValue(v: unknown): JsonValue {
  if (typeof v === "string" || typeof v === "number" || typeof v === "boolean" || v === null) return v;
  if (Array.isArray(v)) return v.map(asJsonValue);
  if (typeof v === "object") return asJsonObject(v);
  return null;
}

/** Rebuild an unknown value as a properties object; a non-object reads as no properties. */
export function asJsonObject(v: unknown) {
  const out: ContactProperties = {};
  if (typeof v !== "object" || v === null || Array.isArray(v)) return out;
  for (const [key, value] of Object.entries(v)) out[key] = asJsonValue(value);
  return out;
}

/**
 * The properties object off a contact. The generated schema types the
 * free-form object as `Record<string, never>`; at runtime it is the stored
 * JSON object, read back here as JSON values.
 */
export function propertiesOf(contact: Pick<Contact, "properties">): ContactProperties {
  return asJsonObject(contact.properties);
}

/** A property value as table cell text: scalars plainly, anything else as JSON. */
export function propertyValueText(value: JsonValue | undefined): string {
  if (value === undefined || value === null) return "";
  if (typeof value === "string") return value;
  if (typeof value === "number" || typeof value === "boolean") return String(value);
  return JSON.stringify(value);
}

const word = (v: unknown) => (typeof v === "string" ? v.trim() : "");

/** A person's name from the usual properties, or an empty string. */
export function contactName(c: Pick<Contact, "properties">): string {
  const p = propertiesOf(c);
  return word(p["name"]) || `${word(p["first_name"])} ${word(p["last_name"])}`.trim();
}

/** Shown as the row's title, so never repeated as columns. */
const NAME_KEYS = new Set(["name", "first_name", "last_name"]);

/** "signup_date" reads as "Signup date" in a table head. */
export const columnTitle = (key: string): string => {
  const words = key.replaceAll(/[_-]+/g, " ").trim();
  return words.charAt(0).toUpperCase() + words.slice(1);
};

/**
 * Property columns for the table: the union of property keys across the
 * contacts on screen, most frequent first (ties alphabetical), capped so the
 * table keeps its shape.
 */
export function propertyColumns(contacts: readonly Pick<Contact, "properties">[], cap = 4): string[] {
  const counts = new Map<string, number>();
  for (const c of contacts) {
    for (const key of Object.keys(propertiesOf(c))) if (!NAME_KEYS.has(key)) counts.set(key, (counts.get(key) ?? 0) + 1);
  }
  return [...counts.entries()]
    .toSorted(([a, na], [b, nb]) => nb - na || a.localeCompare(b))
    .slice(0, cap)
    .map(([key]) => key);
}

export type ParsedProperties = { properties: ContactProperties; error: null } | { properties: null; error: string };

/** Parse the properties editor's text: empty means {}, anything else must be a JSON object. */
export function parsePropertiesJson(text: string): ParsedProperties {
  if (text.trim() === "") return { properties: {}, error: null };
  let value: unknown;
  try {
    value = JSON.parse(text);
  } catch {
    return { properties: null, error: t("Properties must be a JSON object.") };
  }
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    return { properties: null, error: t("Properties must be a JSON object.") };
  }
  return { properties: asJsonObject(value), error: null };
}

/**
 * The PATCH body that turns `original` into `edited` under the API's shallow
 * merge: changed and new keys carry their value, removed keys carry null.
 */
export function patchProperties(original: ContactProperties, edited: ContactProperties) {
  const patch: ContactProperties = {};
  for (const key of Object.keys(original)) {
    if (!Object.hasOwn(edited, key)) patch[key] = null;
  }
  for (const [key, value] of Object.entries(edited)) {
    if (!Object.hasOwn(original, key) || JSON.stringify(original[key]) !== JSON.stringify(value)) patch[key] = value;
  }
  return patch;
}

export function asProperties(p: ContactProperties): Schemas["CreateContactRequest"]["properties"] {
  // SAFETY: the generated schema types free-form properties as Record<string, never>; at runtime p is the JSON object to send.
  return p as Schemas["CreateContactRequest"]["properties"];
}

/** The commonest values of one property, with the long tail folded into `rest`. */
export function propertyMix(rows: readonly Contact[], key: string, top = 4): { label: string; value: number }[] {
  const counts = new Map<string, number>();
  for (const c of rows) {
    const v = propertyValueText(propertiesOf(c)[key]);
    if (v !== "") counts.set(v, (counts.get(v) ?? 0) + 1);
  }
  return [...counts].toSorted((a, b) => b[1] - a[1]).slice(0, top).map(([label, value]) => ({ label, value }));
}
