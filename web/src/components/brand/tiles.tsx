import type { ReactNode } from "react";

import type { Tincture } from "@/lib/status";

export interface Tile {
  key: string;
  label: string;
  value: ReactNode;
  sub?: ReactNode;
  tincture: Tincture;
  /** 0 to 1: how much of the tile's hatched bar is filled. Omit for no bar. */
  share?: number;
}

/** A strip of figures; each carries a hatched bar for its share of the whole. */
export function Tiles({ tiles, label, testId }: { tiles: Tile[]; label: string; testId?: string }) {
  return (
    <dl className="tiles" aria-label={label} data-testid={testId}>
      {tiles.map((tile) => (
        <div className={`tile t-${tile.tincture}`} key={tile.key}>
          <dt>{tile.label}</dt>
          <dd className="tile-v">{tile.value}</dd>
          {tile.share !== undefined && (
            <dd className="tile-bar" aria-hidden="true">
              <i className="tinct" style={{ width: `${Math.max(tile.share > 0 ? 2 : 0, Math.min(100, tile.share * 100))}%` }} />
            </dd>
          )}
          {tile.sub && <dd className="tile-s">{tile.sub}</dd>}
        </div>
      ))}
    </dl>
  );
}
