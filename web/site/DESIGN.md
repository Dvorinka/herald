# Landing page design

The public page for herald, built from the same system as the dashboard
(`docs/design/system.md`). It lives in `web/site/`, builds with
`pnpm build:site` into `web/dist-site/`, and imports the dashboard's brand
components instead of copying them.

## Brief

- **Subject:** herald, an open-source, self-hosted email control plane. v1.0 is shipped
  (v1.0.7 line, plus SMS and Push): contract-first API, dashboard (EN+CS, WCAG 2.2 AA),
  audiences, inbound routing, deliverability metrics and server-side resend.
- **Audience:** developers and small teams who send transactional mail from their own app
  and want to own the API, inbound storage and events instead of renting them.
- **Job:** explain what herald is and is not in one screen, show the real dashboard, and get
  the visitor to the repo or to `docker compose up`.
- **Constraints:** monochrome brand; colour only for status (tinctures); no fake metrics,
  logos or testimonials; honest about what is shipped versus still open (see ROADMAP exit criteria). Inter + IBM Plex Mono, self-hosted.

## Concept

**The proclamation.** A herald announces; herald announces every step a message takes. The
trumpet's call rings out from the mark and each wavefront carries one announcement to your
app. Nothing about it moves to another email tool.

```
Idea:        herald announces every step your mail takes; the page is the proclamation.
Metaphor:    the herald's office: trumpet call, plates, tinctures and hatching, arms and motto.
Signature:   the call rings out of the mark in the hero, and the console beside it is the
             product's own logic, playable. Pick what happens to an email, send it, and each
             announcement lands in the ledger as its own wavefront leaves the bell.
Emotion:     an announcement: crisp, ceremonial, exact.
Motion verb: ring out, then settle. Things radiate from a source and stamp into place.
Screenshot:  the ink hero: headline left, the trumpet sounding a dither cone, the console
             with an email's events listed under it.
```

### The redesign

The first build was a good first screen followed by a docs page; the second pass added motion
but kept the long, even rhythm. This pass keeps the concept and rebuilds the page around
things the visitor can do, in about eight screens instead of nine and a half:

- **Rhythm.** Ink bands (hero, how it works, run it, close, footer) alternate with paper
  sections (routes, status colour, dashboard, cost, the rules); the cost estimator sits on a
  sunken paper band of its own, between the dashboard and run it. Each section has a different
  composition, so no two screens read as the same template.
- **Plates.** Every section opens with a numbered swallowtail pennant (`01 ROUTES`), the
  dashboard's pennant device used as a folio. The nav pennant glides to the section in view,
  and the bar's lower edge is a dashed bordure that fills as you scroll.
- **Hero console.** Pick Email, SMS or Push, then send an example as delivered, delayed, bounced, complained, failed, suppressed or gone. Pick a bounce or complaint, send again, and the second run shows `email.suppressed`: the check that runs before the provider. Labelled "example run, nothing is sent". It plays one email run by itself after load; a visitor's own pick or channel switch cancels that.
- **Theme switch.** The bar carries a light/dark toggle beside GitHub; it updates `data-theme` immediately and remembers the choice in `localStorage` (still overridden by `?theme=` for demos and tests).
- **Switchboard.** Pick a way in and a way out. Wires redraw, one dot of ink runs the chosen
  route once, and the core's two events show the one field that changes. Nothing plays on its
  own. Every route carries the milestone it ships in.
- **Follow one message.** Three chapters (send, receive, notify), a vertical tablist whose
  chosen item is a pennant pointing at its stage: the real call, then the device that follows
  (journey, receipt, retry ladder).
- **Status colour.** A shield per status, hatched the way heralds printed colour in plain ink,
  under a full bordure of all seven tinctures. "Print the whole page in black and white"
  takes colour out of everything, ink bands included, with a print-head pass where view
  transitions exist.
- **Dashboard.** Nine real screenshots behind pennant tabs, with arrow-key navigation. The
  description of the chosen screen sits above it, not under it. On touch screens, swiping the
  screenshot frame left or right moves between screens.
- **Cost estimator.** Pick a monthly volume (presets, a slider and a number input, all in
  sync), choose how the mail leaves (a provider at an editable per-1,000 rate, or direct
  delivery / your own SMTP with no per-message fee), and pick a hosted-API example. The
  reckoning shows both monthly totals with the formula spelled out, and says honestly when
  the self-hosted assumption works out dearer. Every rate is a labelled example from
  public pricing pages checked 2026-12-09, never a quote; Plunk's EUR price is named and left out
  rather than converted. Pure state in, markup out: no effects, no measurements, nothing
  that moves on its own.
- **The rules.** The never list is struck through in step with the scroll.
- **The close.** The call sounds again, now from herald's own arms: the trumpet on a
  crosshatched shield with the motto "Stored before acknowledged", the rule the product lives by.

Restraint: no tilt, no timed tabs or auto tours, no captions under images, no blur. The only
things that move without being asked are the hero's entrance (once), the hero demo run (once,
cancelled by any input) and the terminal typing (once).

## System

- **Palette:** ink `#111111`, paper `#FFFFFF`, muted `#5C5C5C`, line `#EBEBEB`; tinctures
  (vert `#1A9651`, azure `#2D6BE4`, or `#B57800`, gules `#DE3B30`, purpure `#8E55E6`) only
  where they mean a status (the status section's bordure and shields are the heraldic
  exception: they are the legend). Dark mode uses the dashboard's dark tokens.
- **Ink islands:** `.island` re-scopes the tokens to the dark set, so every dashboard device
  placed on an ink band (marks, hatches, the journey, copy buttons) themes itself. A new
  device never needs a second set of rules.
- **Type:** Inter Variable for everything people read (the wordmark is Inter 700), display at
  `clamp(44px, 5.4vw, 80px)`, weight 650, tracking -0.05em. IBM Plex Mono for literal machine
  text (commands, event names, headers) and for plates and labels.
- **Grid:** 12 columns, 1240 px max, 40 px gutter (16 px on phones). Section rhythm
  `clamp(88px, 10.5vw, 144px)`.
- **Shape:** the dashboard's concentric radii: pill buttons, 20 px for framed surfaces,
  12 px for code. The shield is the only other shape.
- **Names:** the stylesheet avoids the dashboard's own class names (`.hero`, `.code`, `.more`,
  `.tab`): `herald.css` is imported and its rules would leak in.
- **Motion:** Motion (`motion/react`), `ease-out` `cubic-bezier(0.2, 0, 0, 1)`, springs with
  no bounce. The hero entrance is CSS keyframes, once, and the headline and lede only move
  (they are never transparent, so the largest text paints at once). Buttons step down on
  press. Reduced motion: everything drawn, still, struck and flat; no demo run, no typing.
- **Rendering:** the build prerenders the page into `index.html` (`vite.site.config.ts`) and
  the browser hydrates it, so the first paint, crawlers and visitors without script get the
  whole page: the console shows a finished run, the send journey is drawn, and the three
  walkthrough chapters are all visible. Anything that starts hidden is shown again under
  `<noscript>`. The panel rule sits in the earliest cascade layer, because Tailwind's
  preflight hides `[hidden]` with `!important` and, for `!important`, an earlier layer wins.
- **Interaction:** primary buttons carry the glyph, whose call arcs sound on hover and focus;
  every tablist is keyboard-navigable (arrows, Home, End) with focus following.

## Sections

```
1 hero (ink)      [bar: nav, progress bordure                    ]
                  [H1 + lede + CTAs, cols 1-7][glyph)))  call      ]
                  [                           ][console: outcome,  ]
                  [                           ][ send, ledger      ]
                  [at a glance: four plain facts                   ]
2 routes (paper)  [plate 01, h2 1-7, intro 8-12]
                  [ways in]~~wires~~[ink core: parts, events]~~wires~~[ways out]
                  [the sentence for the chosen pair, and its milestone]
3 how (ink)       [plate 02, h2]
                  [chapters 1-5: pennant tablist][stage 6-12: code, then its device]
4 status (sunken) [bordure of seven tinctures, full bleed]
                  [plate 03, statement 1-5][six shields 7-12][meter + the switch]
5 dashboard       [plate 04, h2 1-7, intro 8-12]
                  [pennant tabs: seven screens][what it shows][the screenshot, framed]
6 cost (sunken)   [plate 05, h2 1-7, intro 8-12]
                  [assumptions card 1-5: volume, mode, rate, hosted example]
                  [reckoning card 7-12: both totals, the formulas, the difference]
7 run it (ink)    [plate 06, terminal 1-7][four facts 9-12]
8 rules (paper)   [plate 07][index list: big phrase | one line why], struck through as it scrolls
9 close (ink)     [statement + two buttons, cols 1-6][arms with the call sounding, 8-12]
  footer (ink)    [lockup, links][bordure]
```

Genericness check: a generic take would be a centred hero with a gradient, three feature cards
and a fake product mock. Here the hero is the mark doing its job beside a console that runs
the product's real rules, features are the product's own devices (journey, ladder, hatches),
and the UI shots are real screenshots.

## Assumptions to confirm

- Hosted at `https://herald.tdvorak.dev` (canonical, OG, sitemap) as a static Runway
  project. `pnpm deploy:site` builds and uploads it.
- The console's runs, the example meter and the retry schedule are illustrations or
  documented schedules, labelled as such. Timings (`+38 ms`) belong to the example run.
- The cost estimator's rates are examples from public pricing pages (collected 2026-12-09
  in `docs/competitors/README.md`), editable by the visitor and labelled as illustrations,
  never quotes. The self-hosted line counts only the per-message bill; server and operator
  costs are named, not hidden.

## QA

Production build, `vite preview`, Playwright with the system Chrome.

- `pnpm exec playwright test --project=site`: 27 tests. Landing renders with no console
  errors and no sideways scroll at 1440 and 390 in both themes; the console announces the
  events of each outcome, switches between Email, SMS and Push, and skips a bounced address
  the second time; a pick cancels the demo run; the walkthrough and dashboard tabs work by
  mouse and keyboard; swiping the screenshot frame moves between dashboard screens on touch;
  the estimator computes both totals from the defaults, keeps presets, slider and number
  input in sync, takes keyboard input on the slider and the fields, zeroes the per-message
  cost in direct mode (disabling the rate), switches the hosted example and says so when the
  self-hosted rate is dearer, and never overflows at 390 or 1440 even at the largest volume;
  the black and white switch; the theme toggle flips and survives a reload; the switchboard
  never moves on its own; the never list finishes struck through; the phone menu opens,
  traps focus, closes on a choice, and closes on Escape with focus returned to the button;
  the page without JavaScript is readable (all three chapters, the journey, the ledger, the
  estimator's default arithmetic); the designed 404.
- axe 4.10: no violations at 1440 and 390, light and dark, with each walkthrough chapter open.
  The hero's channel group and the theme toggle are named controls with visible focus.
- Desktop LCP 0.22 s; throttled phone (4x CPU, 1.6 Mbps) LCP 1.1 s, the same moment as first
  paint; CLS 0.002 desktop, 0.003 phone.
- Reduced motion: the ledger is full at load, no demo run, no animation names on the entrance.
- Found and fixed while building: the hero demo would still fire after a visitor had already
  picked an outcome; the no-JS walkthrough hid two of three chapters (preflight's `!important`);
  the lede faded in and became the LCP at 1.7 s; the stacked hero ran its call behind the
  console instead of beside the mark; the phone bordure was half width.

Not measured: real-device performance, a screen reader pass beyond axe.
