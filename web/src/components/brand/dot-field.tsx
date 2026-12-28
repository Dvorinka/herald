import { useState } from "react";
import { Link } from "react-router";

import { formatNumber, formatPercent } from "@/lib/format";
import { useLocale } from "@/lib/i18n";
import { shareCells } from "@/lib/cells";
import type { Tincture } from "@/lib/status";

export interface FieldPart {
  key: string;
  label: string;
  value: number;
  tincture: Tincture;
  to?: string;
}

const CELLS = 240;

/** The whole as a field of cells, one per share. Pointing at a row lights only its cells. */
export function DotField({ parts, label }: { parts: FieldPart[]; label: string }) {
  useLocale();
  const [focus, setFocus] = useState<string | null>(null);
  const total = parts.reduce((a, p) => a + p.value, 0);
  const cells = shareCells(parts.map((p) => p.value), CELLS);
  // Exceptions first, so they sit together in the top corner where the eye starts.
  const order = parts.map((p, i) => ({ p, n: cells[i] ?? 0 })).toReversed();
  return (
    <div className="dotfield">
      <div className="dots" role="img" aria-label={label}>
        {order.flatMap(({ p, n }) =>
          Array.from({ length: n }, (_, k) => <i key={`${p.key}${k}`} className={`t-${p.tincture}`} data-dim={(focus !== null && focus !== p.key) || undefined} />),
        )}
      </div>
      <ul className="dotkey">
        {parts.map((p) => {
          const inner = (
            <>
              <i className={`cell t-${p.tincture}`} aria-hidden="true" />
              <span>{p.label}</span>
              <b>{formatNumber(p.value)}</b>
              <small>{formatPercent(total > 0 ? p.value / total : 0)}%</small>
            </>
          );
          return (
            <li key={p.key} onPointerEnter={() => setFocus(p.key)} onPointerLeave={() => setFocus(null)}>
              {p.to ? <Link to={p.to} onFocus={() => setFocus(p.key)} onBlur={() => setFocus(null)}>{inner}</Link> : <span className="k">{inner}</span>}
            </li>
          );
        })}
      </ul>
    </div>
  );
}
