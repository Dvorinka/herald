# Dashboard design

The v0.2 dashboard design (ROADMAP §6), shipped in the React app in `web/`. Kept as the record of the direction; screen-level truth is the running app.

| File | What it is |
|---|---|
| [system.md](system.md) | The direction (heraldry for mail), tokens for both themes with measured contrast, tinctures and hatching, status marks, the devices, type, motion, and the component inventory mapped to shadcn/ui |
| [ui.md](ui.md) | Navigation, shared patterns, every screen area with its release, the critical flows, proposals beyond the roadmap, decisions to confirm, API gaps |
| [prototype/](prototype/index.html) | Static HTML/CSS prototype; open `prototype/index.html` from disk, no build |
| [screens/](screens/) | PNG renders of the prototype, light and dark, desktop and phone |
| [render.sh](render.sh) | Re-renders `screens/` with headless Chrome; [shrink.py](shrink.py) palettises the PNGs without shifting token colours |

![Overview, light](screens/overview-light.png)

![Email detail, dark](screens/email-detail-dark.png)

The prototype bundles Inter and IBM Plex Mono (SIL OFL 1.1, licence in
`prototype/fonts/OFL.txt`) and Lucide icon paths (ISC). Nothing in this
folder ships with herald.
