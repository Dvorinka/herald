import { readFileSync } from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";

import { activeNavKey, navGroups } from "./nav";

describe("route to navigation audit", () => {
  it("maps every /p/:project child route to a known sidebar hub key", () => {
    const routerSrc = readFileSync(path.resolve(import.meta.dirname, "../router.tsx"), "utf8");
    const groups = navGroups(true);
    const knownKeys = new Set(groups.flatMap((g) => g.items.map((item) => item.key)));
    const block = routerSrc.slice(routerSrc.indexOf('path: "/p/:project"'));
    const paths = [...block.matchAll(/path:\s*"([^"]+)"/g)]
      .map((m) => m[1] ?? "")
      .filter((p) => p !== "/p/:project" && p !== "*" && p !== "");
    expect(paths.length).toBeGreaterThan(20);
    const unmapped: string[] = [];
    for (const p of paths) {
      const sample = p.replace(/:[^/]+/g, "sample_1");
      const key = activeNavKey(sample, groups);
      if (!key || !knownKeys.has(key)) {
        unmapped.push(p);
      }
    }
    expect(unmapped).toEqual([]);
  });
});
