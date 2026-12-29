import { formatNumber } from "@/lib/format";
import { useLocale } from "@/lib/i18n";
import type { Tincture } from "@/lib/status";

import { Meter } from "./devices";

export interface MixPart {
  label: string;
  value: number;
  tincture?: Tincture;
}

// Gules stays out: red only ever means something went wrong.
const ORDER: Tincture[] = ["purpure", "azure", "vert", "or", "sable", "argent"];

/** What a group is made of: one bar of cells and the names of its parts. */
export function Mix({ title, parts }: { title: string; parts: MixPart[] }) {
  useLocale();
  const shown = parts.filter((p) => p.value > 0).map((p, i) => ({ ...p, tincture: p.tincture ?? ORDER[Math.min(i, ORDER.length - 1)] ?? "argent" }));
  if (shown.length === 0) return null;
  return (
    <div className="mix">
      <p className="mix-t">{title}</p>
      <Meter label={`${title}: ${shown.map((p) => `${p.label} ${formatNumber(p.value)}`).join(", ")}`} parts={shown.map((p) => ({ key: p.label, label: p.label, value: p.value, tincture: p.tincture }))} />
      <ul>
        {shown.map((p) => <li key={p.label} className={`t-${p.tincture}`}><i className="cell" aria-hidden="true" />{p.label} <b>{formatNumber(p.value)}</b></li>)}
      </ul>
    </div>
  );
}
