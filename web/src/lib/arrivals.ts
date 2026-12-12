/** Live-arrivals split for newest-first lists (ui.md sections 2.1, 2.10):
 *  rows newer than `since` are held behind the arrivals bar so the list never
 *  moves while it is being read; a row exactly at `since` counts as shown. */
export function splitArrivals<T>(rows: readonly T[], at: (row: T) => string, since: string | null) {
  if (since === null) return { fresh: [], shown: [...rows] };
  const fresh: T[] = [];
  const shown: T[] = [];
  for (const row of rows) (at(row) > since ? fresh : shown).push(row);
  return { fresh, shown };
}
