# Dashboard design

The herald dashboard design system (ROADMAP §6), shipped in the React app in `web/`. Screen-level truth is the running app and the generated screenshots under `docs/web/screens/` and `docs/web/showcase/`.

| File | What it is |
|---|---|
| [system.md](system.md) | The direction (heraldry for mail), tokens for both themes with measured contrast, tinctures and hatching, status marks, the devices, type, motion, and the component inventory mapped to shadcn/ui |
| [ui.md](ui.md) | Navigation, shared patterns, every screen area with its release, the critical flows, proposals beyond the roadmap, decisions to confirm, API gaps |

Refresh all live dashboard screenshots and studio showcase cards with:

```sh
cd web && pnpm screens
```

The dashboard bundles Inter Variable and IBM Plex Mono (SIL OFL 1.1) and uses Lucide icons (ISC).
