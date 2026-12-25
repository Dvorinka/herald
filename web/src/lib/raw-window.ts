/**
 * Window arithmetic for the raw MIME viewer. Every line has an offset from
 * the top of the virtual document; unmeasured wrapped lines use the estimate
 * until the viewer lays them out and records their real height.
 */
export interface LineRange {
  /** First rendered line index (inclusive). */
  start: number;
  /** One past the last rendered line index (exclusive). */
  end: number;
}

/** Build the offset table (length `total + 1`, final entry = total height). */
export function buildLineOffsets(total: number, estimate: number, measured?: ReadonlyMap<number, number>): Float64Array {
  const count = Math.max(0, Math.trunc(total));
  const fallback = estimate > 0 ? estimate : 1;
  const offsets = new Float64Array(count + 1);
  for (let i = 0; i < count; i++) {
    const height = measured?.get(i);
    offsets[i + 1] = offsets[i]! + (height !== undefined && height > 0 ? height : fallback);
  }
  return offsets;
}

/** First index whose offset is strictly greater than `y` (or offsets.length). */
function upperBound(offsets: Float64Array, y: number): number {
  let lo = 0;
  let hi = offsets.length;
  while (lo < hi) {
    const mid = (lo + hi) >>> 1;
    if (offsets[mid]! <= y) lo = mid + 1;
    else hi = mid;
  }
  return lo;
}

/** First index whose offset is at or below the viewport bottom (exclusive end). */
function lowerBound(offsets: Float64Array, y: number): number {
  let lo = 0;
  let hi = offsets.length;
  while (lo < hi) {
    const mid = (lo + hi) >>> 1;
    if (offsets[mid]! < y) lo = mid + 1;
    else hi = mid;
  }
  return lo;
}

/** Visible slice for a scroll position, with overscan rows rendered on both sides. */
export function visibleLineRange(offsets: Float64Array, scrollTop: number, viewportHeight: number, overscan = 8): LineRange {
  const total = Math.max(0, offsets.length - 1);
  if (total === 0) return { start: 0, end: 0 };
  const top = Math.max(0, Number.isFinite(scrollTop) ? scrollTop : 0);
  const height = Math.max(1, Number.isFinite(viewportHeight) && viewportHeight > 0 ? viewportHeight : 1);
  const pad = Math.max(0, Math.trunc(overscan));

  // upperBound - 1 is the last line starting at or before the scroll top.
  let start = Math.max(0, Math.min(total - 1, upperBound(offsets, top) - 1));
  let end = Math.min(total, lowerBound(offsets, top + height));
  if (end <= start) end = Math.min(total, start + 1);

  start = Math.max(0, start - pad);
  end = Math.min(total, end + pad);
  return { start, end };
}
