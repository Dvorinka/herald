import { readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";

const ALLOW = new Set([
  "checkbox.tsx",
  "number-field.tsx",
  "disclosure.tsx",
  "input.tsx",
]);

function walk(dir: string): string[] {
  const out: string[] = [];
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) out.push(...walk(full));
    else if (/\.(ts|tsx)$/.test(entry.name) && !entry.name.endsWith(".test.ts")) out.push(full);
  }
  return out;
}

describe("no raw native controls in routes and components", () => {
  it("uses Checkbox, NumberField, and Disclosure instead of raw HTML equivalents", () => {
    const srcRoot = path.resolve(import.meta.dirname, "../..");
    const files = [...walk(path.join(srcRoot, "routes")), ...walk(path.join(srcRoot, "components"))];
    const violations: string[] = [];
    for (const file of files) {
      if (ALLOW.has(path.basename(file))) continue;
      const content = readFileSync(file, "utf8");
      if (/type="checkbox"/.test(content)) violations.push(`${path.relative(srcRoot, file)}: type="checkbox"`);
      if (/type="number"/.test(content)) violations.push(`${path.relative(srcRoot, file)}: type="number"`);
      if (/<details\b/.test(content)) violations.push(`${path.relative(srcRoot, file)}: <details>`);
    }
    expect(violations).toEqual([]);
  });
});
