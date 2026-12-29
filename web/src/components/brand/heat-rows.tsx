import { useState } from "react";

import { formatPercent } from "@/lib/format";
import { t, useLocale } from "@/lib/i18n";
import type { Tincture } from "@/lib/status";

export interface HeatRow {
  key: string;
  label: string;
  tincture: Tincture;
  values: number[];
  /** The value drawn at full strength. */
  max: number;
  min?: number;
  /** Cells above this are marked as over the limit. */
  limit?: number;
}

/** Rates over time as rows of cells: stronger is more, a notch means over the alert level. */
export function HeatRows({ rows, columns, every }: { rows: HeatRow[]; columns: string[]; every: number }) {
  useLocale();
  const [at, setAt] = useState<number | null>(null);
  return (
    <div className="heat" onPointerLeave={() => setAt(null)}>
      {rows.map((r) => {
        const peak = Math.max(0, ...r.values);
        const shown = at === null ? peak : (r.values[at] ?? 0);
        return (
          <div key={r.key} className={`heat-row t-${r.tincture}`}>
            <div className="heat-k"><i className={`cell t-${r.tincture}`} aria-hidden="true" />{r.label}</div>
            <div className="heat-cells" role="img" aria-label={t("{label}, peak {peak}%", { label: r.label, peak: formatPercent(peak) })}>
              {r.values.map((v, i) => {
                const span = r.max - (r.min ?? 0);
                const tone = span > 0 ? Math.max(0, Math.min(1, (v - (r.min ?? 0)) / span)) : 0;
                return (
                  <i
                    key={columns[i] ?? i}
                    style={{ "--tone": `${Math.round(8 + tone * 92)}%` } satisfies Record<`--${string}`, string>}
                    data-zero={v === 0 || undefined}
                    data-over={(r.limit !== undefined && v > r.limit) || undefined}
                    data-at={at === i || undefined}
                    onPointerEnter={() => setAt(i)}
                  />
                );
              })}
            </div>
            <div className="heat-v"><b>{formatPercent(shown)}%</b><small>{at === null ? t("peak") : columns[at]}</small></div>
          </div>
        );
      })}
      <div className="heat-x" aria-hidden="true">
        <span />
        <div>{columns.map((c, i) => <span key={c + i}>{i % every === 0 ? c : ""}</span>)}</div>
        <span />
      </div>
    </div>
  );
}
