export interface SmsSegmentStats {
  encoding: "GSM-7" | "UCS-2";
  chars: number;
  units: number;
  segments: number;
  perSegment: number;
  remaining: number;
  overLimit: boolean;
}

const GSM7_BASIC = "@£$¥èéùìòÇ\nØø\rÅåΔ_ΦΓΛΩΠΨΣΘΞÆæßÉ !\"#¤%&'()*+,-./0123456789:;<=>?¡ABCDEFGHIJKLMNOPQRSTUVWXYZÄÖÑÜ§¿abcdefghijklmnopqrstuvwxyzäöñüà";
const GSM7_EXT = "^{}\\[~]|€\f";

/** Computes SMS character encoding and segment count (GSM-7 160/153, UCS-2 70/67). */
export function measureSmsBody(text: string): SmsSegmentStats {
  let isGsm = true;
  let units = 0;
  const chars = [...text].length;
  for (const ch of text) {
    if (GSM7_BASIC.includes(ch)) {
      units += 1;
    } else if (GSM7_EXT.includes(ch)) {
      units += 2;
    } else {
      isGsm = false;
      break;
    }
  }
  const encoding: "GSM-7" | "UCS-2" = isGsm ? "GSM-7" : "UCS-2";
  if (!isGsm) units = text.length; // UTF-16 code units for UCS-2
  const singleCap = isGsm ? 160 : 70;
  const multiCap = isGsm ? 153 : 67;
  if (units === 0) {
    return { encoding, chars: 0, units: 0, segments: 0, perSegment: singleCap, remaining: singleCap, overLimit: false };
  }
  const perSegment = units <= singleCap ? singleCap : multiCap;
  const segments = units <= singleCap ? 1 : Math.ceil(units / multiCap);
  const remaining = segments * perSegment - units;
  return { encoding, chars, units, segments, perSegment, remaining, overLimit: chars > 1600 };
}
