import { useId } from "react";

import { blazonFor, nameHash } from "@/lib/blazon";

const C = 6;
const TEETH = 9;

/** How deep each tooth of a key is cut, 1 to 4 cells. The same id always cuts the same key. */
export function bitting(id: string): number[] {
  const h = nameHash(id);
  return Array.from({ length: TEETH }, (_, i) => 1 + ((h >>> (i * 3)) & 3));
}

/** An API key as a key: the bow is the owner's shield, the teeth are cut from the id. A dead key is snapped. */
export function KeyArt({ id, name, dead = false }: { id: string; name: string; dead?: boolean }) {
  const clip = useId().replace(/:/g, "");
  const { path } = blazonFor(name);
  const shield = "M1.5 1.5H22.5V13C22.5 21 17 26 12 28.5C7 26 1.5 21 1.5 13Z";
  const cells: [number, number][] = [];
  const cut = bitting(id);
  for (let x = 0; x < 24; x++) for (let y = 0; y < 2; y++) cells.push([x, y]);
  cut.forEach((depth, i) => {
    for (let y = 0; y < depth; y++) cells.push([6 + i * 2, 2 + y], [7 + i * 2, 2 + y]);
  });
  return (
    <svg className="key-art" viewBox="0 0 238 84" aria-hidden="true" data-dead={dead || undefined}>
      <g transform="translate(2 1) scale(2.75)">
        <clipPath id={clip}><path d={shield} /></clipPath>
        <path d={shield} className="key-bow" />
        <g clipPath={`url(#${clip})`}><path d={path} className="key-charge" /></g>
        <path d={shield} className="key-rim" />
      </g>
      <g className="key-blade">
        {cells.map(([x, y]) => (
          <rect key={`${x}-${y}`} x={76 + x * C + (dead && x > 11 ? 10 : 0)} y={32 + y * C + (dead && x > 11 ? 9 : 0)} width={C - 1} height={C - 1} />
        ))}
      </g>
    </svg>
  );
}
