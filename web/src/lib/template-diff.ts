/** Line diff between two template versions (subject, HTML and plain-text parts). */

export interface DiffLine {
  kind: "same" | "add" | "del";
  text: string;
}

export interface TemplateVersionLike {
  subject: string;
  html?: string | null;
  text?: string | null;
  variables: readonly string[];
}

export interface TemplateDiff {
  subjectChanged: boolean;
  addedVariables: string[];
  removedVariables: string[];
  html: DiffLine[];
  text: DiffLine[];
  identical: boolean;
}

function linesOf(part: string | null | undefined): string[] {
  if (!part) return [];
  return part.split("\n");
}

/**
 * Lines of `b` added and lines of `a` removed, by longest common subsequence.
 * shortcut: past ~2M line pairs the LCS table is skipped and the whole part
 * reads as removed-then-added; template parts are at most 1 MiB, so this only
 * guards pathological one-char-line bodies.
 */
export function diffLines(a: string | null | undefined, b: string | null | undefined): DiffLine[] {
  const left = linesOf(a);
  const right = linesOf(b);
  if (left.length * right.length > 2_000_000) {
    return [
      ...left.map((text): DiffLine => ({ kind: "del", text })),
      ...right.map((text): DiffLine => ({ kind: "add", text })),
    ];
  }
  const rows = left.length + 1;
  const cols = right.length + 1;
  const lcs: number[][] = Array.from({ length: rows }, () => Array.from({ length: cols }, () => 0));
  for (let i = left.length - 1; i >= 0; i--) {
    for (let j = right.length - 1; j >= 0; j--) {
      lcs[i]![j] = left[i] === right[j] ? lcs[i + 1]![j + 1]! + 1 : Math.max(lcs[i + 1]![j]!, lcs[i]![j + 1]!);
    }
  }
  const out: DiffLine[] = [];
  let i = 0;
  let j = 0;
  while (i < left.length && j < right.length) {
    if (left[i] === right[j]) {
      out.push({ kind: "same", text: left[i]! });
      i++;
      j++;
    } else if (lcs[i + 1]![j]! >= lcs[i]![j + 1]!) {
      out.push({ kind: "del", text: left[i]! });
      i++;
    } else {
      out.push({ kind: "add", text: right[j]! });
      j++;
    }
  }
  for (; i < left.length; i++) out.push({ kind: "del", text: left[i]! });
  for (; j < right.length; j++) out.push({ kind: "add", text: right[j]! });
  return out;
}

const partChanged = (lines: DiffLine[]) => lines.some((l) => l.kind !== "same");

export function diffTemplateVersions(a: TemplateVersionLike, b: TemplateVersionLike): TemplateDiff {
  const html = diffLines(a.html, b.html);
  const text = diffLines(a.text, b.text);
  const subjectChanged = a.subject !== b.subject;
  const addedVariables = b.variables.filter((v) => !a.variables.includes(v));
  const removedVariables = a.variables.filter((v) => !b.variables.includes(v));
  const identical =
    !subjectChanged && addedVariables.length === 0 && removedVariables.length === 0 && !partChanged(html) && !partChanged(text);
  return { subjectChanged, addedVariables, removedVariables, html, text, identical };
}
