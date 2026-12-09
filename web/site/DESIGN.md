# Landing page design

The public page for herald, built from the same system as the dashboard
(`docs/design/system.md`). It lives in `web/site/`, builds with
`pnpm build:site` into `web/dist-site/`, and imports the dashboard's brand
components instead of copying them.

## Brief

- **Subject:** herald, an open-source, self-hosted email control plane. Pre-alpha: the
  contract, the dashboard and the server skeleton exist; the v0.1 pipeline is being built.
- **Audience:** developers and small teams who send transactional mail from their own app
  and want to own the API, inbound storage and events instead of renting them.
- **Job:** explain what herald is and is not in one screen, show the real dashboard, and get
  the visitor to the repo or to `docker compose up`.
- **Constraints:** monochrome brand; colour only for status (tinctures); no fake metrics,
  logos or testimonials; honest about pre-alpha. Inter + IBM Plex Mono, self-hosted.

## Concept

Three candidates, scored originality / fit / feasibility / portability (lower is better):

| Territory | Idea | Score |
|---|---|---|
| Name | **The proclamation.** A herald announces; herald announces every step a message takes. The trumpet's call rings out from the mark and each wavefront carries one announcement to your app. | 4 / 5 / 5 / 1 |
| Material | The roll of arms: every feature is a coat of arms with its blazon written out. | 4 / 3 / 4 / 2 |
| Process | One message's journey as a scroll story from POST to delivered. | 2 / 4 / 4 / 4 |

Picked the proclamation: it is the name, the mark and the product (signed webhooks for every
transition) in one gesture, and nothing about it moves to another email tool.

```
Idea:        herald announces every step your mail takes; the page is the proclamation.
Metaphor:    the herald's office: trumpet call, proclamation, tinctures and hatching, the seal.
Signature:   the call rings out from the mark in the hero; every wavefront delivers one event
             line to the "what your app hears" ledger. One driver: the call's phase.
Emotion:     an announcement: crisp, ceremonial, exact.
Motion verb: ring out, then settle. Things radiate from a source and stamp into place.
Screenshot:  the ink hero: headline left, the trumpet sounding a dither cone right, the
             ledger catching each announcement.
```

The dither appears in the hero only. Everywhere else the mark is quiet.

## System

- **Palette:** ink `#111111`, paper `#FFFFFF`, muted `#5C5C5C`, line `#EBEBEB`; tinctures
  (vert `#1A9651`, azure `#2D6BE4`, or `#B57800`, gules `#DE3B30`, purpure `#8E55E6`) only
  where they mean a status. Dark mode uses the dashboard's dark tokens; the hero stays ink.
- **Type:** Inter Variable for everything people read (the wordmark is Inter 700), display at
  `clamp(44px, 6.4vw, 96px)`, weight 650, tracking -0.048em, leading 0.94, so the hero
  headline, lede and buttons share the first screen at 1440 x 900. IBM Plex Mono only
  for literal machine text: commands, event names, headers.
- **Grid:** 12 columns, 1240 px max, 40 px gutter (16 px on phones). Section rhythm alternates
  ink hero, wide splits, a full-bleed bordure band, a screenshot stage, an index list.
- **Shape:** the dashboard's concentric radii: pill buttons, 20 px for framed surfaces,
  12 px for code. Nothing else is rounded.
- **Motion:** Motion (`motion/react`), `ease-out` `cubic-bezier(0.2, 0, 0, 1)`, springs with
  no bounce. One clock per device (the call's animation frame drives the ledger). Journeys and
  the retry ladder draw once when they enter view. Reduced motion: everything drawn, still.
- **Interaction:** primary buttons carry the glyph, whose call arcs sound on hover and focus;
  nav links get the swallowtail pennant underline (the dashboard's nav device), which follows
  the section in view; the status section has a real "print it in black and white" toggle.

## Sections

```
1 hero (ink)      [nav..........................................]
                  [H1 cols 1-7        ][glyph))) dither cone >>>>]
                  [copy, CTAs         ][ledger card             ]
2 how it works    [h2 + intro, cols 1-6]
                  [code cols 1-6 ][journey cols 7-12]  send
                  [journey 1-6   ][code 7-12        ]  receive
                  [ladder cols 1-12, headers code below]  notify
3 black & white   [bordure band, full bleed]
                  [statement 1-5][legend grid 6-12][meter + toggle]
4 dashboard       [h2 1-8][caption 9-12]
                  [pennant tabs: six screens]
                  [the chosen screenshot, cols 1-12, framed, captioned]
                  [phone strip]
5 run it          [terminal card 1-7][facts dl 8-12]
6 not             [index list: big phrase | one line why], each phrase struck through in
                  ink as it scrolls in
7 close + footer  [statement + two buttons][lockup, links]
```

Genericness check: a generic take would be a centred hero with a gradient, three feature cards
and a fake product mock. Here the hero is the mark doing its job, features are shown as the
product's own devices (journey, ladder, hatches), and the UI shots are real screenshots.

## Assumptions to confirm

- Hosted on GitHub Pages at `https://dvorinka.github.io/herald/` (canonical, OG, sitemap).
  `.github/workflows/site.yml` deploys from main only after the owner sets Pages to
  "GitHub Actions" and adds the repository variable `HERALD_PAGES=true`.
- The ledger and the meter use illustrative events and numbers, labelled as examples.

## QA

Production build, `vite preview`, Playwright with the system Chrome; two passes.

- No console errors or failed requests; no sideways scroll at 1440 or 390 in either theme.
- axe: no violations after the first pass. The fix was in the dashboard's `Mark`: an empty
  label now hides the shape instead of announcing an unnamed image.
- Keyboard: the skip link is the first stop and every stop has a visible ring.
- Desktop LCP 0.14 s (the h1); throttled phone LCP 1.7 s (the lede), CLS under 0.04.
- Reduced motion: the call is drawn still, the ledger is full, nothing is hidden.
- Fixed between passes: ledger rows lost their grid on narrow cards; the hero headline
  pushed the buttons below the fold; the call ran behind the phone hero copy (now masked to
  the stage); the black-and-white switch reused the dashboard's `.mono` class and turned the
  legend monospace; cURL lines broke mid-URL on phones.
- Accessory removed: the blur on ledger rows entering. Opacity and a short slide carry it.

Self-score from the screenshots (no separate critic): design 8, usability 8.5, creativity 8,
content 8. What would raise it: real traffic numbers once v0.1 runs in production instead
of the example meter, and a short screen recording of the dashboard beside the stills.
