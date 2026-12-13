import { describe, expect, it } from "vitest";

import { hydrateLanguage, translate } from "./i18n";

describe("i18n", () => {
  it("serves Czech strings after hydration and falls back to English", () => {
    hydrateLanguage("cs");
    expect(translate("nav.emails")).toBe("E-maily");
    expect(translate("status.delivered")).toBe("Doručeno");
    hydrateLanguage("en");
    expect(translate("nav.emails")).toBe("Emails");
    expect(translate("no.such.key")).toBe("no.such.key");
  });
});
