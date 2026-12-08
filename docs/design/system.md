# Dashboard design system

Status: **proposal** for the v0.2 dashboard. It covers the visual language, the
tokens, and the components the React app is built from. The screens themselves
are in [ui.md](ui.md). A working static prototype is in
[prototype/](prototype/index.html), and renders are in [screens/](screens/).

Contents:
[Direction](#1-direction) ·
[Principles](#2-principles) ·
[Colour](#3-colour) ·
[Status marks](#4-status-marks) ·
[Type](#5-type) ·
[Space, radius, density](#6-space-radius-density) ·
[Surfaces and elevation](#7-surfaces-and-elevation) ·
[Motion](#8-motion) ·
[Icons](#9-icons) ·
[Brand in the app](#10-brand-in-the-app) ·
[Accessibility](#11-accessibility) ·
[Components](#12-components) ·
[Implementation](#13-implementation)

---

## 1. Direction

**Ink on paper, colour only for what happened to a message.** The dashboard
uses the brand's two values, `#111111` ink and `#FFFFFF` paper, plus a ramp of
untinted greys for everything structural: text, borders, surfaces, buttons,
charts of normal traffic. Colour appears in exactly one role, status, and it
always comes with a shape and a word, so the interface still reads in
monochrome, in print, and for colour-blind readers.

Why this fits herald:

- **The people using it are reading logs.** Developers debug a single message;
  operators scan for the one failure in ten thousand. A neutral screen makes the
  exception the loudest thing on it. That is why charts draw delivered mail in
  grey and only bounces, complaints and failures in colour.
- **The brand is already monochrome.** The trumpet mark has no colour version
  by design. A dashboard with a brand accent colour would contradict it.
- **Dense and keyboard-first.** 13 px base text, 36 px rows, every list
  navigable with `J`/`K`, every screen reachable with `G` + a letter or the
  command palette. Ops people live in the keyboard; developers expect it.
- **Dark is a peer, not a filter.** Dark mode uses the brand ink `#111111` as
  its background and has its own status steps, chosen and contrast-checked
  separately rather than inverted.

What it deliberately avoids: gradient blobs, glass, tinted greys, brand-coloured
primary buttons, cards for everything, emoji, illustration-heavy empty states.

The one place the design spends boldness is the **status mark system**
(section 4) and the two components built on it: the lifecycle strip and the
event timeline. Everything around them stays quiet.

## 2. Principles

1. **Every screen answers "what happened, and what do I do now".** Detail views
   lead with a plain-language explanation (for example *Why it did not
   arrive*) above the raw data.
2. **Show the machine, honestly.** Raw SMTP responses, raw MIME, request and
   response bodies, event names and ids are shown verbatim in mono. Nothing is
   paraphrased away.
3. **The UI is an API client.** Every action is a public API call, and the
   interface offers that call: *Copy as cURL* on lists, details and forms.
4. **Status never relies on colour alone.** Shape + hue + label, everywhere.
5. **One primary action per view.** It is ink on paper (paper on ink in dark).
6. **Nothing dead.** A navigation item, button or field exists only when the
   API behind it ships. Disabled controls say why in text next to them.

## 3. Colour

### 3.1 Neutrals

| Token | Light | Dark | Use |
|---|---|---|---|
| `bg` | `#FFFFFF` | `#111111` | Page and panel background |
| `bg-sunken` | `#FAFAFA` | `#0B0B0B` | Sidebar, table headers, code and raw views |
| `bg-raised` | `#FFFFFF` | `#181818` | Popovers, dialogs, command palette, sticky bars |
| `bg-hover` | `#F4F4F4` | `#1F1F1F` | Row and item hover |
| `bg-selected` | `#EDEDED` | `#262626` | Selected row, current nav item, pressed segment |
| `bg-inverse` | `#111111` | `#EDEDED` | Primary button fill |
| `fg` | `#111111` | `#EDEDED` | Primary text |
| `fg-muted` | `#5C5C5C` | `#A6A6A6` | Secondary text, descriptions |
| `fg-subtle` | `#6B6B6B` | `#8C8C8C` | Labels, metadata, timestamps |
| `fg-faint` | `#A3A3A3` | `#5E5E5E` | Disabled and decorative only, never information |
| `border` | `#E8E8E8` | `#262626` | Dividers, panel and table frames |
| `border-strong` | `#D4D4D4` | `#363636` | Inputs, secondary buttons, chips |
| `ring` | `#111111` | `#EDEDED` | Focus ring, 2 px, 2 px offset |

Text contrast (WCAG 2.x), worst case across every surface it can sit on
(`bg`, `bg-sunken`, `bg-raised`, `bg-hover`, `bg-selected`):

| Token | Light (worst) | Dark (worst) |
|---|---|---|
| `fg` | 16.13 : 1 | 12.93 : 1 |
| `fg-muted` | 5.71 : 1 | 6.22 : 1 |
| `fg-subtle` | 4.55 : 1 | 4.50 : 1 |

Dark text is `#EDEDED`, not pure paper white: 16 : 1 on ink avoids the halation
pure white causes on large dark surfaces while staying far above AA.

### 3.2 Status hues

Five hues plus neutral, each in two tones per theme:

- **mark** - glyphs, bars, chart fills, the top edge of a terminal lifecycle
  step. Target **at least 3 : 1** on every surface (WCAG 1.4.11, graphics).
- **text** - the rare words set in status colour (an SMTP error, "Disables in
  4 d"). Target **at least 4.5 : 1** on every surface.

| Hue | Statuses | Light mark | Light text | Dark mark | Dark text |
|---|---|---|---|---|---|
| neutral | queued, scheduled, suppressed, disabled | `#858585` | `#5C5C5C` | `#7D7D7D` | `#A6A6A6` |
| blue | sending, sent, processing | `#2D6BE4` | `#2256C2` | `#5B97FF` | `#86B1FF` |
| green | delivered, received, verified, succeeded | `#1A9651` | `#157540` | `#2BB56B` | `#5FD998` |
| amber | delayed, soft bounce, retrying, failing, degraded | `#B57800` | `#8F5C08` | `#E9A23B` | `#F0BA62` |
| red | bounced, failed, mismatch | `#DE3B30` | `#BF2B22` | `#EE5A4E` | `#FF8A80` |
| violet | complained | `#8E55E6` | `#7140D0` | `#9A78F0` | `#C0A8FF` |

Measured worst case, which is always on `bg-selected` (light has 4 distinct
surfaces because `bg-raised` equals `bg`; dark has 5):

| Hue | Light mark | Light text | Dark mark | Dark text |
|---|---|---|---|---|
| neutral | 3.15 | 5.71 | 3.68 | 6.22 |
| blue | 4.14 | 5.64 | 5.27 | 7.02 |
| green | 3.25 | 4.91 | 5.71 | 8.55 |
| amber | 3.17 | 4.84 | 6.99 | 8.58 |
| red | 3.76 | 5.00 | 4.47 | 6.63 |
| violet | 3.91 | 5.36 | 4.55 | 7.41 |

Amber is the tight one in light mode; the obvious "amber" (`#D97706`) is
2.9 : 1 on `bg-hover` and fails, so the light step is darker and browner on
purpose.

**Tints.** Banners and the terminal lifecycle step use the mark tone mixed into
the background: `color-mix(in oklab, <mark> 8%, bg)` in light, `14%` in dark.
Body text on a tint stays `fg` / `fg-muted`; status text on a tint measures
5.2 : 1 or better in light and 7.1 : 1 or better in dark (sRGB approximation
of the mix).

**Why violet for complaints.** A complaint is a reputation event, not a
delivery failure: it must not read as "another bounce". Violet also keeps the
chart's complained series separable from red and green under colour-vision
deficiency (below).

### 3.3 Charts

Charts follow the same rule as the rest of the UI: the expected outcome is
neutral and the exceptions carry colour.

| Series | Light | Dark | Notes |
|---|---|---|---|
| Delivered (`chart-base`) | `#8F8F8F` | `#6B6B6B` | 3.2 : 1 / 3.5 : 1 against `bg` |
| Complained | violet mark | violet mark | |
| Bounced | red mark | red mark | |
| Failed or suppressed | 45° hatch in `fg-subtle` | same | texture, not hue |
| Awaiting feedback | `bg-selected` + `border-strong` outline | same | |

Stack order is fixed: delivered, complained, bounced, failed/suppressed,
awaiting. There is no green series; delivered is the neutral baseline.
Validated with the dataviz palette checker (`validate_palette.js`): CVD
separation of adjacent pairs is ΔE 20.6 or more (light) and 19.8 or more
(dark), and the normal-vision floor is 21.9 (light) and 21.8 (dark). The
checker's single "fail" is the chroma floor on `chart-base`, which is the
intended result: delivered is meant to read as grey. Amber is not a chart
series; amber next to green is ΔE 5.8 under protanopia, below the floor.

Every chart has: a legend (always, two or more series), a hover tooltip per
bar or point, a 2 px surface gap between stacked segments, a rounded data end
on the top segment only, recessive grid lines in `border`, and a *Show as
table* toggle. One y-axis, always.

## 4. Status marks

The signature component. A status is drawn as **shape + hue + label**:

| Shape | Meaning | Statuses |
|---|---|---|
| ring | waiting in line | queued |
| dashed ring | waiting on a time or a person | scheduled, pending, draft |
| half-filled ring | in progress | sending, processing |
| ring with dot | handed over, awaiting feedback | sent |
| filled dot | done as intended | delivered, received, processed, routed, verified, succeeded, active |
| triangle | transient trouble, still retrying | delayed, soft bounce, retrying, failing, degraded |
| square | the recipient side rejected it | bounced |
| diamond | spam complaint | complained |
| cross | herald or the pipeline gave up | failed, mismatch, inbound failed |
| slashed ring | blocked on purpose by a rule | suppressed, disabled, revoked, dropped |

Rules:

- Marks are 12 × 12 px SVG, `currentColor`, one per status. The same glyph is
  used in tables, chips, the timeline, the palette, the sidebar counters and
  chart legends.
- The label is always visible except where the row already says it (a timeline
  rail, a sidebar counter); there the SVG carries `role="img"` and an
  `aria-label`.
- Status text stays `fg`. Only the mark is coloured. The status-text tone is
  reserved for one phrase that carries the meaning (an SMTP code, a countdown).
- The mapping lives in one place (`STATUS` in `prototype/js/shell.js`; a
  `statusMeta` record in the app) so a new status is one line, not a hunt.

See it rendered: [screens/system-light.png](screens/system-light.png),
[screens/system-dark.png](screens/system-dark.png).

## 5. Type

**Inter** for the interface, **IBM Plex Mono** for literal machine values.
Both are SIL OFL 1.1, self-hosted (latin + latin-ext subsets for Czech, which
v1.0 i18n targets), no font CDN.

- Inter matches the wordmark (Inter 700, -2/92 tracking), so the app and the
  logo share one voice. It is set with `cv05` (lowercase l with tail) and `cv08`
  (capital I with serifs) on, because addresses and ids are the content:
  `Il1` must never be ambiguous.
- Plex Mono is used **only** for values a user might copy or compare byte for
  byte: ids, event types, header names, DNS values, SMTP responses, raw MIME,
  JSON, query tokens. Never for labels, numbers in tables, or decoration.
- Numbers in tables, stats and timestamps use `tabular-nums`.

| Token | Size / line | Weight | Use |
|---|---|---|---|
| `text-3xl` | 32 / 40 | 600, -0.021em | Onboarding only |
| `text-2xl` | 24 / 32 | 600, -0.019em | Onboarding step titles, stat values |
| `text-xl` | 20 / 28 | 600, -0.011em | Page titles |
| `text-lg` | 16 / 24 | 600 | Empty-state titles, palette input |
| `text-md` | 14 / 20 | 400-600 | Section titles, lead paragraphs, forms |
| `text-sm` | 13 / 20 | 400-500 | **Default**: tables, body, buttons |
| `text-xs` | 12 / 16 | 400-500 | Metadata, help text, table headers |
| `text-2xs` | 11 / 16 | 500 | Nav group labels, axis labels, counters |
| mono | 12 / 18-19 | 400-500 | Machine values (0.923 em inline) |

Sentence case everywhere. No all-caps labels, no tracked-out eyebrows.
Headings use `text-wrap: balance`, paragraphs `text-wrap: pretty`.

## 6. Space, radius, density

**Space** - 4 px grid: `0.5`=2, `1`=4, `1.5`=6, `2`=8, `2.5`=10, `3`=12,
`4`=16, `5`=20, `6`=24, `8`=32, `10`=40, `12`=48, `16`=64. Page gutter 32 px
desktop, 16 px phone. Gap between page sections 24 px.

**Radius** - concentric (outer = inner + padding):

| Token | px | Use |
|---|---|---|
| `radius-xs` | 3 | kbd, small glyph boxes |
| `radius-sm` | 4 | chips, tags, inner segments, copy buttons |
| `radius-md` | 6 | buttons, inputs, nav items, code blocks |
| `radius-lg` | 8 | panels, tables, banners, popovers |
| `radius-xl` | 12 | dialogs, command palette |

**Density**

| Token | px | Use |
|---|---|---|
| `row-compact` | 32 | Summary tables (overview, deliveries) |
| `row` | 36 | **Default** list rows |
| `row-comfortable` | 44 | Opt-in density setting; touch |
| `control-sm` / `control` / `control-lg` | 28 / 32 / 40 | Button and input heights |
| `sidebar-w` | 232 | |
| `topbar-h` | 44 | |
| `aside-w` | 360 | Detail-page side column |

A *Density: compact / comfortable* setting (per user, stored server-side with
the user's preferences) swaps `row`. Phones always use comfortable.

## 7. Surfaces and elevation

- **Borders for structure.** Panels, tables, sidebar and topbar are separated
  by 1 px `border` hairlines on the same background. No shadow on anything
  that does not float.
- **Shadows for elevation only.** Popovers, menus, the command palette, toasts
  and the broadcast send bar use layered shadows:

  ```css
  --shadow-pop:    0 0 0 1px rgb(0 0 0 / .06), 0 2px 4px rgb(0 0 0 / .04), 0 12px 32px -8px rgb(0 0 0 / .16);
  --shadow-dialog: 0 0 0 1px rgb(0 0 0 / .06), 0 4px 8px rgb(0 0 0 / .04), 0 24px 64px -12px rgb(0 0 0 / .24);
  /* dark: a 1px white ring at 8-10% replaces the light ring; shadows go to 60-80% black */
  ```

- **Overlay** behind dialogs: `rgb(17 17 17 / .32)` light, `rgb(0 0 0 / .6)` dark.
- **Selected rows** get `bg-selected` plus a 2 px `fg` inset bar on the leading
  edge, so selection is visible without colour.
- **Test mode** is marked by a 3 px 45° ink hatch under the topbar and *Test*
  pressed in the topbar switch. No colour, unmistakable.

## 8. Motion

| Token | Value | Use |
|---|---|---|
| `ease-out` | `cubic-bezier(0.2, 0, 0, 1)` | Everything |
| `dur-instant` | 80 ms | Row hover |
| `dur-fast` | 120 ms | Colour, background, border changes |
| `dur-base` | 160 ms | Popover and menu enter, switch thumb |
| `dur-slow` | 220 ms | Dialog and palette enter |

- Motion answers an action; nothing animates on its own except the live
  indicator dot and new-row arrival (a single 1 s `bg-hover` fade on the rows
  that arrived, only when the user clicks *show new*).
- Buttons scale to 0.96 on press. Copy buttons cross-fade copy → check with
  scale 0.25 → 1, opacity and 4 px blur.
- Transitions name their properties; never `transition: all`.
- `prefers-reduced-motion: reduce` sets every duration to 0.
- The theme is applied in `<head>` before first paint, so switching never
  animates every surface.

## 9. Icons

[Lucide](https://lucide.dev) (ISC), the shadcn/ui default, via `lucide-react`.
Outline only, 16 px in UI (14 px inline, 20 px in empty states), stroke
1.5 px next to 400-weight text. Icons inherit `currentColor`; states come from
colour, never separate assets. Icons label navigation and actions; they never
replace a word on a primary action. Status marks are herald's own glyphs, not
Lucide icons.

## 10. Brand in the app

- **Sidebar and favicon:** `assets/icon-badge.svg` (the brief's default small
  mark). In dark mode the badge gets a 1 px white 12% ring so it does not
  dissolve into the `#111111` background it shares.
- **Onboarding and sign-in:** the glyph (`icon.svg` / `icon-white.svg`) next to
  the word *herald* set in Inter 700, -0.022em, which is what `logo.svg`
  specifies.
- **Finding, needs a decision:** `logo.svg` and `logo-dark.svg` set the
  wordmark as live SVG `<text>` in Inter. In an `<img>` the page's web fonts do
  not apply, so on any machine without Inter installed the fallback font is
  wider and the word is clipped at the viewBox edge (seen while rendering the
  prototype). Proposal: outline the wordmark to paths in the canonical SVGs.
  Until then the app composes the lockup from the glyph file plus live text, as
  the prototype does.
- Never: brand colour accents, the glyph on a coloured or busy surface, the
  mark as a loading spinner.

## 11. Accessibility

Target is WCAG 2.2 AA (ROADMAP v1.0); the system is built to it from v0.2.

- Contrast as measured in section 3. Status is never colour alone.
- Focus: 2 px `ring` outline with 2 px offset on every interactive element;
  never removed, never colour-only.
- Hit areas: 32 px controls on desktop; copy buttons are 24 px with an
  invisible 36 px hit area; phones use 44 px rows.
- Keyboard: everything reachable; lists support `J`/`K`/`Enter`; dialogs trap
  focus and restore it; `Esc` closes the top layer.
- Tables are real `<table>`s with headers; charts have a table view; the
  timeline is an ordered list; marks have accessible names.
- Live regions: the "N new emails" bar and DNS check results announce politely.
- **Known gap:** input and secondary-button borders (`border-strong`) are
  1.5 : 1. Inputs are identified by their label and placeholder, which WCAG
  allows, but the v1.0 accessibility pass should decide whether to raise an
  `border-input` token to 3 : 1 (`#949494` / `#6E6E6E`).

## 12. Components

Mapped to shadcn/ui primitives (Radix underneath). "Custom" means a herald
component composed from primitives; every one is justified by a screen in
ui.md.

| Component | shadcn/ui base | herald specifics |
|---|---|---|
| App shell | `Sidebar` | Project switcher header, grouped nav, counters with status marks, instance-health footer |
| Project switcher | `DropdownMenu` + `Command` | Search projects, live/test per project, create project |
| Topbar | custom | Breadcrumbs (`Breadcrumb`), Live/Test segmented switch, shortcuts, theme |
| Command palette | `Command` in `Dialog` | Id detection (`em_`, `in_`, `evt_`, `whk_`), grouped results, actions with shortcuts |
| Button | `Button` | Variants: primary (ink), secondary, ghost, danger; sizes sm / md / lg; press scale |
| Segmented control | `ToggleGroup` | Ranges, Live/Test, viewport |
| Input, search | `Input` | Query tokens rendered as chips (`domain:mail.acme.test`) |
| Select | `Select`, `Combobox` (`Popover` + `Command`) | |
| Filter chip | `Toggle` | Status facet with mark and count |
| Tag | `Badge` (outline) | `key=value`, mono |
| Status mark / label | custom | Section 4 |
| Data table | `Table` + TanStack Table | Sticky header, J/K selection, cursor pagination, column picker, density, live-arrival bar, phone stacking |
| Definition list | custom | Key/value with copy and notes |
| Copy button | `Button` (ghost, icon) | Copy → check cross-fade, `aria-live` "Copied" |
| Tabs | `Tabs` | Underline style, counts, state in URL |
| Lifecycle strip | custom | Outbound (§4.2) and inbound (§4.4) pipelines; done, current, terminal, not reached |
| Event timeline | custom | Rail + marks, event type (mono), summary, raw response block, meta row, absolute time + delta, late-event note |
| Banner | `Alert` | Status tint, title, body, actions; one per page at most |
| Stat strip | custom | Divided cells, value, delta, sparkline |
| Chart | Recharts (MIT) or hand SVG | Section 3.3; tooltip via `Tooltip`/`HoverCard` |
| Raw viewer | custom | Line numbers, header-key emphasis, highlighted lines, wrap toggle, go to line, byte-identical badge |
| Code block | custom | JSON, headers, cURL; copy |
| DNS record table | `Table` | Per-record status, copy per value, found-vs-expected diff |
| Check list | custom | Pre-send and setup checks with marks and inline action |
| Stepper | custom | Onboarding rail |
| Dialog, confirm | `Dialog`, `AlertDialog` | Destructive actions require typing the resource name |
| Sheet | `Sheet` | Phone navigation, quick inspectors |
| Toast | `Sonner` | Result of an action, with undo where the API allows |
| Empty / loading / error | custom + `Skeleton` | Every list and detail view; see ui.md §3.8 |
| Keyboard hint | `Kbd` | |
| Switch, checkbox, radio | `Switch`, `Checkbox`, `RadioGroup` | Radio cards for schedule choice |
| Tooltip, hover card | `Tooltip`, `HoverCard` | Absolute timestamps on hover, id previews |
| Code editor | CodeMirror 6 (MIT) | Templates (v0.2), routes (v0.4); not shadcn |

Dependencies beyond shadcn/ui and Radix: `lucide-react` (ISC), TanStack
Table (MIT), Recharts (MIT) or plain SVG, CodeMirror 6 (MIT), `sonner` (MIT),
`cmdk` (MIT, inside `Command`). All permissive, per CONTRIBUTING.

## 13. Implementation

Tokens map to Tailwind v4 `@theme` with CSS variables, so shadcn components
pick them up unchanged:

```css
@import "tailwindcss";

@theme inline {
  --font-sans: "Inter Variable", ui-sans-serif, system-ui, sans-serif;
  --font-mono: "IBM Plex Mono", ui-monospace, monospace;
  --color-background: var(--bg);
  --color-foreground: var(--fg);
  --color-muted: var(--bg-hover);
  --color-muted-foreground: var(--fg-muted);
  --color-border: var(--border);
  --color-input: var(--border-strong);
  --color-ring: var(--ring);
  --color-primary: var(--bg-inverse);
  --color-primary-foreground: var(--fg-inverse);
  --color-st-green: var(--st-green);
  /* ...one line per token in prototype/css/tokens.css */
  --radius-md: 6px;
}
```

The prototype's [`tokens.css`](prototype/css/tokens.css) is the copy-paste
source for the variable values in both themes. Theme preference is stored per
user through the API (so it follows the person between machines), with the
OS preference as default and a `<head>` script applying it before first paint.
