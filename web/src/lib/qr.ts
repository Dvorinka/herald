/**
 * Clean-room zero-dependency QR Code Model 2 generator (Versions 1-10, EC Level L, Byte mode).
 * Used for local Android SMS gateway pairing without any external network call or dependency.
 */

export interface QrMatrix {
  version: number;
  size: number;
  modules: boolean[][];
}

// Capacity (data bytes) and EC codewords per single block (or block count) for EC Level L (ISO/IEC 18004).
// Versions 1..10 EC Level L: [dataBytes, ecBytesPerBlock, group1Blocks, group1Data, group2Blocks, group2Data]
const VERSION_INFO: readonly (readonly [number, number, number, number, number, number])[] = [
  [0, 0, 0, 0, 0, 0], // unused index 0
  [17, 7, 1, 19, 0, 0],
  [32, 10, 1, 34, 0, 0],
  [53, 15, 1, 55, 0, 0],
  [78, 20, 1, 80, 0, 0],
  [106, 26, 1, 108, 0, 0],
  [134, 18, 2, 68, 0, 0],
  [154, 20, 2, 78, 0, 0],
  [192, 24, 2, 97, 0, 0],
  [230, 30, 2, 116, 0, 0],
  [271, 18, 2, 68, 2, 69],
];

const ALIGNMENT_POS: readonly (readonly number[])[] = [
  [],
  [],
  [6, 18],
  [6, 22],
  [6, 26],
  [6, 30],
  [6, 34],
  [6, 22, 38],
  [6, 24, 42],
  [6, 26, 46],
  [6, 28, 50],
];

// GF(256) log/exp tables with primitive polynomial 0x11d.
const GF_EXP = new Uint8Array(512);
const GF_LOG = new Uint8Array(256);
(() => {
  let x = 1;
  for (let i = 0; i < 255; i++) {
    GF_EXP[i] = x;
    GF_LOG[x] = i;
    x <<= 1;
    if (x & 0x100) x ^= 0x11d;
  }
  for (let i = 255; i < 512; i++) GF_EXP[i] = GF_EXP[i - 255] ?? 0;
})();

function gfMul(a: number, b: number): number {
  if (a === 0 || b === 0) return 0;
  return GF_EXP[(GF_LOG[a] ?? 0) + (GF_LOG[b] ?? 0)] ?? 0;
}

function rsGenerator(degree: number): Uint8Array {
  let poly = new Uint8Array([1]);
  for (let i = 0; i < degree; i++) {
    const next = new Uint8Array(poly.length + 1);
    const root = GF_EXP[i] ?? 1;
    for (let j = 0; j < poly.length; j++) {
      next[j] = (next[j] ?? 0) ^ (poly[j] ?? 0);
      next[j + 1] = (next[j + 1] ?? 0) ^ gfMul(poly[j] ?? 0, root);
    }
    poly = next;
  }
  return poly;
}

function rsEncode(data: Uint8Array, ecCount: number): Uint8Array {
  const gen = rsGenerator(ecCount);
  const rem = new Uint8Array(ecCount);
  for (const byte of data) {
    const factor = byte ^ (rem[0] ?? 0);
    rem.copyWithin(0, 1);
    rem[ecCount - 1] = 0;
    for (let j = 0; j < ecCount; j++) {
      rem[j] = (rem[j] ?? 0) ^ gfMul(gen[j + 1] ?? 0, factor);
    }
  }
  return rem;
}

function bchFormatBits(mask: number): number {
  // EC Level L = 01
  const data = (0b01 << 3) | mask;
  let v = data << 10;
  for (let i = 14; i >= 10; i--) {
    if (v & (1 << i)) v ^= 0x537 << (i - 10);
  }
  return ((data << 10) | v) ^ 0x5412;
}

function bchVersionBits(version: number): number {
  let v = version << 12;
  for (let i = 17; i >= 12; i--) {
    if (v & (1 << i)) v ^= 0x1f25 << (i - 12);
  }
  return (version << 12) | v;
}

function buildCodewords(bytes: Uint8Array, version: number): Uint8Array {
  const info = VERSION_INFO[version];
  if (!info) throw new Error(`Unsupported QR version ${version}`);
  const [, ecLen, g1Blocks, g1Data, g2Blocks, g2Data] = info;
  const totalData = g1Blocks * g1Data + g2Blocks * g2Data;
  const countBits = version <= 9 ? 8 : 16;

  const bits: number[] = [];
  const pushBits = (val: number, len: number) => {
    for (let i = len - 1; i >= 0; i--) bits.push((val >> i) & 1);
  };
  pushBits(0b0100, 4); // Byte mode
  pushBits(bytes.length, countBits);
  for (const b of bytes) pushBits(b, 8);
  const maxBits = totalData * 8;
  for (let i = 0; i < 4 && bits.length < maxBits; i++) bits.push(0);
  while (bits.length % 8 !== 0) bits.push(0);

  const dataBytes: number[] = [];
  for (let i = 0; i < bits.length; i += 8) {
    let b = 0;
    for (let j = 0; j < 8; j++) b = (b << 1) | (bits[i + j] ?? 0);
    dataBytes.push(b);
  }
  const pads = [0xec, 0x11];
  let pi = 0;
  while (dataBytes.length < totalData) {
    dataBytes.push(pads[pi % 2] ?? 0xec);
    pi++;
  }

  const blocks: Uint8Array[] = [];
  const ecs: Uint8Array[] = [];
  let offset = 0;
  for (let i = 0; i < g1Blocks; i++) {
    const blk = Uint8Array.from(dataBytes.slice(offset, offset + g1Data));
    offset += g1Data;
    blocks.push(blk);
    ecs.push(rsEncode(blk, ecLen));
  }
  for (let i = 0; i < g2Blocks; i++) {
    const blk = Uint8Array.from(dataBytes.slice(offset, offset + g2Data));
    offset += g2Data;
    blocks.push(blk);
    ecs.push(rsEncode(blk, ecLen));
  }

  const out: number[] = [];
  const maxDataLen = Math.max(g1Data, g2Data);
  for (let i = 0; i < maxDataLen; i++) {
    for (const blk of blocks) {
      if (i < blk.length) out.push(blk[i] ?? 0);
    }
  }
  for (let i = 0; i < ecLen; i++) {
    for (const ec of ecs) out.push(ec[i] ?? 0);
  }
  return Uint8Array.from(out);
}

function makeMatrix(size: number): boolean[][] {
  return Array.from({ length: size }, () => Array.from({ length: size }, () => false));
}

function maskBit(mask: number, r: number, c: number): boolean {
  switch (mask) {
    case 0: return (r + c) % 2 === 0;
    case 1: return r % 2 === 0;
    case 2: return c % 3 === 0;
    case 3: return (r + c) % 3 === 0;
    case 4: return (Math.floor(r / 2) + Math.floor(c / 3)) % 2 === 0;
    case 5: return ((r * c) % 2) + ((r * c) % 3) === 0;
    case 6: return (((r * c) % 2) + ((r * c) % 3)) % 2 === 0;
    default: return (((r + c) % 2) + ((r * c) % 3)) % 2 === 0;
  }
}

function drawFormat(modules: boolean[][], size: number, mask: number) {
  const fmt = bchFormatBits(mask);
  for (let i = 0; i <= 14; i++) {
    const bit = ((fmt >> i) & 1) === 1;
    // Vertical copy (top-left + bottom-left)
    const r = i < 6 ? i : i < 8 ? i + 1 : size - 15 + i;
    modules[r]![8] = bit;
    // Horizontal copy (top-right + top-left)
    const c = i < 8 ? size - i - 1 : i < 9 ? 15 - i : 14 - i;
    modules[8]![c] = bit;
  }
  modules[size - 8]![8] = true; // dark module
}

function penalty(modules: boolean[][], size: number): number {
  let score = 0;
  for (let r = 0; r < size; r++) {
    let run = 1;
    for (let c = 1; c < size; c++) {
      if (modules[r]![c] === modules[r]![c - 1]) {
        run++;
        if (run === 5) score += 3;
        else if (run > 5) score += 1;
      } else run = 1;
    }
  }
  for (let c = 0; c < size; c++) {
    let run = 1;
    for (let r = 1; r < size; r++) {
      if (modules[r]![c] === modules[r - 1]![c]) {
        run++;
        if (run === 5) score += 3;
        else if (run > 5) score += 1;
      } else run = 1;
    }
  }
  return score;
}

export function encodeQr(text: string): QrMatrix {
  const bytes = new TextEncoder().encode(text);
  let version = 0;
  for (let v = 1; v < VERSION_INFO.length; v++) {
    const info = VERSION_INFO[v];
    if (info && bytes.length <= info[0]) {
      version = v;
      break;
    }
  }
  if (version === 0) throw new Error("Pairing payload exceeds QR Version 10 capacity.");
  const size = 17 + version * 4;
  const base = makeMatrix(size);
  const reserved = makeMatrix(size);

  const placeFinder = (tr: number, tc: number) => {
    for (let r = -1; r <= 7; r++) {
      for (let c = -1; c <= 7; c++) {
        const rr = tr + r;
        const cc = tc + c;
        if (rr < 0 || cc < 0 || rr >= size || cc >= size) continue;
        reserved[rr]![cc] = true;
        const onBorder = r === 0 || r === 6 || c === 0 || c === 6;
        const inCore = r >= 2 && r <= 4 && c >= 2 && c <= 4;
        base[rr]![cc] = (r >= 0 && r <= 6 && c >= 0 && c <= 6) && (onBorder || inCore);
      }
    }
  };
  placeFinder(0, 0);
  placeFinder(0, size - 7);
  placeFinder(size - 7, 0);

  // Timing patterns
  for (let i = 8; i < size - 8; i++) {
    reserved[6]![i] = true;
    reserved[i]![6] = true;
    base[6]![i] = i % 2 === 0;
    base[i]![6] = i % 2 === 0;
  }

  // Alignment patterns
  const pos = ALIGNMENT_POS[version] ?? [];
  for (const ar of pos) {
    for (const ac of pos) {
      if (reserved[ar]![ac]) continue;
      for (let dr = -2; dr <= 2; dr++) {
        for (let dc = -2; dc <= 2; dc++) {
          const rr = ar + dr;
          const cc = ac + dc;
          reserved[rr]![cc] = true;
          base[rr]![cc] = Math.max(Math.abs(dr), Math.abs(dc)) !== 1;
        }
      }
    }
  }

  // Reserve format info cells
  for (let i = 0; i < 9; i++) {
    reserved[8]![i] = true;
    reserved[i]![8] = true;
  }
  for (let i = 0; i < 8; i++) {
    reserved[8]![size - 1 - i] = true;
    reserved[size - 1 - i]![8] = true;
  }

  // Version info (v >= 7)
  if (version >= 7) {
    const vb = bchVersionBits(version);
    for (let i = 0; i < 18; i++) {
      const bit = ((vb >> i) & 1) === 1;
      const r = Math.floor(i / 3);
      const c = size - 11 + (i % 3);
      reserved[r]![c] = true;
      base[r]![c] = bit;
      reserved[c]![r] = true;
      base[c]![r] = bit;
    }
  }

  // Place data bits in upward/downward zigzag
  const codewords = buildCodewords(bytes, version);
  const dataBits: boolean[] = [];
  for (const cw of codewords) {
    for (let b = 7; b >= 0; b--) dataBits.push(((cw >> b) & 1) === 1);
  }
  let bi = 0;
  let up = true;
  for (let col = size - 1; col > 0; col -= 2) {
    if (col === 6) col--;
    for (let step = 0; step < size; step++) {
      const r = up ? size - 1 - step : step;
      for (let dx = 0; dx < 2; dx++) {
        const c = col - dx;
        if (reserved[r]![c]) continue;
        base[r]![c] = dataBits[bi] ?? false;
        bi++;
      }
    }
    up = !up;
  }

  let bestMask = 0;
  let bestScore = Number.POSITIVE_INFINITY;
  let bestModules = base;
  for (let mask = 0; mask < 8; mask++) {
    const cand = base.map((row) => [...row]);
    for (let r = 0; r < size; r++) {
      for (let c = 0; c < size; c++) {
        if (!reserved[r]![c] && maskBit(mask, r, c)) {
          cand[r]![c] = !cand[r]![c];
        }
      }
    }
    drawFormat(cand, size, mask);
    const sc = penalty(cand, size);
    if (sc < bestScore) {
      bestScore = sc;
      bestMask = mask;
      bestModules = cand;
    }
  }
  void bestMask;
  return { version, size, modules: bestModules };
}

export interface QrSvgPath {
  viewBox: string;
  d: string;
}

export function qrToSvgPath(matrix: QrMatrix, quiet = 4): QrSvgPath {
  const dim = matrix.size + quiet * 2;
  const parts: string[] = [];
  for (let r = 0; r < matrix.size; r++) {
    const row = matrix.modules[r];
    if (!row) continue;
    for (let c = 0; c < matrix.size; c++) {
      if (row[c]) {
        parts.push(`M${c + quiet},${r + quiet}h1v1h-1z`);
      }
    }
  }
  return { viewBox: `0 0 ${dim} ${dim}`, d: parts.join("") };
}
