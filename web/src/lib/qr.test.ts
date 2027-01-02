import { describe, expect, it } from "vitest";

import { encodeQr, qrToSvgPath } from "./qr";

describe("clean-room QR generator", () => {
  it("encodes Android pairing JSON into a valid finder-patterned matrix and SVG path", () => {
    const payload = JSON.stringify({ url: "https://mail.example.com", sender_id: "smss_1", token: "smsd_abc123" });
    const q = encodeQr(payload);
    expect(q.size).toBe(17 + q.version * 4);
    expect(q.modules[0]?.[0]).toBe(true);
    expect(q.modules[0]?.[6]).toBe(true);
    expect(q.modules[3]?.[3]).toBe(true);
    expect(q.modules[0]?.[q.size - 1]).toBe(true);
    expect(q.modules[q.size - 1]?.[0]).toBe(true);
    const svg = qrToSvgPath(q);
    expect(svg.viewBox).toBe(`0 0 ${q.size + 8} ${q.size + 8}`);
    expect(svg.d.startsWith("M")).toBe(true);
  });

  it("throws cleanly on payloads exceeding version 10 capacity", () => {
    expect(() => encodeQr("a".repeat(300))).toThrow(/capacity/);
  });
});
