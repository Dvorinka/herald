/* oxlint-disable unicorn/consistent-function-scoping -- auditDom and the token-ratio callback are serialized into the page by evaluate(); their helpers cannot move to module scope. */
import { expect, test, type Page } from "@playwright/test";

// WCAG 2.2 AA guardrail (ROADMAP v1.0). Hand-rolled subset of the automated
// checks (axe-core is MPL-2.0, outside CONTRIBUTING's permissive list):
// names, labels, landmarks/headings, table semantics, target size (>= 24 px,
// WCAG 2.5.8), text contrast (2.4.7 focus indicator is asserted separately),
// plus interaction tests for keyboard flows, focus trap/return, the skip
// link, per-screen titles, and reduced motion. Screen-reader-only behaviour
// cannot be verified headlessly and is not claimed here.

const P = "/p/acme-billing";

const SCREENS: [name: string, path: string, ready: string][] = [
  ["overview", `${P}/overview`, "attn-card"],
  ["analytics", `${P}/analytics`, "analytics-totals"],
  ["costs", `${P}/costs`, "costs-totals"],
  ["emails", `${P}/emails`, "emails-table"],
  ["email detail", `${P}/emails/em_2xK9fQ7mRw4k`, "timeline"],
  ["inbound", `${P}/inbound`, "inbound-table"],
  ["triggers", `${P}/triggers`, "triggers-table"],
  ["domains", `${P}/domains`, "verify"],
  ["providers", `${P}/providers`, "providers-table"],
  ["api keys", `${P}/api-keys`, "api-keys-table"],
  ["connect", `${P}/connect`, "connect-page"],
  ["suppressions", `${P}/suppressions`, "suppressions-table"],
  ["contacts", `${P}/contacts`, "contacts-table"],
  ["webhooks", `${P}/webhooks`, "inspector"],
  ["settings", `${P}/settings`, "project-info"],
  ["settings members", `${P}/settings?tab=members`, "members-table"],
  ["settings limits", `${P}/settings?tab=limits`, "usage-limits-form"],
  ["providers inbound", `${P}/providers?tab=inbound`, "inbound-sources-table"],
  ["events", `${P}/events`, "event-table"],
  ["templates", `${P}/templates`, "template-editor"],
];

/** The checkable subset, run in-page. Returns "rule: detail" strings. */
function auditDom(): string[] {
  const all = (sel: string): Element[] => Array.from(document.querySelectorAll(sel));
  const out: string[] = [];
  const add = (rule: string, detail: string) => out.push(`${rule}: ${detail}`);
  const vis = (el: Element) => {
    const r = el.getBoundingClientRect();
    const cs = getComputedStyle(el);
    return r.width > 0 && r.height > 0 && cs.display !== "none" && cs.visibility !== "hidden";
  };
  const desc = (el: Element) => {
    const tid = el.getAttribute("data-testid");
    const txt = (el.textContent || "").trim().replace(/\s+/g, " ").slice(0, 50);
    return `${el.tagName.toLowerCase()}${tid ? `[${tid}]` : ""} "${txt}"`;
  };
  const accName = (el: Element) =>
    (el.getAttribute("aria-label") || el.getAttribute("aria-labelledby") || el.textContent || "").trim();

  if (!document.documentElement.lang) add("html-has-lang", "missing lang");
  if (!document.title.trim() || document.title.trim() === "herald") add("document-title", `title is "${document.title}"`);
  const mains = document.querySelectorAll("main");
  if (mains.length !== 1) add("landmark-one-main", `found ${mains.length}`);

  const hs = all("h1,h2,h3,h4,h5,h6").filter(vis);
  const h1s = hs.filter((h) => h.tagName === "H1");
  if (h1s.length !== 1) add("page-has-one-h1", `count ${h1s.length}`);
  let prev = 0;
  for (const h of hs) {
    const lvl = Number(h.tagName[1]);
    if (prev && lvl > prev + 1) add("heading-order", `${desc(h)} jumps h${prev}->h${lvl}`);
    prev = lvl;
  }
  const seenIds = new Set<string>();
  for (const el of all("[id]")) {
    if (seenIds.has(el.id)) add("duplicate-id", `#${el.id}`);
    seenIds.add(el.id);
  }
  for (const img of all("img")) {
    if (vis(img) && !img.hasAttribute("alt")) add("image-alt", desc(img));
  }
  for (const svg of all("svg")) {
    if (!vis(svg) || svg.closest('[aria-hidden="true"]')) continue;
    const hidden = svg.getAttribute("aria-hidden") === "true";
    const labelled = svg.getAttribute("aria-label") || svg.querySelector("title");
    if (!hidden && svg.getAttribute("role") !== "img" && !labelled) add("svg-no-text-alternative", desc(svg));
    if (svg.getAttribute("role") === "img" && !labelled) add("svg-role-img-no-label", desc(svg));
  }
  for (const f of all("iframe")) {
    if (vis(f) && !f.getAttribute("title")) add("iframe-title", desc(f));
  }
  for (const b of all("button, [role=button], [role=switch], [role=tab], a[href]")) {
    if (!vis(b)) continue;
    const isLink = b.tagName === "A";
    if (!accName(b)) add(isLink ? "link-name" : "button-name", desc(b));
  }
  // SAFETY: filter(Boolean) above guarantees only non-null strings remain.
  const labelledByFor = new Set(all("label").map((l) => l.getAttribute("for")).filter(Boolean) as string[]);
  for (const el of all("input, select, textarea")) {
    if (!vis(el)) continue;
    const type = (el.getAttribute("type") || "").toLowerCase();
    if (["hidden", "submit", "button", "image", "reset"].includes(type)) continue;
    const labelled =
      el.getAttribute("aria-label") || el.getAttribute("aria-labelledby") || (el.id && labelledByFor.has(el.id)) || el.closest("label");
    if (!labelled) add("label", desc(el));
  }
  for (const el of all("[tabindex]")) {
    if (Number(el.getAttribute("tabindex")) > 0) add("tabindex-positive", desc(el));
  }
  for (const el of all('[aria-hidden="true"]')) {
    if (!vis(el)) continue;
    const f = el.querySelector("button:not([disabled]), a[href], input:not([disabled]), select, textarea, [tabindex]:not([tabindex='-1'])");
    if (f) add("aria-hidden-focus", `${desc(el)} contains ${desc(f)}`);
  }
  for (const t of all("table")) {
    if (!vis(t)) continue;
    if (!(t.getAttribute("aria-label") || t.getAttribute("aria-labelledby") || t.querySelector("caption")))
      add("table-no-name", desc(t));
    for (const th of Array.from(t.querySelectorAll("th"))) {
      if (!th.hasAttribute("scope")) add("th-missing-scope", desc(th));
    }
  }
  // Selection-pattern rows (aria-selected) must be keyboard-operable: focusable
  // row, or a focusable/linked control inside. J/K+Enter is covered by the
  // keyboard-flow tests below.
  for (const tr of all("tbody tr")) {
    if (!vis(tr) || !tr.hasAttribute("aria-selected")) continue;
    const focusable = tr.querySelector("a[href], button:not([disabled]), input, [tabindex]");
    if (!focusable && !tr.hasAttribute("tabindex")) add("row-not-keyboard-operable", desc(tr));
  }
  for (const el of all("button, a[href], input, select, textarea, [role=switch], [role=tab]")) {
    if (!vis(el) || getComputedStyle(el).display === "inline") continue;
    const r = el.getBoundingClientRect();
    if (r.width < 24 || r.height < 24) add("target-size-min", `${desc(el)} ${Math.round(r.width)}x${Math.round(r.height)}`);
  }
  const parse = (s: string) => {
    const m = /rgba?\(([^)]+)\)/.exec(s);
    if (!m) return null;
    const p = (m[1] ?? "").split(",").map((x) => parseFloat(x));
    return { r: p[0] ?? 0, g: p[1] ?? 0, b: p[2] ?? 0, a: p[3] ?? 1 };
  };
  const lum = ({ r, g, b }: { r: number; g: number; b: number }) => {
    const f = (c: number) => {
      c /= 255;
      return c <= 0.03928 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4);
    };
    return 0.2126 * f(r) + 0.7152 * f(g) + 0.0722 * f(b);
  };
  const ratio = (a: { r: number; g: number; b: number }, b: { r: number; g: number; b: number }) => {
    const sorted = [lum(a), lum(b)].toSorted((p, q) => q - p);
    return ((sorted[0] ?? 0) + 0.05) / ((sorted[1] ?? 0) + 0.05);
  };
  const effBg = (el: Element) => {
    let node: Element | null = el;
    while (node && node !== document.body) {
      const cs = getComputedStyle(node);
      if (cs.backgroundImage !== "none") return null;
      const c = parse(cs.backgroundColor);
      if (c && c.a >= 0.99) return c;
      if (c && c.a > 0) {
        let under: Element | null = node.parentElement;
        while (under) {
          const uc = parse(getComputedStyle(under).backgroundColor);
          if (uc && uc.a >= 0.99)
            return { r: c.r * c.a + uc.r * (1 - c.a), g: c.g * c.a + uc.g * (1 - c.a), b: c.b * c.a + uc.b * (1 - c.a) };
          under = under.parentElement;
        }
        return { r: 255, g: 255, b: 255 };
      }
      node = node.parentElement;
    }
    return parse(getComputedStyle(document.body).backgroundColor);
  };
  const seen = new Set<string>();
  for (const el of all("body *")) {
    if (!vis(el) || el.closest('[aria-hidden="true"]')) continue;
    if (!Array.from(el.childNodes).some((n) => n.nodeType === 3 && n.textContent?.trim())) continue;
    const cs = getComputedStyle(el);
    const fg = parse(cs.color);
    const bg = effBg(el);
    if (!fg || !bg) continue;
    const fs = parseFloat(cs.fontSize);
    const large = fs >= 24 || (fs >= 18.66 && Number(cs.fontWeight) >= 700);
    const need = large ? 3 : 4.5;
    const r = ratio(fg, bg);
    if (r < need) {
      const key = `${Math.round(r * 100)}|${desc(el)}`;
      if (!seen.has(key)) {
        seen.add(key);
        add("color-contrast", `${r.toFixed(2)}:1 need ${need} ${desc(el)}`);
      }
    }
  }
  return out;
}

/** Signed-out mock state (see auth.spec.ts): the mock's auth rides in a cookie. */
async function signedOut(page: Page) {
  const base = test.info().project.use.baseURL;
  if (!base) throw new Error("no baseURL in the dashboard project config");
  await page.context().addCookies([{ name: "herald_mock_state", value: "out", url: base }]);
}

for (const theme of ["light", "dark"] as const) {
  test.describe(`audit ${theme}`, () => {
    test.use({ viewport: { width: 1440, height: 900 }, colorScheme: theme });
    for (const [name, path, ready] of SCREENS) {
      test(`${name} has no automated a11y violations`, async ({ page }) => {
        await page.goto(`${path}${path.includes("?") ? "&" : "?"}theme=${theme}`);
        await expect(page.getByTestId(ready).first()).toBeVisible();
        const violations = await page.evaluate(auditDom);
        expect(violations, violations.join("\n")).toEqual([]);
      });
    }

    test("design tokens meet contrast floors in this theme", async ({ page }) => {
      await page.goto(`${P}/overview?theme=${theme}`);
      await expect(page.getByTestId("attn-card").first()).toBeVisible();
      const ratios = await page.evaluate(() => {
        const root = getComputedStyle(document.documentElement);
        const hex = (name: string) => {
          const v = root.getPropertyValue(name).trim();
          const m = /^#([0-9a-f]{3}|[0-9a-f]{6})$/i.exec(v);
          if (!m) throw new Error(`token ${name} is not hex: "${v}"`);
          const digits = m[1]!.length === 3 ? [...m[1]!].map((c) => c + c).join("") : m[1]!;
          return [0, 2, 4].map((i) => parseInt(digits.slice(i, i + 2), 16));
        };
        const lum = (rgb: number[]) => {
          const f = (c: number) => {
            c /= 255;
            return c <= 0.03928 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4);
          };
          return 0.2126 * f(rgb[0]!) + 0.7152 * f(rgb[1]!) + 0.0722 * f(rgb[2]!);
        };
        const ratio = (a: string, b: string) => {
          const sorted = [lum(hex(a)), lum(hex(b))].toSorted((p, q) => q - p);
          return ((sorted[0] ?? 0) + 0.05) / ((sorted[1] ?? 0) + 0.05);
        };
        return {
          "fg on bg": ratio("--fg", "--bg"),
          "fg-muted on bg-selected": ratio("--fg-muted", "--bg-selected"),
          "fg-subtle on bg-selected": ratio("--fg-subtle", "--bg-selected"),
          "border-strong on bg (1.4.11)": ratio("--border-strong", "--bg"),
          "azure-text on bg-selected": ratio("--azure-text", "--bg-selected"),
          "vert-text on bg-selected": ratio("--vert-text", "--bg-selected"),
          "or-text on bg-selected": ratio("--or-text", "--bg-selected"),
          "gules-text on bg-selected": ratio("--gules-text", "--bg-selected"),
          "purpure-text on bg-selected": ratio("--purpure-text", "--bg-selected"),
          "hero-muted on hero-bg": ratio("--hero-muted", "--hero-bg"),
        };
      });
      for (const [pair, value] of Object.entries(ratios)) {
        const floor = pair.startsWith("border-strong") ? 3 : 4.5;
        expect(value, `${pair} = ${value.toFixed(2)}:1, floor ${floor}:1`).toBeGreaterThanOrEqual(floor);
      }
    });
  });
}

for (const theme of ["light", "dark"] as const) {
  test.describe(`audit mobile ${theme}`, () => {
    test.use({ viewport: { width: 390, height: 844 }, colorScheme: theme });
    for (const [name, path, ready] of [
      ["overview", `${P}/overview`, "attn-card"],
      ["emails", `${P}/emails`, "emails-table"],
      ["connect", `${P}/connect`, "connect-page"],
    ] as const) {
      test(`${name} has no automated a11y violations at 390px in ${theme}`, async ({ page }) => {
        await page.goto(`${path}?theme=${theme}`);
        await expect(page.getByTestId(ready).first()).toBeVisible();
        const violations = await page.evaluate(auditDom);
        expect(violations, violations.join("\n")).toEqual([]);
      });
    }
  });
}

test("single-workspace settings hides Instance nav and has no automated a11y violations", async ({ page }) => {
  const base = test.info().project.use.baseURL;
  if (!base) throw new Error("no baseURL in the dashboard project config");
  await page.context().addCookies([{ name: "herald_mock_state", value: "no-projects", url: base }]);
  await page.goto("/settings?theme=light");
  await expect(page.getByTestId("workspace-links")).toBeVisible();
  await expect(page.getByTestId("nav-projects")).toHaveCount(0);
  await expect(page.getByTestId("nav-organizations")).toHaveCount(0);
  const violations = await page.evaluate(auditDom);
  expect(violations, violations.join("\n")).toEqual([]);
});

test("login screen is labelled and titled", async ({ page }) => {
  await signedOut(page);
  await page.goto("/login");
  await expect(page.getByTestId("login-email")).toBeVisible();
  await expect(page).toHaveTitle("Sign in to herald");
  const violations = await page.evaluate(auditDom);
  expect(violations, violations.join("\n")).toEqual([]);
});

test("search fields show a focus indicator on their wrapper (2.4.7)", async ({ page }) => {
  await page.goto(`${P}/emails?theme=light`);
  await expect(page.getByTestId("emails-table")).toBeVisible();
  const before = await page.evaluate(() => {
    const input = document.querySelector('[data-testid="email-search"]');
    return input?.closest("form") ? getComputedStyle(input.closest("form")!).borderTopColor : "";
  });
  await page.keyboard.press("/");
  await expect(page.getByTestId("email-search")).toBeFocused();
  const after = await page.evaluate(() => {
    const input = document.querySelector('[data-testid="email-search"]');
    return input?.closest("form") ? getComputedStyle(input.closest("form")!).borderTopColor : "";
  });
  expect(after).not.toBe(before);
});

test("skip link is first and lands focus on main; titles name the screen", async ({ page }) => {
  await page.goto(`${P}/overview?theme=light`);
  await expect(page.getByTestId("attn-card").first()).toBeVisible();
  await expect(page).toHaveTitle("Overview · herald");
  await page.keyboard.press("Tab");
  await expect(page.getByRole("link", { name: "Skip to content" })).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(page.locator("main")).toBeFocused();
});

test("keyboard-only: login, then emails list J/K/Enter and detail, then back", async ({ page }) => {
  await signedOut(page);
  await page.goto("/login");
  await page.getByTestId("login-email").focus();
  await page.keyboard.type("sam@acme.test");
  await page.keyboard.press("Tab");
  await expect(page.getByTestId("login-password")).toBeFocused();
  await page.keyboard.type("correct horse battery");
  await page.keyboard.press("Tab"); // TOTP field
  await page.keyboard.press("Tab"); // submit
  await expect(page.getByTestId("login-submit")).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`${P}/overview`));
  await expect(page).toHaveTitle("Overview · herald");

  await page.goto(`${P}/emails`);
  await expect(page.getByTestId("emails-table")).toBeVisible();
  await page.keyboard.press("/");
  await expect(page.getByTestId("email-search")).toBeFocused();
  await page.keyboard.type("status:bounced");
  await page.keyboard.press("Enter");
  const rows = page.getByTestId("emails-table").locator("tbody tr");
  await expect(rows.first()).toBeVisible();
  // Reload so focus starts on the body: J/K stay out of fields by design, and
  // the search input still holds focus after filtering.
  await page.goto(page.url());
  await expect(rows.first()).toBeVisible();
  await page.keyboard.press("j");
  await expect(rows.nth(1)).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/\/emails\/em_/);
  await expect(page).toHaveTitle("Email · herald");
  await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
  // Esc on a detail returns to the list (ui.md 1.5).
  await page.keyboard.press("Escape");
  await expect(page.getByTestId("emails-table")).toBeVisible();
});

test("palette: opens by keyboard, closes with Esc, focus returns to its button", async ({ page }) => {
  await page.goto(`${P}/overview?theme=light`);
  await expect(page.getByTestId("attn-card").first()).toBeVisible();
  const search = page.getByRole("button", { name: "Search or jump to", exact: true });
  await search.focus();
  await page.keyboard.press("Enter");
  await expect(page.getByPlaceholder("Search emails, open an id, or type a command")).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(search).toBeFocused();
});

test("tabs: arrow keys move selection and the panel follows its tab", async ({ page }) => {
  await page.goto(`${P}/settings?theme=light`);
  await expect(page.getByTestId("project-info")).toBeVisible();
  const project = page.getByRole("tab", { name: "Project" });
  const members = page.getByRole("tab", { name: "Members" });
  await project.focus();
  await page.keyboard.press("ArrowLeft"); // wraps to the last tab (Audit log)
  await expect(page.getByRole("tab", { name: "Audit log" })).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("ArrowRight");
  await expect(project).toHaveAttribute("aria-selected", "true");
  await members.focus();
  await page.keyboard.press("Enter");
  const panelId = await members.getAttribute("aria-controls");
  expect(panelId).toBeTruthy();
  await expect(page.locator(`#${panelId}`)).toHaveAttribute("role", "tabpanel");
  await expect(page.locator(`#${panelId}`)).toBeVisible();
  await expect(page.getByTestId("members-table")).toBeVisible();
});

test("dialog: focus enters, Tab stays inside, Esc returns focus to the trigger", async ({ page }) => {
  await page.goto(`${P}/settings?theme=light`);
  await expect(page.getByTestId("project-info")).toBeVisible();
  const opener = page.getByTestId("security-open");
  await opener.focus();
  await page.keyboard.press("Enter");
  const dialog = page.getByRole("dialog");
  await expect(dialog).toBeVisible();
  const focusInsideDialog = () =>
    page.evaluate(() => {
      const a = document.activeElement;
      return a ? a.closest('[role="dialog"]') !== null : false;
    });
  // Focus moves into the dialog asynchronously (open transition); wait
  // for it rather than racing the first Tab.
  await expect.poll(focusInsideDialog).toBe(true);
  for (let i = 0; i < 8; i++) await page.keyboard.press("Tab");
  await expect.poll(focusInsideDialog).toBe(true);
  await page.keyboard.press("Escape");
  await expect(dialog).toBeHidden();
  await expect(opener).toBeFocused();
});

test("template version rows are keyboard-operable", async ({ page }) => {
  await page.goto(`${P}/templates?theme=light`);
  await expect(page.getByTestId("template-editor")).toBeVisible();
  const rows = page.getByTestId("version-row");
  await expect(rows.first()).toBeVisible();
  const second = rows.nth(1);
  await second.focus();
  await expect(second).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(second).toHaveAttribute("aria-selected", "true");
});

test("template block editor has no automated a11y violations and is keyboard-operable", async ({ page }) => {
  await page.goto(`${P}/templates?theme=light`);
  const editor = page.getByTestId("template-editor");
  await expect(editor).toBeVisible();
  await editor.getByRole("button", { name: "Blocks" }).click();
  await editor.getByTestId("add-block-heading").click();
  await editor.getByTestId("add-block-button").click();
  await expect(editor.getByTestId("block-editor")).toBeVisible();
  const violations = await page.evaluate(auditDom);
  expect(violations, violations.join("\n")).toEqual([]);
  // Focus lands on the newest block's select button after adding.
  await expect(page.locator('[data-testid^="block-select-"]').last()).toBeFocused();
});

test("inbox addresses dialog traps focus, labels its controls and returns focus on Esc", async ({ page }) => {
  await page.goto(`${P}/inbound?theme=light`);
  await expect(page.getByTestId("inbound-table")).toBeVisible();
  const opener = page.getByTestId("open-inbound-addresses");
  await opener.click();
  const dialog = page.getByTestId("inbound-addresses-dialog");
  await expect(dialog).toBeVisible();
  await expect(dialog.getByTestId("inbound-addresses-table")).toBeVisible();
  const focusInsideDialog = () => page.evaluate(() => document.activeElement?.closest('[role="dialog"]') !== null);
  await expect.poll(focusInsideDialog).toBe(true);
  await expect(dialog.getByLabel("Receiving domain")).toBeVisible();
  await expect(dialog.getByLabel("Expires")).toBeVisible();
  for (let i = 0; i < 6; i++) await page.keyboard.press("Tab");
  await expect.poll(focusInsideDialog).toBe(true);
  await page.keyboard.press("Escape");
  await expect(dialog).toBeHidden();
  await expect(opener).toBeFocused();
});

test.describe("mobile drawer", () => {
  test.use({ viewport: { width: 390, height: 844 }, colorScheme: "light" });
  test("opens, has a Close button, and Esc returns focus to the menu button", async ({ page }) => {
    await page.goto(`${P}/overview?theme=light`);
    await expect(page.getByTestId("attn-card").first()).toBeVisible();
    const menu = page.getByRole("button", { name: "Open navigation" });
    await menu.click();
    await expect(page.getByRole("dialog")).toBeVisible();
    await expect(page.getByRole("button", { name: "Close" })).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(page.getByRole("dialog")).toBeHidden();
    await expect(menu).toBeFocused();
  });
});

test.describe("reduced motion", () => {
  test.use({ reducedMotion: "reduce" });
  test("the hero figure is at its value at once, not counted up", async ({ page }) => {
    await page.goto(`${P}/overview?theme=light`);
    const hero = page.getByTestId("hero-figure");
    await expect(hero).toBeVisible();
    const first = (await hero.textContent())?.trim();
    await page.waitForTimeout(1_200);
    const later = (await hero.textContent())?.trim();
    expect(first).toBeTruthy();
    expect(first).toBe(later);
  });
});
