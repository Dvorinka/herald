# Dashboard design system

Status: **shipped** - the system the React dashboard in `web/` is built from (kept current per ROADMAP §6). It covers the visual language, the
tokens, and the components the React app is built from. The screens themselves
are in [ui.md](ui.md), and live renders live under `docs/web/screens/` and
`docs/web/showcase/`.

Contents:
[Direction](#1-direction) ·
[Principles](#2-principles) ·
[Colour](#3-colour) ·
[Status marks](#4-status-marks) ·
[Devices](#5-devices) ·
[Type](#6-type) ·
[Space, radius, density](#7-space-radius-density) ·
[Surfaces and elevation](#8-surfaces-and-elevation) ·
[Motion](#9-motion) ·
[Icons](#10-icons) ·
[Brand in the app](#11-brand-in-the-app) ·
[Accessibility](#12-accessibility) ·
[Components](#13-components) ·
[Implementation](#14-implementation)

---

## 1. Direction

**Heraldry for mail.** A herald proclaims; heraldry is the visual system heralds
kept. The dashboard borrows three things from it and nothing else:

1. **Ink and paper.** The brand's two values, `#111111` and `#FFFFFF`, plus
   untinted greys carry every structural element: text, borders, surfaces,
   buttons, the normal flow of mail in charts.
2. **Tinctures with hatching.** Status colour comes from six heraldic
   tinctures (argent, azure, vert, or, gules, purpure) plus sable, the ink. Each
   one has its own hatch pattern, after the Petra Sancta convention heralds use
   to print colour in black and white. Wherever a tincture fills an area (a
   meter segment, an exception bar, a terminal step, a seal) it is hatched, so
   status survives grayscale, print, projectors and colour-blind readers.
3. **The call.** The trumpet's sound, drawn as an ordered dither radiating from
   the bell of the mark. It appears in exactly two places, the overview hero
   and the onboarding rail, so it stays an event. Everywhere else the mark is
   quiet: plain ink, a blazon, a pennant.

Why this fits herald:

- **It is the name.** A generic monochrome dashboard could belong to any
  product. Tinctures, hatching and the call can only be herald's, and they come
  from the same root as the name and the trumpet mark.
- **The people using it are reading logs.** Developers debug one message;
  operators scan for the one failure in ten thousand. A neutral screen with
  hatched exceptions makes the exception the loudest thing on it.
- **The brand is monochrome.** The mark has no colour version by design. The
  dither and the hatching are ways to be expressive in ink alone.
- **Roomy, still keyboard-first.** 14 px body text, 56 px two-line rows, one
  headline figure per screen and generous gaps. Every list is still navigable
  with `J`/`K` and every screen reachable with `G` + a letter or the command
  palette.
- **Dark is a peer, not a filter.** Dark mode uses the brand ink as its
  background and has its own tincture steps, chosen and contrast-checked
  separately rather than inverted.

What it deliberately avoids: gradient blobs, glass, tinted greys, brand-coloured
primary buttons, a dashboard made only of identical cards, emoji, mascots, and
illustration that is not built from the mark.

The design spends its boldness in one place per screen: a **device** (section
5) such as the hero, a seal, a countdown or a journey. Everything around it
stays quiet.

## 2. Principles

1. **Every screen answers "what happened, and what do I do now".** Detail views
   lead with a journey and a plain-language notice (for example *The mailbox
   does not exist*) above the raw data.
2. **One device carries the page.** Each screen has one visual that explains
   its state at a glance. The rest is text, lists and whitespace.
3. **Fewer facts, larger.** Show the four numbers that matter, big, and put the
   other fourteen behind *All fields*, a tab or a link.
4. **Show the machine, honestly.** Raw SMTP responses, raw MIME, request and
   response bodies, event names and ids are shown verbatim in mono. Nothing is
   paraphrased away; it is just not shown first.
5. **The UI is an API client.** Every action is a public API call, and the
   interface offers that call: *Copy as cURL* on lists, details and forms.
6. **Status never relies on colour alone.** Shape + tincture + label for marks;
   hatch + tincture + legend for fills.
7. **One primary action per view.** It is ink on paper (paper on ink in dark).
8. **Nothing dead.** A navigation item, button or field exists only when the
   API behind it ships. Disabled controls say why in text next to them.

## 3. Colour

### 3.1 Neutrals

| Token | Light | Dark | Use |
|---|---|---|---|
| `bg` | `#FFFFFF` | `#111111` | Page and card background |
| `bg-sunken` | `#FAFAFA` | `#0C0C0C` | Sidebar, code, raw views, preview well |
| `bg-raised` | `#FFFFFF` | `#181818` | Popovers, dialogs, command palette |
| `bg-hover` | `#F4F4F4` | `#1C1C1C` | Row and item hover |
| `bg-selected` | `#EDEDED` | `#262626` | Selected row, current nav item, pressed segment, off ticks |
| `bg-inverse` | `#111111` | `#EDEDED` | Primary button fill, pressed chip |
| `fg` | `#111111` | `#EDEDED` | Primary text, sable |
| `fg-muted` | `#5C5C5C` | `#A6A6A6` | Secondary text, descriptions |
| `fg-subtle` | `#6B6B6B` | `#8C8C8C` | Labels, metadata, timestamps |
| `fg-faint` | `#A3A3A3` | `#5E5E5E` | Disabled and decorative only, never information |
| `border` | `#EBEBEB` | `#232323` | Dividers, card and table frames |
| `border-strong` | `#D4D4D4` | `#363636` | Inputs, secondary buttons, chips, dashed "not yet" outlines |
| `ring` | `#111111` | `#EDEDED` | Focus ring, 2 px, 2 px offset |
| `hero-bg` | `#111111` | `#181818` | The ink hero card, onboarding rail, broadcast send bar |
| `hero-fg` / `hero-muted` | `#FFFFFF` / `#A6A6A6` | `#EDEDED` / `#A6A6A6` | Text on `hero-bg` |

Text contrast (WCAG 2.x), worst case across every surface it can sit on
(`bg`, `bg-sunken`, `bg-raised`, `bg-hover`, `bg-selected`):

| Token | Light (worst) | Dark (worst) |
|---|---|---|
| `fg` | 16.13 : 1 | 12.93 : 1 |
| `fg-muted` | 5.71 : 1 | 6.22 : 1 |
| `fg-subtle` | 4.55 : 1 | 4.50 : 1 |
| `hero-muted` on `hero-bg` | 7.76 : 1 | 7.29 : 1 |

Dark text is `#EDEDED`, not pure white: 16 : 1 on ink avoids the halation pure
white causes on large dark surfaces while staying far above AA. In dark mode
the hero card goes one step lighter than the page (`#181818`) so it still reads
as a card.

### 3.2 Tinctures

Six tinctures plus sable. Each has two tones per theme:

- **mark** - glyphs, hatching, chart fills, meter segments, seals. Target **at
  least 3 : 1** on every surface (WCAG 1.4.11, graphics).
- **text** - the rare words set in a tincture (an SMTP code, a countdown).
  Target **at least 4.5 : 1** on every surface.

| Tincture | Means | Statuses | Light mark | Light text | Dark mark | Dark text |
|---|---|---|---|---|---|---|
| argent | neutral | queued, scheduled, suppressed, disabled, pending, draft | `#858585` | `#5C5C5C` | `#7D7D7D` | `#A6A6A6` |
| azure | in flight | sending, sent, processing | `#2D6BE4` | `#2256C2` | `#5B97FF` | `#86B1FF` |
| vert | done | delivered, received, routed, verified, succeeded | `#1A9651` | `#157540` | `#2BB56B` | `#5FD998` |
| or | transient | delayed, soft bounce, retrying, failing, degraded, paused | `#B57800` | `#8F5C08` | `#E9A23B` | `#F0BA62` |
| gules | rejected | bounced, failed, mismatch | `#DE3B30` | `#BF2B22` | `#EE5A4E` | `#FF8A80` |
| purpure | complaint | complained | `#8E55E6` | `#7140D0` | `#9A78F0` | `#C0A8FF` |
| sable | ink | the brand, the expected, "stopped" in charts | `fg` | `fg` | `fg` | `fg` |

Measured worst case, which is always on `bg-selected`:

| Tincture | Light mark | Light text | Dark mark | Dark text |
|---|---|---|---|---|
| argent | 3.15 | 5.71 | 3.68 | 6.22 |
| azure | 4.14 | 5.64 | 5.27 | 7.02 |
| vert | 3.25 | 4.91 | 5.71 | 8.55 |
| or | 3.17 | 4.84 | 6.99 | 8.58 |
| gules | 3.76 | 5.00 | 4.47 | 6.63 |
| purpure | 3.91 | 5.36 | 4.55 | 7.41 |

On the ink hero card the light marks measure 4.1 : 1 or better (purpure is the
lowest), the dark marks 5.2 : 1 or better.

Or is the tight one in light mode: the obvious amber (`#D97706`) is 2.9 : 1 on
`bg-hover` and fails, so the light step is darker and browner on purpose.

**Tints.** Notices and hatched fills sit on the mark tone mixed into the
background: `color-mix(in oklab, <mark> 7%, bg)` for notice backgrounds in light
and `12%` in dark (`--tint-strength`), `20%` under a hatch. Body text on a tint
stays `fg` / `fg-muted`.

**Why purpure for complaints.** A complaint is a reputation event, not a
delivery failure; it must not read as "another bounce". Purpure also keeps the
complained series separable from gules under colour-vision deficiency.

**Naming.** The tinctures are named in code (`t-vert`, `--gules`) and in this
document, not in the UI. Users see *Delivered*, *Bounced*, *Failing*.

### 3.3 Hatching

Each tincture's fill carries a hatch drawn in its mark tone over a 20% tint.
The patterns follow Petra Sancta, so anyone who has seen a black-and-white coat
of arms already knows the code, and the rest can read the legend:

| Tincture | Hatch | CSS (`--pat`, in `currentColor`) |
|---|---|---|
| argent | plain | none; fills use `chart-base` |
| azure | horizontal lines | `repeating-linear-gradient(0deg, currentColor 0 1.5px, transparent 1.5px 4.5px)` |
| vert | diagonal, 45° | `repeating-linear-gradient(45deg, currentColor 0 1.5px, transparent 1.5px 5px)` |
| or | dots | `radial-gradient(circle, currentColor 1.1px, transparent 1.6px) 0 0 / 4.5px 4.5px` |
| gules | vertical lines | `repeating-linear-gradient(90deg, currentColor 0 1.5px, transparent 1.5px 4.5px)` |
| purpure | diagonal, -45° | `repeating-linear-gradient(-45deg, currentColor 0 1.5px, transparent 1.5px 5px)` |
| sable | crosshatch | horizontal + vertical 1 px lines, 4 px apart |

Rules:

- Hatching is for **areas** (8 px and up in both directions, or a 10 px edge
  band). Glyphs and thin ticks stay solid.
- A hatched area always has a legend or a label next to it.
- The expected outcome is never hatched: delivered mail is plain argent, the
  audience of a broadcast is sable. Exceptions carry the texture.
- The edge band of a notice and the terminal node of a journey use the hatch
  as an accent; the text inside stays in neutrals.

### 3.4 Charts

The expected outcome is neutral, the exceptions carry tinctures and hatching,
and two measures on different scales get two charts, never two axes.

| Series | Fill | Notes |
|---|---|---|
| Volume (sent per hour) | **Terrain**: 5-6 px cells, solid along the top edge, thinning towards the ground by the ordered matrix | Its own scale, 0 to the rounded maximum |
| Delivered (`chart-base`) | `#8F8F8F` / `#6B6B6B`, plain | 3.2 : 1 / 3.5 : 1 against `bg` |
| Bounced | gules, vertical hatch | |
| Complained | purpure, -45° hatch | |
| Failed or suppressed | sable crosshatch | Texture, not a hue |
| Awaiting feedback | `bg-selected` + `border-strong` outline | |

- **One cell, everywhere.** Every chart is built from the same square cell the
  call is drawn with. No smooth areas, no hairline charts, no library look.
  `web/src/lib/cells.ts` has the matrix, the sampling and the sharing of cells
  between parts (a part that happened at all always gets one cell).
- **Sent per hour** is a terrain. Exceptions (bounced, complained, failed) hang
  below the ground line on their own scale, aligned to the same hours. Pointer
  or arrow keys move the readout; at rest it names the peak.
- **Rates against a limit** (bounce rate, complaint rate) are cell gauges with
  the alert threshold as a long ink tick. A cap (SMS per day, warm-up) is a row
  of cells that fills and turns or from 80%.
- **Parts of a whole** (outcomes, audience, suppressions, providers) are cell
  meters with a legend that carries the numbers.
- **The latest items** on a list screen are one strip of cells, newest on the
  right, each a link, with a tally of how they ended.
- **Settings with a limit** show what the typed number does in an ink panel
  beside the form: days kept, distance to an alert, one minute of requests.
- **Activity over time per item** (webhook deliveries, the email pulse) is a
  tick strip: one tick per interval or message, tincture per outcome,
  `bg-selected` for "nothing happened".

Stack order is fixed: delivered, complained, bounced, failed/suppressed,
awaiting. There is no vert series; delivered is the neutral baseline.
Validated with the dataviz palette checker: CVD
separation of adjacent pairs is ΔE 20.6 or more (light) and 19.8 or more
(dark), and the normal-vision floor is 21.9 (light) and 21.8 (dark). The
checker's single "fail" is the chroma floor on `chart-base`, which is the
intended result: delivered is meant to read as grey. Or is not a chart series;
or next to vert is ΔE 5.8 under protanopia, below the floor. The hatching adds
a second channel on top of these numbers.

Every chart has a legend (two or more series), a hover tooltip per bar or
point, recessive grid lines in `border`, and a *Show as table* toggle.

## 4. Status marks

A status is drawn as **shape + tincture + label**:

| Shape | Meaning | Statuses |
|---|---|---|
| ring | waiting in line | queued, attempt |
| dashed ring | waiting on a time or a person | scheduled, pending, draft, next |
| half-filled ring | in progress | sending, processing |
| ring with dot | handed over, awaiting feedback | sent |
| filled dot | done as intended | delivered, received, processed, routed, verified, succeeded, active |
| triangle | transient trouble, still retrying | delayed, soft bounce, retrying, failing, degraded |
| square | the recipient side rejected it | bounced |
| diamond | spam complaint | complained |
| cross | herald or the pipeline gave up | failed, mismatch, inbound failed |
| slashed ring | blocked on purpose by a rule | suppressed, disabled, revoked, dropped |

Rules:

- Marks are 12 × 12 px SVG in `currentColor`, coloured by a `t-<tincture>`
  class. The same glyph is used in tables, chips, pills, the journey, the
  timeline, the palette, the sidebar counters and chart legends.
- The label is always visible except where the row already says it (a timeline
  rail, a journey node, a sidebar counter); there the SVG carries `role="img"`
  and an `aria-label`.
- Status text stays `fg`. Only the mark is coloured.
- The mapping lives in one place (a single status table in `web/src/components/brand/marks.tsx`; a
  `statusMeta` record in the app) so a new status is one line.

## 5. Devices

The visuals that carry a screen. Each one is built from ink, tinctures and
hatching; none needs a chart library.

| Device | What it shows | Used on |
|---|---|---|
| **Hero** ("proclamation") | An ink card with the call radiating from the glyph, one 72 px figure and up to four facts | Overview |
| **The call** | Ordered (Bayer 8 × 8) dither on `<canvas>`, concentric wavefronts from the bell of the mark inside a cone at the mark's -9° pose, fading with distance; drawn in CSS `color` | Overview hero, onboarding rail, section banners |
| **Section banner** | Every page head: a shield with the page's icon, the section's tincture, the call at the right and the section's line of partition as its lower edge. Mail is azure and wavy, Audience purpure and engrailed, Channels vert and indented, Deliverability or and embattled, the rest sable and potenty. Gules is never a section colour: red only means failure | Every page |
| **Ink frame** | The sidebar uses the dark tokens in both themes (`.sable`); the page is an inset rounded sheet on it | App shell |
| **Figure tiles** | A row of figures, each on its own tincture's hatching | Analytics, broadcast detail |
| **Ticket** | A summary aside with a perforated edge that repeats what is about to happen | Campaign composer, broadcast detail |
| **Blazon** | A coat of arms generated from the project name: one of ten divisions (per pale, per fess, per bend, quarterly, per chevron, chief, pale, per saltire, cross, bend), ink on paper, a third of them crosshatched. Deterministic (FNV-1a), so a project keeps its arms | Project switcher, project lists |
| **Pennant nav** | The active sidebar item is cut as a swallowtail pennant (`clip-path`), the same shape as tags | Sidebar |
| **Peak flag** | An ink pennant on a pole marking a chart's one notable point, with its value written on it | Sent per hour |
| **Bordure** | A border of the seven tincture hatches, one cell each | System sheet hero, the docs |
| **Quiet trumpet** | The glyph at rest in `fg-subtle`, its call drawn as dashed arcs that have not sounded yet | Empty states |
| **Journey** | Milestones of one message on a line; the terminal node is larger and hatched in its tincture; unreached steps are dashed | Email detail, inbound detail |
| **Notice** | A plain-language diagnosis: title, one or two sentences, actions; tinted background with a dithered corner. One per page | Email and inbound detail, webhooks, broadcast |
| **Seal** | A ring split into one segment per required item; done segments hatched, missing ones dashed; the count in the middle | Domains, onboarding |
| **Gauge** | A half circle of 44 ticks; filled ticks in the tincture, the threshold as a long ink tick | Overview rates |
| **Hatched meter** | Parts of a whole, 40-48 px tall, legend with numbers | Overview outcomes, broadcast audience |
| **Tick strip** | One tick per message or interval | Emails pulse, webhook history |
| **Fuse** | A countdown split into days, the remaining time hatched in or, an ink flag at the end | Webhook auto-disable |
| **Retry ladder** | Every attempt of a delivery as a node on a line, with the backoff under it | Webhook inspector |
| **Pennant tag** | `key=value` tags cut as swallowtail pennants (`clip-path`) | Lists, details |
| **Key art** | API keys drawn as physical keys: the bow carries the owner's blazon and the teeth are deterministically cut from the key id (`bitting`). Revoked or expired keys render snapped and muted | API keys |
| **Dispatch map** | Animated Bézier connections linking domains to outbound providers (or inbound sources to destinations), highlighting fallback links and hovering routes | Providers (outbound and inbound) |
| **Rings** | Concentric cell rings representing campaign reach stages (delivered, opened, clicked), newest stage inside | Broadcasts |
| **Score** | Multi-lane musical staff of events grouped by source, newest on the right, playable via pointer or arrow keys | Event log |
| **Unit card** | Equipment card for transports, senders, push devices, SMS templates, and warm-up schedules: icon bay, mono address/formula, optional meter, facts list, and actions footer | Providers, inbound sources, warm-up, SMS/push/voice senders, push subscriptions, SMS templates |
| **Warm-up ramp** | 14-step cell staircase climbing from `initial_cap` to `max_cap`, highlighting today's step and fill level | Direct delivery warm-up |
| **Pips** | Small discrete cells showing attempts used out of a compact allowance | Verifications |
| **Delivery-order strip** | Four-step precedence flow highlighting the active layer (`Per request`, `Sending domain`, `Project default`, `Instance fallback`) | Settings -> Project |

Rules: at most one hero, seal, fuse or journey per screen; notices sit under
the page head; the dither is decoration, carries `aria-hidden` and appears only
in the overview hero and the onboarding rail.

## 6. Type

**Schibsted Grotesk** for headings and figures, **Inter** for the interface,
**IBM Plex Mono** for literal machine values. All are SIL OFL 1.1, self-hosted (latin + latin-ext subsets for Czech, which
v1.0 i18n targets), no font CDN.

- Inter matches the wordmark (Inter 700, -2/92 tracking, `-0.022em`), so the
  app and the logo share one voice. It is set with `cv05` (lowercase l with
  tail) and `cv08` (capital I with serifs) on, because addresses and ids are the
  content: `Il1` must never be ambiguous.
- Plex Mono is used **only** for values a user might copy or compare byte for
  byte: ids, event types, header names, DNS values, SMTP responses, raw MIME,
  JSON, query tokens. Never for labels, numbers in tables, or decoration.
- Numbers in tables, figures and timestamps use `tabular-nums`.

| Token | Size / line | Weight | Use |
|---|---|---|---|
| `text-5xl` | 72 / 72 | 600, -0.035em | The one headline figure per screen (hero, countdown, audience) |
| `text-4xl` | 44 / 48 | 600, -0.03em | Card figures, onboarding title |
| `text-3xl` | 30 / 36 | 600, -0.022em | Page titles |
| `text-2xl` | 24 / 30 | 600, -0.02em | Device headings, onboarding rail |
| `text-xl` | 20 / 28 | 600, -0.015em | Section titles |
| `text-lg` | 16 / 24 | 600 | Card titles, notice titles |
| `text-md` | 14 / 22 | 400-600 | **Default**: body, tables, forms, buttons |
| `text-sm` | 13 / 20 | 400-500 | Metadata, help text, table headers, legends |
| `text-xs` | 12 / 18 | 400-500 | Axis labels, captions |
| `text-2xs` | 11 / 16 | 500 | Counters |
| mono | 12.5 / 20-22 | 400-500 | Machine values (0.9 em inline) |

Sentence case everywhere. No all-caps labels, no tracked-out eyebrows; a status
pill above the title does that job. Headings use `text-wrap: balance`,
paragraphs `text-wrap: pretty`.

## 7. Space, radius, density

**Space** - 4 px grid: `0.5`=2, `1`=4, `1.5`=6, `2`=8, `2.5`=10, `3`=12,
`4`=16, `5`=20, `6`=24, `7`=28, `8`=32, `10`=40, `12`=48, `14`=56, `16`=64.
Content is centred at `content-max` 1240 px with a 40 px gutter (16 px on
phones). Sections are 40 px apart; cards have 24 px padding (32-40 px for a
device card).

**Radius** - concentric (outer = inner + padding):

| Token | px | Use |
|---|---|---|
| `radius-xs` | 4 | kbd, tick ends |
| `radius-sm` | 6 | tags, inner segments |
| `radius-md` | 10 | inputs, code blocks, list items, meters |
| `radius-lg` | 12 | radio cards, raw viewer frames, preview mail |
| `radius-xl` | 16 | cards, notices |
| `radius-2xl` | 20 | hero card, dialogs, command palette |
| `radius-pill` | 999 | buttons, segmented controls, chips, pills, the send bar |

**Density**

| Token | px | Use |
|---|---|---|
| `row-compact` | 44 | Opt-in compact lists |
| `row` | 56 | **Default**: two-line list rows |
| `row-comfortable` | 64 | Phones, opt-in |
| `control-sm` / `control` / `control-lg` | 30 / 36 / 44 | Buttons; inputs and selects are 40 |
| `sidebar-w` | 248 | |
| `topbar-h` | 56 | |
| `aside-w` | 340 | Detail-page side column |

A *Density: compact / comfortable* setting (per user, stored server-side with
the user's preferences) swaps `row`. Phones always use comfortable.

## 8. Surfaces and elevation

- **Borders for structure.** Cards, tables, sidebar and topbar are separated by
  1 px `border` hairlines on the same background. No shadow on anything that
  does not float.
- **Ink for emphasis.** The hero, the onboarding rail and the broadcast send bar
  are `hero-bg` surfaces. Nothing else is ink-filled except primary buttons and
  pressed chips.
- **Shadows for elevation only.** Popovers, menus, the command palette, tooltips
  and the send bar use layered shadows:

  ```css
  --shadow-pop:    0 0 0 1px rgb(0 0 0 / .06), 0 2px 4px rgb(0 0 0 / .04), 0 16px 40px -12px rgb(0 0 0 / .18);
  --shadow-dialog: 0 0 0 1px rgb(0 0 0 / .06), 0 4px 8px rgb(0 0 0 / .04), 0 32px 80px -16px rgb(0 0 0 / .28);
  /* dark: a 1px white ring at 8-10% replaces the light ring; shadows go to 70-80% black */
  ```

- **Overlay** behind dialogs: `rgb(17 17 17 / .32)` light, `rgb(0 0 0 / .6)` dark.
- **Selected rows** get `bg-hover` plus a 3 px `fg` inset bar on the leading
  edge, so selection is visible without colour. The missing DNS record and the
  failing MIME part use the same treatment.
- **Test mode** is marked by a 4 px -45° ink hatch under the topbar and *Test*
  pressed in the topbar switch. No colour, unmistakable.

## 9. Motion

CSS transitions handle hover, colour and border changes. Layout, presence and
the few orchestrated moments use [Motion](https://motion.dev) (`motion`, MIT,
imported from `motion/react`). The app root is wrapped in
`<MotionConfig reducedMotion="user">`.

| Token | Value | Use |
|---|---|---|
| `ease-out` | `cubic-bezier(0.2, 0, 0, 1)` | Every CSS transition |
| `dur-instant` | 80 ms | Row hover |
| `dur-fast` | 120 ms | Colour, background, border changes; exits |
| `dur-base` | 160 ms | Popover and menu enter, switch thumb |
| `dur-slow` | 220 ms | Dialog and palette enter |
| `spring-ui` | `{ type: "spring", duration: 0.3, bounce: 0 }` | Indicators, icons, presence |
| `spring-layout` | `{ type: "spring", duration: 0.4, bounce: 0 }` | `layout` and `layoutId` moves |

| Moment | What moves | When |
|---|---|---|
| **Proclamation** | The hero figure counts up from 0 (900 ms, tabular numerals); the call's wavefronts travel out from the bell once, then settle; the facts follow 80 ms apart | First overview of a session |
| **Listening** | The call on the onboarding rail keeps travelling, one wavefront every 2.4 s, while herald polls DNS; it stops and settles when the records are found | Onboarding, polling |
| **Journey** | The line draws to the current step (`pathLength`), nodes stamp in (scale 0.6 → 1, 40 ms apart), the terminal hatched node lands last | Opening a detail page |
| **Seal** | Segments fill in order, 60 ms apart; the count rolls when one changes | Domains, onboarding |
| **Gauge** | Ticks sweep up to the value, 12 ms per tick | First render |
| **Indicators** | The tab underline, segmented thumb and nav pennant move between items with `layoutId` | Click, `G` + letter |
| **Live rows** | `AnimatePresence initial={false}`; arriving rows enter 8 px from above with opacity, the list moves with `layout`; rows keep a 1 s `bg-hover` fade | *Show new* |
| **Copy** | Copy → check cross-fade: scale 0.25 → 1, opacity, blur 4 px → 0 on `spring-ui` | Click |
| **Overlays** | Palette, dialog and popover scale 0.96 → 1 with opacity from the trigger's origin; exits use `dur-fast` | Open, close |

- Motion answers an action or shows a live state. One orchestrated moment per
  screen; nothing loops except the live dot and the listening call, and both
  pause when off screen (`IntersectionObserver`) or in a hidden tab.
- Motion is never the only signal: every animated change also has a static
  cue (a mark, a label, a number).
- Buttons scale to 0.96 on press.
- Transitions name their properties; never `transition: all`.
- Reduced motion renders the final state at once: figures at their value,
  the call settled, journeys drawn.
- The call animates in a worker-free `requestAnimationFrame` loop over a
  precomputed distance field: each frame only thresholds the field against the
  Bayer matrix into `ImageData` at the dither's pixel size, so a full hero is a
  few thousand cells per frame.
- The theme is applied in `<head>` before first paint, so switching never
  animates every surface.

## 10. Icons

[Lucide](https://lucide.dev) (ISC), the shadcn/ui default, via `lucide-react`.
Outline only, 16 px in UI (14 px inline), stroke 1.5 px next to 400-weight
text. Icons inherit `currentColor`; states come from colour, never separate
assets. Icons label navigation and actions; they never replace a word on a
primary action. Status marks are herald's own glyphs, not Lucide icons.

## 11. Brand in the app

- **Favicon:** `assets/icon-badge.svg`. Where the badge sits on ink it gets a
  1 px white 12% ring so it does not dissolve into the `#111111` it shares.
- **Sidebar:** the project's blazon leads the switcher, so each project is
  recognisable at a glance; the glyph itself sits small in the footer next to
  the version, in `currentColor` via a CSS mask.
- **The glyph on ink:** `assets/icon-white.svg` in the overview hero, the
  onboarding rail and the system sheet, always with the call coming out of its
  bell. The call is computed from the glyph's position, so it never detaches
  from the mark.
- **Never:** recolour, rotate or redraw the mark; put it on a busy or coloured
  surface; use it as a spinner; place the dither over text.
- **Finding, needs a decision:** `assets/logo.svg` and `assets/logo-dark.svg` set the
  wordmark as live SVG `<text>` in Inter. In an `<img>` the page's web fonts do
  not apply, so on any machine without Inter installed the fallback font is
  wider and the word is clipped at the viewBox edge. Proposal: outline the
  wordmark to paths in the canonical SVGs. Until then the app uses the glyph on
  its own plus live text (for example *Set up herald*) instead of the lockup
  image.

## 12. Accessibility

Target is WCAG 2.2 AA (ROADMAP v1.0); the system is built to it from v0.2.

- Contrast as measured in section 3. Status is never colour alone: marks have
  shape and label, fills have hatch and legend.
- Focus: 2 px `ring` outline with 2 px offset on every interactive element;
  never removed, never colour-only.
- Hit areas: 36 px controls on desktop, 40 px inputs, 44 px on phones; copy
  buttons are 24 px with an invisible 36 px hit area.
- Keyboard: everything reachable; lists support `J`/`K`/`Enter`; dialogs trap
  focus and restore it; `Esc` closes the top layer.
- Tables are real `<table>`s with headers; charts have a table view; the
  timeline and journey are ordered lists; marks, seals, gauges, meters and
  tick strips carry `role="img"` with a sentence as their name (for example
  "4 of 5 required records found"). Dither canvases are `aria-hidden`.
- Live regions: the "N new emails" bar and DNS check results announce politely.
- **Input borders resolved (v1.0 accessibility pass):** `border-strong` now
  steps to `#949494` / `#6E6E6E` — 3.03 : 1 / 3.70 : 1 against `bg` (WCAG
  1.4.11 for component boundaries) — so inputs and secondary buttons identify
  themselves by boundary as well as by label. The hairline `border` token
  stays decorative-only. Search fields carry their focus ring on the wrapper
  (`.input:focus-within`), since the inner input suppresses its outline.

## 13. Components

Mapped to shadcn/ui primitives (the `base-nova` style, Base UI underneath). "Custom" means a herald
component composed from primitives; every one is justified by a screen in
ui.md.

| Component | shadcn/ui base | herald specifics |
|---|---|---|
| App shell | `Sidebar` | Project switcher header, grouped nav, counters with status marks, instance health and the user with settings in the footer |
| Project switcher | `DropdownMenu` + `Command` | Search projects, live/test per project, create project |
| Topbar | custom | Breadcrumbs (`Breadcrumb`), Live/Test segmented switch, shortcuts, theme |
| Command palette | `Command` in `Dialog` | Id detection (`em_`, `in_`, `evt_`, `whk_`), grouped results, actions with shortcuts |
| Button | `Button` | Pill; primary (ink), secondary, ghost, danger; sizes sm / md / lg; on-ink variants; press scale |
| Segmented control | `ToggleGroup` | Ranges, Live/Test, viewport |
| Field | `Label` + control | Filled box with the label inside it, 60 px; the edge goes ink on focus. Number fields carry their own stepper |
| One-line form | custom (`.askbar`) | Fields and the button in one framed row; stacks on phones |
| Plaque | custom | The facts of a record as one row of cells, copy where it helps |
| Side rail | `Tabs` in `.railed` | More than six tabs stand beside the panel from 1024 px |
| Audio player | custom | Waveform of cells drawn from the recording, never the browser's bar |
| Input, search | `Input` | Query tokens rendered as chips (`domain:mail.acme.test`) |
| Select | `Select`, `Combobox` (`Popover` + `Command`) | Inline label (*Segment*, *Topic*) |
| Filter chip | `Toggle` | Status facet with mark and count; pressed is inverse ink |
| Pennant tag | `Badge` | `key=value`, mono, swallowtail `clip-path` |
| Status pill | `Badge` (outline) | One status above a detail title |
| Status mark | custom | Section 4 |
| Data table | `Table` + TanStack Table | Two-line cells, sticky header, J/K selection, cursor pagination, column picker, density, live-arrival button, phone stacking |
| Definition list | custom | Key/value with copy and notes; *All fields* disclosure |
| Copy button | `Button` (ghost, icon) | Copy → check cross-fade, `aria-live` "Copied" |
| Tabs | `Tabs` | Underline style, counts, state in URL |
| Hero | custom | Section 5 |
| Dither canvas | custom (`<canvas>`, no dependency) | The call: section banners, sign-in and onboarding rail |
| Blazon | custom (SVG) | Section 5; generated from the project name |
| Peak flag | custom (CSS) | Section 5 |
| Journey | custom | Done, current, terminal (hatched), not reached (dashed); vertical on phones |
| Event timeline | custom | Rail + marks, summary first, event type in subtle mono, raw response block, quiet attempts, late-event note |
| Notice | `Alert` | Tincture tint with a dithered corner, never a coloured bar on the left edge, title, text, actions; one per page |
| Seal, gauge, fuse, retry ladder | custom (SVG / CSS) | Section 5 |
| Cell meter, recent strip | custom (CSS) | Section 3.4 |
| Chart | custom (`<canvas>`) | Section 3.4; readout follows pointer and arrow keys |
| Raw viewer | custom | Line numbers, header-key emphasis, highlighted lines, go to line, byte-identical pill |
| MIME tree | custom | Indented parts with connectors, size, per-part mark, failing part highlighted |
| Code block | custom | JSON, headers, cURL; copy |
| DNS record list | custom list | Purpose first, type + host in mono, value with copy, found-vs-expected diff |
| Check list | custom | Pre-send checks: the one that needs you as a notice, passed ones in a single line |
| Onboarding rail | custom | Ink rail with the call, steps with done / current / upcoming |
| Dialog, confirm | `Dialog`, `AlertDialog` | Destructive actions require typing the resource name |
| Sheet | `Sheet` | Phone navigation, quick inspectors |
| Toast | `Sonner` | Result of an action, with undo where the API allows |
| Empty / loading / error | custom + `Skeleton` | Empty states show the quiet trumpet and point at the next action |
| Keyboard hint | `Kbd` | |
| Switch, checkbox, radio | `Switch`, `Checkbox`, `RadioGroup` | Radio cards for schedule choice |
| Tooltip, hover card | `Tooltip`, `HoverCard` | Absolute timestamps on hover, id previews. `TitleTips` draws every `title`, so the browser never does |
| Code editor | CodeMirror 6 (MIT) | Templates (v0.2), routes (v0.4); not shadcn |

Dependencies beyond shadcn/ui and Radix: `lucide-react` (ISC), TanStack
Table (MIT), CodeMirror 6 (MIT), `sonner` (MIT), `cmdk` (MIT, inside
`Command`), `motion` (MIT). All permissive, per CONTRIBUTING. The
dither, hatching and devices are herald's own code; dithercn.dev was looked at
for the idea of dithered UI only, nothing was taken from it.

## 14. Implementation

Tokens map to Tailwind v4 `@theme` with CSS variables, so shadcn components
pick them up unchanged; hatches become utilities:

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
  --color-vert: var(--vert);
  --color-gules: var(--gules);
  /* ...one line per token in web/src/styles/tokens.css */
  --radius-xl: 16px;
}

@utility hatch-gules {
  color: var(--gules);
  background: repeating-linear-gradient(90deg, currentColor 0 1.5px, transparent 1.5px 4.5px),
              color-mix(in oklab, var(--gules) 20%, var(--bg));
}
```

The token values live in `web/src/styles/` for both themes, and
`web/src/lib/dither.ts` plus `web/src/components/brand/` implement the dither,
gauge, seal and blazon drawing. Theme preference is stored per user through the API (so it
follows the person between machines), with the OS preference as default and a
`<head>` script applying it before first paint.
