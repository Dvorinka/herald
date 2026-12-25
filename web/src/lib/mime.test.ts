// @vitest-environment node
import { describe, expect, it } from "vitest";

import { mimeLines } from "./mime";

const raw = [
  "From: Morgan <morgan@example.net>",
  'Content-Type: multipart/mixed; boundary="b1"',
  "",
  "--b1",
  "Content-Type: multipart/alternative;",
  '\tboundary="b2"',
  "",
  "--b2",
  "Content-Type: text/plain; charset=utf-8",
  "",
  "Hi Acme team,",
  "--b2",
  "Content-Type: text/html; charset=utf-8",
  "Content-Transfer-Encoding: base64",
  "",
  "PGRpdj4=",
  "--b2--",
  "",
  "--b1",
  'Content-Type: application/pdf; name="INV.pdf"',
  "",
  "JVBERi0=",
  "--b1--",
  "",
].join("\r\n");

describe("mimeLines", () => {
  const lines = mimeLines(raw);
  const find = (text: string) => lines.find((l) => l.text === text);

  it("numbers nested parts like the API does", () => {
    expect(find("Content-Type: text/plain; charset=utf-8")).toEqual({ text: "Content-Type: text/plain; charset=utf-8", kind: "header", part: "1.1" });
    expect(find("Content-Type: text/html; charset=utf-8")?.part).toBe("1.2");
    expect(find("Content-Transfer-Encoding: base64")?.part).toBe("1.2");
    expect(find('Content-Type: application/pdf; name="INV.pdf"')?.part).toBe("2");
  });

  it("tells headers, bodies and boundaries apart", () => {
    expect(find("From: Morgan <morgan@example.net>")).toMatchObject({ kind: "header", part: "" });
    expect(find("Hi Acme team,")).toMatchObject({ kind: "body", part: "1.1" });
    expect(find("--b2--")).toMatchObject({ kind: "boundary", part: "1" });
    expect(find("--b1--")).toMatchObject({ kind: "boundary", part: "" });
  });

  it("reads a boundary from a folded header line", () => {
    expect(find('\tboundary="b2"')).toMatchObject({ kind: "header", part: "1" });
  });

  it("keeps every line", () => {
    expect(lines).toHaveLength(raw.split("\r\n").length);
  });
});
