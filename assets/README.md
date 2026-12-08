# Brand assets

Monochrome system — one ink, one paper. No color versions exist by design.

## Logo

| File | Use |
|---|---|
| `logo.svg` / `logo.png` | Horizontal lockup, light backgrounds |
| `logo-dark.svg` / `logo-dark.png` | Horizontal lockup, dark backgrounds |
| `icon.svg` / `icon.png` | Ink glyph on transparent — large sizes, light bg |
| `icon-white.svg` / `icon-white.png` | White glyph on transparent — dark bg without badge |
| `icon-badge.svg` / `icon-badge.png` | Badge — avatars, favicons, app icons. **Default choice** |

## Colors

| Token | Hex | Use |
|---|---|---|
| Ink | `#111111` | Glyph, wordmark, badge background |
| Paper | `#FFFFFF` | Inverse glyph, backgrounds |

## Rules

- Monochrome only — never recolor the glyph, never put it on colored or busy
  backgrounds; use the badge when in doubt
- Don't redraw, rotate, or re-proportion — the trumpet already sits at its
  heraldic angle (-9°)
- At small sizes (< 96px) always use `icon-badge` — the transparent glyph is
  too thin for favicon-scale work
- Clear space around the lockup: at least the height of the pennant on all sides
- PNG renders are produced with `rsvg-convert` from the SVGs, which are canonical
