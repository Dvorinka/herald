import { readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { afterEach, beforeAll, describe, expect, it } from "vitest";

import { ALL_NAV, NAV } from "../shell/nav";
import { formatNumber, formatRelative, formatRetention } from "./format";
import { ensureLocaleLoaded, getLocale, pluralCategory, setLocale, t, tn } from "./i18n";
import { en } from "./messages";
import { cs } from "./messages-cs";

function collectSourceFiles(dir: string): string[] {
  const out: string[] = [];
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) out.push(...collectSourceFiles(full));
    else if (/\.(ts|tsx)$/.test(entry.name) && !entry.name.endsWith(".test.ts") && !entry.name.endsWith(".d.ts")) out.push(full);
  }
  return out;
}

beforeAll(async () => {
  await ensureLocaleLoaded("cs");
});

afterEach(() => {
  setLocale("en");
});

describe("message catalogue", () => {
  it("contains every English override key in the Czech catalogue with non-empty values", () => {
    for (const key of Object.keys(en)) {
      expect(cs).toHaveProperty(key);
    }
    for (const [k, v] of Object.entries(cs)) {
      expect(v.trim().length, `empty Czech translation for ${k}`).toBeGreaterThan(0);
    }
  });

  it("covers every static t(), tText(), and tn() literal plus nav/role labels inside the Czech catalogue", () => {
    const srcRoot = path.resolve(import.meta.dirname, "..");
    const missing: string[] = [];
    const tCall = /\bt\(\s*"((?:[^"\\]|\\.)*)"/g;
    const tTextCall = /\btText\(\s*"((?:[^"\\]|\\.)*)"/g;
    const tnCall = /\btn\(\s*[^,]+,\s*"((?:[^"\\]|\\.)*)"/g;
    for (const file of collectSourceFiles(srcRoot)) {
      const text = readFileSync(file, "utf8");
      for (const m of text.matchAll(tCall)) {
        const key = String(JSON.parse(`"${m[1]}"`));
        if (!Object.hasOwn(cs, key)) missing.push(`${path.basename(file)}: t("${key}")`);
      }
      for (const m of text.matchAll(tTextCall)) {
        const key = String(JSON.parse(`"${m[1]}"`));
        if (!Object.hasOwn(cs, key)) missing.push(`${path.basename(file)}: tText("${key}")`);
      }
      for (const m of text.matchAll(tnCall)) {
        const base = String(JSON.parse(`"${m[1]}"`));
        if (!Object.hasOwn(cs, `${base}#one`)) missing.push(`${path.basename(file)}: tn("${base}")`);
      }
    }
    for (const nav of [...ALL_NAV, ...NAV.flatMap((g) => g.items)]) {
      if (!Object.hasOwn(cs, nav.label)) missing.push(`nav: "${nav.label}"`);
    }
    for (const g of NAV) {
      if (g.label && !Object.hasOwn(cs, g.label)) missing.push(`nav-group: "${g.label}"`);
    }
    for (const role of ["owner", "admin", "developer", "viewer"]) {
      if (!Object.hasOwn(cs, role)) missing.push(`role: "${role}"`);
    }
    expect([...new Set(missing)]).toEqual([]);
  });

  it("gives every plural base one/few/other forms in both locales", () => {
    const bases = Object.keys(en)
      .filter((k) => k.endsWith("#one"))
      .map((k) => k.slice(0, -4));
    expect(bases.length).toBeGreaterThan(0);
    for (const base of bases) {
      for (const suffix of ["#one", "#few", "#other"] as const) {
        expect(en).toHaveProperty(`${base}${suffix}`);
        expect(cs).toHaveProperty(`${base}${suffix}`);
      }
    }
  });
});

describe("t / tn", () => {
  it("interpolates params in the current locale", () => {
    expect(t("just now")).toBe("just now");
    setLocale("cs");
    expect(t("just now")).toBe("právě teď");
    expect(t("{value} ago", { value: "40 s" })).toBe("před 40 s");
  });

  it("picks CLDR plural categories: English one/other, Czech one/few/other", () => {
    expect(pluralCategory(1, "cs")).toBe("one");
    expect(pluralCategory(3, "cs")).toBe("few");
    expect(pluralCategory(5, "cs")).toBe("other");
    expect(tn(1, "{count} day")).toBe("1 day");
    expect(tn(2, "{count} day")).toBe("2 days");
    setLocale("cs");
    expect(tn(1, "{count} day")).toBe("1 den");
    expect(tn(3, "{count} day")).toBe("3 dny");
    expect(tn(5, "{count} day")).toBe("5 dnů");
  });

  it("formats the plural count with the locale's grouping", () => {
    setLocale("cs");
    expect(tn(10000, "{count} day")).toMatch(/^10\s000 dnů$/);
  });
});

describe("locale state", () => {
  it("persists to localStorage and updates <html lang>", () => {
    setLocale("cs");
    expect(getLocale()).toBe("cs");
    expect(localStorage.getItem("herald.locale")).toBe("cs");
    expect(document.documentElement.lang).toBe("cs");
    setLocale("en");
    expect(document.documentElement.lang).toBe("en");
  });
});

describe("locale-aware formatting", () => {
  const now = Date.parse("2026-12-08T17:00:00Z");
  const at = (seconds: number) => new Date(now + seconds * 1000).toISOString();

  it("groups numbers the Czech way (space thousands separator)", () => {
    expect(formatNumber(10000)).toBe("10,000");
    setLocale("cs");
    expect(formatNumber(10000)).toMatch(/^10\s000$/);
    expect(formatNumber(10001)).toMatch(/^10\s001$/);
  });

  it("localizes relative times and retention plurals", () => {
    setLocale("cs");
    expect(formatRelative(at(-3), now)).toBe("právě teď");
    expect(formatRelative(at(-40), now)).toBe("před 40 s");
    expect(formatRelative(at(90), now)).toBe("za 1 min");
    expect(formatRetention(1, true)).toBe("1 den");
    expect(formatRetention(3, true)).toBe("3 dny");
    expect(formatRetention(30, true)).toBe("30 dnů");
    expect(formatRetention(30, false)).toBe("Odebráno");
  });
});
