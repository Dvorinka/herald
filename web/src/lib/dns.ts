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

const isAll = (term: string) => /^[+?~-]?all$/i.test(term);

const mechanism = (term: string) => term.toLowerCase().replace(/^[+?~-]/, "");

/** Propose one insertion without changing an existing SPF fallback policy. */
export function mergedSpfValue(found: string, expected: string): string | null {
  if (/[\r\n]/.test(found)) return null;
  const terms = found.trim().split(/\s+/);
  const required = expected.trim().split(/\s+/);
  if (terms[0]?.toLowerCase() !== "v=spf1" || required[0]?.toLowerCase() !== "v=spf1") return null;
  const additions = required.slice(1).filter((term) => !isAll(term));
  // An existing negative qualifier or an unreachable include needs manual review.
  if (!additions.length || additions.some((term) => terms.some((other) => mechanism(other) === mechanism(term)))) return null;
  const at = terms.findIndex((term) => isAll(term) || /^redirect=/i.test(term));
  terms.splice(at < 0 ? terms.length : at, 0, ...additions);
  return terms.join(" ");
}
