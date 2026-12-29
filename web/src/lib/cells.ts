/** Ordered (Bayer 4x4) thresholds, 0 to 1: which cells light up as a tone thins out. */
const BAYER4 = [0, 8, 2, 10, 12, 4, 14, 6, 3, 11, 1, 9, 15, 7, 13, 5].map((n) => (n + 0.5) / 16);
export const threshold = (x: number, y: number): number => BAYER4[(y & 3) * 4 + (x & 3)] ?? 0.5;

/** Value of a series at a fractional index, eased between neighbours and flat past the ends. */
export function sampleAt(values: readonly number[], pos: number): number {
  const last = values.length - 1;
  if (last < 0) return 0;
  const p = Math.max(0, Math.min(last, pos));
  const i = Math.floor(p);
  const a = values[i] ?? 0;
  const b = values[Math.min(last, i + 1)] ?? a;
  const f = p - i;
  return a + (b - a) * (f * f * (3 - 2 * f));
}

/**
 * Splits `n` cells between parts of a whole. A part that happened at all always
 * gets one cell, so one complaint in ten thousand is still visible; the largest
 * part gives up the difference.
 */
export function shareCells(values: readonly number[], n: number): number[] {
  const total = values.reduce((a, b) => a + b, 0);
  if (total <= 0) return values.map(() => 0);
  const cells = values.map((v) => (v > 0 ? Math.max(1, Math.round((v / total) * n)) : 0));
  const largest = values.indexOf(Math.max(...values));
  const used = cells.reduce((a, b) => a + b, 0);
  return cells.map((c, i) => (i === largest ? Math.max(1, c + n - used) : c));
}
