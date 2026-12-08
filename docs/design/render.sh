#!/usr/bin/env bash
# Render the static prototype to PNGs in docs/design/screens/.
# Needs only a Chromium-family browser; no Node, no build step.
#   ./docs/design/render.sh            # every screen, light + dark
#   ./docs/design/render.sh overview   # one screen
# Then shrink.py (Pillow + ffmpeg) palettises the PNGs if both are available.
set -euo pipefail

cd "$(dirname "$0")"
CHROME="${CHROME:-$(command -v google-chrome || command -v chromium || command -v chromium-browser)}"
PROTO="$(pwd)/prototype"
OUT="$(pwd)/screens"
SCALE="${SCALE:-2}"
mkdir -p "$OUT"

# name | page + query | width x height (tall enough for the whole page) | optional scale
SCREENS=(
  "overview|overview.html|1440x1620"
  "palette|overview.html?palette=1|1440x900"
  "emails|emails.html|1440x1360"
  "email-detail|email.html|1440x1220"
  "inbound-detail|inbound.html|1440x1170"
  "inbound-raw|inbound.html?tab=raw|1440x1400"
  "domains|domains.html|1440x1360"
  "webhooks|webhooks.html|1440x1330"
  "onboarding|onboarding.html|1440x1180"
  "broadcast|broadcast.html|1440x1560"
  "system|system.html|1440x4060|1"
  "overview-phone|overview.html|390x844"
  "emails-phone|emails.html|390x844"
  "email-detail-phone|email.html|390x844"
)

only="${1:-}"
rendered=()
for row in "${SCREENS[@]}"; do
  IFS='|' read -r name page size scale <<<"$row"
  [[ -n "$only" && "$name" != "$only"* ]] && continue
  for theme in light dark; do
    sep='?'; [[ "$page" == *\?* ]] && sep='&'
    "$CHROME" --headless=new --disable-gpu --hide-scrollbars --no-first-run \
      --force-device-scale-factor="${scale:-$SCALE}" --window-size="${size/x/,}" \
      --virtual-time-budget=3000 --default-background-color=00000000 \
      --screenshot="$OUT/$name-$theme.png" "file://$PROTO/$page${sep}theme=$theme" >/dev/null 2>&1
    rendered+=("$OUT/$name-$theme.png")
  done
done

if command -v ffmpeg >/dev/null && python3 -c 'import PIL' 2>/dev/null; then
  python3 shrink.py "${rendered[@]}"
else
  printf '%s\n' "${rendered[@]}"
fi
