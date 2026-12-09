// A project's coat of arms, generated from its name: one of ten divisions,
// ink on paper, a third of them crosshatched. Deterministic, so a project keeps
// its arms everywhere (system.md section 5).
export const DIVISIONS = [
  ["per pale", "M12 0H24V30H12Z"],
  ["per fess", "M0 15H24V30H0Z"],
  ["per bend", "M0 0H24V30Z"],
  ["quarterly", "M0 0H12V14H0ZM12 14H24V30H12Z"],
  ["per chevron", "M0 30V22L12 10L24 22V30Z"],
  ["chief", "M0 0H24V10H0Z"],
  ["pale", "M8.5 0H15.5V30H8.5Z"],
  ["per saltire", "M0 0L12 15L0 30ZM24 0L12 15L24 30Z"],
  ["cross", "M9.5 0H14.5V30H9.5ZM0 9H24V14H0Z"],
  ["bend", "M-3 3L3 -3L27 27L21 33Z"],
] as const;

/** FNV-1a with a final avalanche, so similar names land on different arms. */
export function nameHash(name: string): number {
  let h = 2166136261;
  for (let k = 0; k < name.length; k++) h = Math.imul(h ^ name.charCodeAt(k), 16777619) >>> 0;
  h = Math.imul(h ^ (h >>> 15), 2246822507) >>> 0;
  return (h ^ (h >>> 13)) >>> 0;
}

export function blazonFor(name: string) {
  const h = nameHash(name);
  const [division, path] = DIVISIONS[h % DIVISIONS.length] ?? DIVISIONS[0];
  return { division, path, hatched: (h >>> 8) % 3 === 0 };
}
