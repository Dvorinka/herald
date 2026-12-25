// @vitest-environment node
import { describe, expect, it } from "vitest";

import { projectSlugValid, slugifyProjectName } from "./project";

describe("slugifyProjectName", () => {
  it("derives a valid slug from a plain name", () => {
    expect(slugifyProjectName("Invico")).toBe("invico");
    expect(slugifyProjectName("Northwind Traders")).toBe("northwind-traders");
  });

  it("strips accents and collapses punctuation runs", () => {
    expect(slugifyProjectName("Příliš  žluťoučký kůň!")).toBe("prilis-zlutoucky-kun");
    expect(slugifyProjectName("  Acme -- Inc.  ")).toBe("acme-inc");
  });

  it("trims hyphen edges left by leading or trailing symbols", () => {
    expect(slugifyProjectName("-foo-")).toBe("foo");
    expect(slugifyProjectName("!!!")).toBe("");
    expect(slugifyProjectName("")).toBe("");
  });

  it("caps at 63 characters without a trailing hyphen", () => {
    const slug = slugifyProjectName("a".repeat(62) + "-bcc");
    expect(slug.length).toBeLessThanOrEqual(63);
    expect(projectSlugValid(slug)).toBe(true);
  });

  it("every derived slug passes the API shape when non-empty", () => {
    for (const name of ["Invico", "A B C", "Žluťoučký", "123 shop", "x"]) {
      const slug = slugifyProjectName(name);
      expect(projectSlugValid(slug)).toBe(true);
    }
  });
});
