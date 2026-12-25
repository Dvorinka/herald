import type { Schemas } from "@/api/client";

import { t } from "./i18n";
import { normalizeE164 } from "./voice";

export type SuppressionEntry = Schemas["CreateSuppressionRequest"];
export type SuppressionType = Schemas["SuppressionType"];

/** One CSV row, parsed and validated the way the import endpoint validates it. */
export interface ParsedSuppressionRow {
  /** 1-based row number in the file, counting a header row when there is one. */
  line: number;
  /** Normalized suppression to send, or null when the row was rejected. */
  entry: SuppressionEntry | null;
  /** Why the row was rejected; null for a usable row. */
  error: string | null;
  /** Dedup key (`a:<mailbox>` / `d:<domain>`), or "" for a rejected row. */
  target: string;
}

const DOMAIN = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$/;
const TYPES: SuppressionType[] = ["bounce", "complaint", "manual", "sms", "voice"];
const PHONE_TYPES: readonly string[] = ["sms", "voice"];
const HEADER_WORDS = ["address", "domain", "type", "reason", "notes"];

/** Split CSV text into records, honouring quoted fields, "" escapes and CRLF. */
function csvRecords(text: string): string[][] {
  const records: string[][] = [];
  let record: string[] = [];
  let field = "";
  let quoted = false;
  let touched = false;
  const endField = () => {
    record.push(field);
    field = "";
  };
  const endRecord = () => {
    endField();
    records.push(record);
    record = [];
    touched = false;
  };
  for (let i = 0; i < text.length; i++) {
    const ch = text[i] ?? "";
    if (quoted) {
      if (ch === '"') {
        if (text[i + 1] === '"') {
          field += '"';
          i++;
        } else {
          quoted = false;
        }
      } else {
        field += ch;
      }
      touched = true;
    } else if (ch === '"' && field === "") {
      quoted = true;
      touched = true;
    } else if (ch === ",") {
      endField();
      touched = true;
    } else if (ch === "\n" || ch === "\r") {
      if (ch === "\r" && text[i + 1] === "\n") i++;
      endRecord();
    } else {
      field += ch;
      touched = true;
    }
  }
  if (touched || record.length > 0 || field !== "") endRecord();
  return records;
}

function mailbox(raw: string): string {
  return raw.trim().toLowerCase().replace(/^.*<([^<>]+)>$/, "$1").trim();
}

/**
 * Parse CSV into suppression entries.
 *
 * A header row naming any of address/domain/type/reason/notes maps the
 * columns; without one the columns are target, type, reason, notes, and a
 * target containing "@" is an address, otherwise a domain. Rows without a
 * reason take `defaultReason`. Blank lines are skipped.
 */
export function parseSuppressionCsv(text: string, defaultReason = "Imported from CSV"): ParsedSuppressionRow[] {
  // Keep each record's index so blank lines never shift the reported lines.
  const indexed = csvRecords(text)
    .map((r, i) => ({ cells: r, index: i }))
    .filter((x) => x.cells.some((c) => c.trim() !== ""));
  if (indexed.length === 0) return [];
  const first = indexed[0]?.cells ?? [];
  const header = first.map((c) => c.trim().toLowerCase());
  const hasHeader = header.some((h) => HEADER_WORDS.includes(h));
  const col = (name: string) => (hasHeader ? header.indexOf(name) : -1);
  const rows = hasHeader ? indexed.slice(1) : indexed;

  return rows.map(({ cells, index }) => {
    const line = index + 1;
    const at = (name: string, positional: number) => {
      const idx = col(name);
      const v = idx >= 0 ? cells[idx] : hasHeader ? undefined : cells[positional];
      return v?.trim() ?? "";
    };
    let address = at("address", 0);
    let domain = at("domain", hasHeader ? -1 : 0);
    if (!hasHeader) {
      // One target column: "@" decides address vs domain.
      if (address.includes("@")) domain = "";
      else {
        domain = address;
        address = "";
      }
    }
    const typeRaw = at("type", 1).toLowerCase();
    const reason = at("reason", 2) || defaultReason.trim() || t("Imported from CSV");
    const notes = at("notes", 3);
    const reject = (error: string): ParsedSuppressionRow => ({ line, entry: null, error, target: "" });

    if (address !== "" && domain !== "") return reject(t("Give exactly one of address or domain."));
    if (address === "" && domain === "") return reject(t("Give exactly one of address or domain."));
    const type = TYPES.find((x) => x === typeRaw);
    if (typeRaw !== "" && type === undefined) return reject(t("type must be bounce, complaint, manual, sms or voice."));

    const base: SuppressionEntry = { type: type ?? "manual", reason, ...(notes ? { notes } : {}) };
    const phone = type !== undefined && PHONE_TYPES.includes(type);
    if (phone) {
      if (domain !== "") return reject(t("sms and voice suppressions require a phone address, not a domain."));
      const normalized = normalizeE164(address);
      if (normalized === null) return reject(t("address must be a valid E.164 phone number for sms or voice suppressions."));
      return { line, entry: { ...base, address: normalized }, error: null, target: `a:${normalized}` };
    }
    if (address !== "") {
      const box = mailbox(address);
      if (box.length > 320) return reject(t("address must be at most 320 characters."));
      if (!/^[^@\s]+@[^@\s]+$/.test(box)) return reject(t("address must be a valid email address."));
      return { line, entry: { ...base, address: box }, error: null, target: `a:${box}` };
    }
    const name = domain.trim().toLowerCase();
    if (name.length > 253 || !DOMAIN.test(name)) return reject(t("domain must be a domain name, not an address or URL."));
    return { line, entry: { ...base, domain: name }, error: null, target: `d:${name}` };
  });
}

export interface SuppressionImportPreview {
  /** Valid rows worth sending: not already suppressed, first occurrence in the file. */
  toAdd: ParsedSuppressionRow[];
  /** Valid rows skipped because the target is already suppressed or repeated in the file. */
  skipped: number;
  /** Rejected rows, with the reason on each. */
  invalid: ParsedSuppressionRow[];
  total: number;
}

/** Classify parsed rows against the suppressions already in the project. */
export function previewSuppressionImport(
  rows: ParsedSuppressionRow[],
  existing: readonly (Pick<Schemas["Suppression"], "address" | "domain"> & { type?: string })[],
): SuppressionImportPreview {
  const known = new Set<string>();
  for (const s of existing) {
    if (s.address) {
      const phone = s.type === "sms" || s.type === "voice";
      const key = phone ? normalizeE164(s.address) ?? mailbox(s.address) : mailbox(s.address);
      known.add(`a:${key}`);
    } else if (s.domain) known.add(`d:${s.domain.trim().toLowerCase()}`);
  }
  const seen = new Set<string>();
  const toAdd: ParsedSuppressionRow[] = [];
  const invalid: ParsedSuppressionRow[] = [];
  let skipped = 0;
  for (const row of rows) {
    if (!row.entry || row.error) {
      invalid.push(row);
    } else if (known.has(row.target) || seen.has(row.target)) {
      skipped++;
    } else {
      seen.add(row.target);
      toAdd.push(row);
    }
  }
  return { toAdd, skipped, invalid, total: rows.length };
}

const csvCell = (v: string) => (/[",\n\r]/.test(v) ? `"${v.replaceAll('"', '""')}"` : v);

/** The suppressions list as CSV, for the Export action. */
export function suppressionsToCsv(list: readonly Schemas["Suppression"][]): string {
  const lines = ["address,domain,type,reason,notes,created_at"];
  for (const s of list) {
    lines.push(
      [s.address ?? "", s.domain ?? "", s.type, s.reason, s.notes ?? "", s.created_at].map(csvCell).join(","),
    );
  }
  return `${lines.join("\n")}\n`;
}
