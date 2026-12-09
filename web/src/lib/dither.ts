// The call: the trumpet's sound as an ordered (Bayer 8x8) dither, concentric
// wavefronts leaving the bell inside a cone at the mark's -9 degree pose.
// Ported from docs/design/prototype/js/brand.js. The field is precomputed once
// per size; a frame only thresholds it, so animating costs a few thousand
// cells per frame (system.md section 9).

const BAYER = [
  0, 32, 8, 40, 2, 34, 10, 42, 48, 16, 56, 24, 50, 18, 58, 26, 12, 44, 4, 36, 14, 46, 6, 38, 60, 28,
  52, 20, 62, 30, 54, 22, 3, 35, 11, 43, 1, 33, 9, 41, 51, 19, 59, 27, 49, 17, 57, 25, 15, 47, 7, 39,
  13, 45, 5, 37, 63, 31, 55, 23, 61, 29, 53, 21,
];

const clamp = (v: number) => (v < 0 ? 0 : v > 1 ? 1 : v);
function smooth(a: number, b: number, v: number) {
  const t = clamp((v - a) / (b - a));
  return t * t * (3 - 2 * t);
}

export interface CallOptions {
  /** Bell position in CSS px from the canvas's top left. */
  ox: number;
  oy: number;
  /** Degrees; the mark's pose. */
  dir?: number;
  spread?: number;
  /** Wavelength in CSS px. */
  wave?: number;
  reach?: number;
  /** Quiet radius around the bell. */
  clear?: number;
  /** CSS px per dither cell. */
  cell?: number;
}

export interface CallField {
  cols: number;
  rows: number;
  cell: number;
  wave: number;
  clear: number;
  reach: number;
  /** Distance of each cell from the bell. */
  r: Float32Array;
  /** cone x falloff x near, per cell; 0 means never lit. */
  k: Float32Array;
  /** Steady glow term per cell. */
  glow: Float32Array;
}

export function buildCallField(w: number, h: number, o: CallOptions): CallField {
  const cell = o.cell ?? 3;
  const dir = ((o.dir ?? -9) * Math.PI) / 180;
  const spread = o.spread ?? 0.62;
  const wave = o.wave ?? 46;
  const clear = o.clear ?? 24;
  const reach = (o.reach ?? 1.15) * Math.max(w - o.ox, 160);
  const cols = Math.ceil(w / cell);
  const rows = Math.ceil(h / cell);
  const n = cols * rows;
  const r = new Float32Array(n);
  const k = new Float32Array(n);
  const glow = new Float32Array(n);
  for (let j = 0; j < rows; j++) {
    for (let i = 0; i < cols; i++) {
      const idx = j * cols + i;
      const dx = i * cell + cell / 2 - o.ox;
      const dy = j * cell + cell / 2 - o.oy;
      const d = Math.hypot(dx, dy);
      r[idx] = d;
      if (dx < -6) continue; // nothing behind the bell
      let a = Math.atan2(dy, dx) - dir;
      a = Math.atan2(Math.sin(a), Math.cos(a));
      const cone = Math.exp(-((a / spread) ** 2));
      const fall = clamp(1 - d / reach) ** 1.05;
      const near = smooth(clear * 0.6, clear * 1.4, d);
      k[idx] = cone * fall * near * 1.55;
      glow[idx] = 0.3 * clamp(1 - d / (reach * 0.7)) ** 2;
    }
  }
  return { cols, rows, cell, wave, clear, reach, r, k, glow };
}

/**
 * Intensity of one cell. `phase` (px) moves the wavefronts outward;
 * `reveal` (0..1) is how far the sound has travelled, for the first sounding.
 */
export function callAt(f: CallField, idx: number, phase: number, reveal: number): number {
  const k = f.k[idx] ?? 0;
  if (k === 0) return 0;
  const d = f.r[idx] ?? 0;
  const front = reveal * f.reach * 1.05;
  if (d > front) return 0;
  const edge = reveal >= 1 ? 1 : smooth(front, front - f.wave * 1.5, d);
  const ring = (0.5 + 0.5 * Math.cos((2 * Math.PI * (d - f.clear - phase)) / f.wave)) ** 3.2;
  return clamp((ring + (f.glow[idx] ?? 0)) * k * edge);
}

/**
 * Writes the field into a canvas-sized RGBA buffer at CSS-pixel resolution:
 * one (cell - 1) px dot per lit cell, transparent elsewhere.
 */
export function paintCall(
  f: CallField,
  out: Uint32Array,
  width: number,
  colour: number,
  phase: number,
  reveal: number,
) {
  out.fill(0);
  const dot = Math.max(1, f.cell - 1);
  for (let j = 0; j < f.rows; j++) {
    for (let i = 0; i < f.cols; i++) {
      const t = callAt(f, j * f.cols + i, phase, reveal);
      if (t <= ((BAYER[(j & 7) * 8 + (i & 7)] ?? 0) + 0.5) / 64) continue;
      const x0 = i * f.cell;
      const y0 = j * f.cell;
      for (let y = y0; y < y0 + dot; y++) {
        const row = y * width;
        for (let x = x0; x < x0 + dot && x < width; x++) out[row + x] = colour;
      }
    }
  }
}
