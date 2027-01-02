#!/usr/bin/env bash
# Fixture tests for scripts/install.sh and scripts/install-app.sh (no network).
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/pkg" "$tmp/rel/v0.0.1"
printf '#!/bin/sh\necho "herald 0.0.1"\n' > "$tmp/pkg/herald"; chmod +x "$tmp/pkg/herald"
tar -czf "$tmp/rel/v0.0.1/herald_0.0.1_linux_amd64.tar.gz" -C "$tmp/pkg" herald
(cd "$tmp/rel/v0.0.1" && sha256sum herald_0.0.1_linux_amd64.tar.gz > checksums.txt)
HERALD_RELEASE_BASE_URL="file://$tmp/rel" HERALD_OS=linux HERALD_ARCH=x86_64 \
  "$here/install.sh" --version v0.0.1 --prefix "$tmp/pfx" >/dev/null
[[ -x "$tmp/pfx/bin/herald" ]] || { echo "FAIL: install.sh did not install binary" >&2; exit 1; }
printf '%064d  herald_0.0.1_linux_amd64.tar.gz
' 0 > "$tmp/rel/v0.0.1/checksums.txt"
if HERALD_RELEASE_BASE_URL="file://$tmp/rel" HERALD_OS=linux HERALD_ARCH=x86_64 \
  "$here/install.sh" --version v0.0.1 --prefix "$tmp/bad" >/dev/null 2>&1; then
  echo "FAIL: install.sh accepted a bad checksum" >&2; exit 1
fi
[[ ! -e "$tmp/bad/bin/herald" ]] || { echo "FAIL: installed after mismatch" >&2; exit 1; }

mkdir -p "$tmp/src/Herald-0.0.1" "$tmp/app-rel"
printf 'services: {}\n' > "$tmp/src/Herald-0.0.1/docker-compose.yml"
printf 'services: {}\n' > "$tmp/src/Herald-0.0.1/docker-compose.prod.yml"
printf 'services: {}\n' > "$tmp/src/Herald-0.0.1/docker-compose.ha.yml"
printf 'HERALD_SECRET_KEY=\nHERALD_PORT=8080\n' > "$tmp/src/Herald-0.0.1/.env.example"
tar -czf "$tmp/app-rel/v0.0.1.tar.gz" -C "$tmp/src" Herald-0.0.1

HERALD_RELEASE_BASE_URL="file://$tmp/app-rel" "$here/install-app.sh" --version v0.0.1 --dir "$tmp/app" --no-start >/dev/null
[[ -f "$tmp/app/docker-compose.yml" && -f "$tmp/app/.env" ]] || { echo "FAIL: install-app did not prepare checkout" >&2; exit 1; }
grep -q '^HERALD_SECRET_KEY=.' "$tmp/app/.env"
grep -q '^HERALD_ENV_FILE=/etc/herald/herald.env$' "$tmp/app/.env"
if grep -q 'change-me' "$tmp/app/.env"; then
  echo "FAIL: install-app left change-me placeholder" >&2; exit 1
fi

HERALD_RELEASE_BASE_URL="file://$tmp/app-rel" "$here/install-app.sh" \
  --version v0.0.1 --dir "$tmp/app-caddy" --image ghcr.io/dvorinka/herald:v0.0.1 \
  --caddy --domain mail.example.com --no-start >/dev/null
grep -q '^HERALD_IMAGE=ghcr.io/dvorinka/herald:v0.0.1$' "$tmp/app-caddy/.env"
grep -q '^HERALD_DOMAIN=mail.example.com$' "$tmp/app-caddy/.env"
grep -q '^HERALD_PUBLIC_URL=https://mail.example.com$' "$tmp/app-caddy/.env"
grep -q '^HERALD_SECURE_COOKIES=true$' "$tmp/app-caddy/.env"

dry_out="$("$here/install-app.sh" --dry-run --image ghcr.io/dvorinka/herald:v1.16.1 --caddy --domain mail.example.com)"
grep -q 'docker-compose.prod.yml --profile caddy up -d' <<<"$dry_out"
dry_ha="$("$here/install-app.sh" --dry-run --ha --build)"
grep -q 'docker-compose.ha.yml up -d --build' <<<"$dry_ha"

if "$here/install-app.sh" --caddy --dry-run >/dev/null 2>&1; then
  echo "FAIL: --caddy without --domain should fail" >&2; exit 1
fi
if "$here/install-app.sh" --image ghcr.io/dvorinka/herald:v1.16.1 --build --dry-run >/dev/null 2>&1; then
  echo "FAIL: --image with --build should fail" >&2; exit 1
fi

"$here/install.sh" --help >/dev/null
"$here/install-app.sh" --help >/dev/null
echo "Herald installer tests passed"
