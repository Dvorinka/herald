import type { Schemas } from "@/api/client";

type Rec = Schemas["DnsRecord"];

const fqdn = (h: string) => (h.endsWith(".") ? h : `${h}.`);

/** The records as BIND zone-file lines, ready to paste into a DNS host's import. */
export function zoneFile(records: Rec[], ttl = 3600): string {
  const rows = records.map((r) => {
    const value =
      r.type === "TXT" ? `"${r.value.replace(/"/g, '\\"')}"`
      : r.type === "MX" ? r.value.replace(/(\S+)$/, (h) => fqdn(h))
      : fqdn(r.value);
    return [fqdn(r.host), String(ttl), "IN", r.type, value];
  });
  const w = [0, 1, 2, 3].map((i) => Math.max(...rows.map((r) => r[i]?.length ?? 0)));
  return rows.map((r) => r.map((c, i) => (i < 4 ? c.padEnd(w[i] ?? 0) : c)).join("  ")).join("\n") + "\n";
}

/** Splits `expected` into the part `found` already has and the part it lacks. */
export function diffTail(found: string, expected: string): [same: string, missing: string] {
  let i = 0;
  while (i < found.length && i < expected.length && found[i] === expected[i]) i++;
  return [expected.slice(0, i), expected.slice(i)];
}

/** Records still standing between the domain and verification. */
export const outstanding = (records: Rec[]) => records.filter((r) => r.required && r.state !== "found");
