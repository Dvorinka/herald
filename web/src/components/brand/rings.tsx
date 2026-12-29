import type { ReactNode } from "react";

import type { Tincture } from "@/lib/status";

export interface Ring {
  key: string;
  label: string;
  /** Share of the whole, 0 to 1. */
  share: number;
  tincture: Tincture;
}

/** A campaign as the sound it made: one ring of cells per stage, the outermost reached the most people. */
export function Rings({ rings, size = 148, label, children }: { rings: Ring[]; size?: number; label: string; children?: ReactNode }) {
  const c = 100;
  return (
    <div className="rings" style={{ width: size }} role="img" aria-label={label}>
      <svg viewBox="0 0 200 200" aria-hidden="true">
        {rings.map((r, i) => {
          const radius = 92 - i * 15;
          const n = Math.round((2 * Math.PI * radius) / 11);
          // Anything that happened at all shows one cell.
          const on = r.share <= 0 ? 0 : Math.max(1, Math.round(Math.min(1, r.share) * n));
          return (
            <g key={r.key} className={`t-${r.tincture}`}>
              {Array.from({ length: n }, (_, k) => {
                const deg = (k / n) * 360;
                return <rect key={k} x={c - 3.7} y={c - radius - 3.7} width={7.4} height={7.4} rx={1.6} transform={`rotate(${deg.toFixed(2)} ${c} ${c})`} data-on={k < on || undefined} style={{ animationDelay: `${k * 7 + i * 90}ms` }} />;
              })}
            </g>
          );
        })}
      </svg>
      {children && <div className="read">{children}</div>}
    </div>
  );
}
