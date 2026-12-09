export interface RawLine {
  text: string;
  kind: "header" | "boundary" | "body";
  /** MIME part path the line belongs to: "" for the top level, then "1", "1.2" and so on. */
  part: string;
}

const BOUNDARY = /boundary="?([^";\s]+)"?/i;

/**
 * Tags each line of a raw RFC 822 message with its role and MIME part, so the
 * raw view can mark the part that failed. Only reads structure; never decodes.
 */
export function mimeLines(raw: string): RawLine[] {
  const stack: { boundary: string; path: string; n: number }[] = [];
  const out: RawLine[] = [];
  let part = "";
  let inHeaders = true;
  for (const text of raw.split(/\r?\n/)) {
    if (text.startsWith("--")) {
      let i = stack.length - 1;
      while (i >= 0 && text !== `--${stack[i]?.boundary}` && text !== `--${stack[i]?.boundary}--`) i--;
      const s = stack[i];
      if (s) {
        stack.length = i + 1;
        if (text === `--${s.boundary}--`) {
          stack.pop();
          part = s.path;
          inHeaders = false;
        } else {
          s.n += 1;
          part = s.path ? `${s.path}.${s.n}` : String(s.n);
          inHeaders = true;
        }
        out.push({ text, kind: "boundary", part });
        continue;
      }
    }
    if (inHeaders && text === "") inHeaders = false;
    else if (inHeaders) {
      const b = BOUNDARY.exec(text)?.[1];
      if (b) stack.push({ boundary: b, path: part, n: 0 });
      out.push({ text, kind: "header", part });
      continue;
    }
    out.push({ text, kind: "body", part });
  }
  return out;
}
