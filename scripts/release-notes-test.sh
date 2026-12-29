#!/bin/sh
set -eu

dir=$(dirname "$(realpath "$0")")
repo_root=$(dirname "$dir")
script="$dir/release-notes.sh"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

out_v=$(sh "$script" v1.12.0 "$repo_root/CHANGELOG.md")
out_plain=$(sh "$script" 1.12.0 "$repo_root/CHANGELOG.md")
test "$out_v" = "$out_plain"
printf '%s\n' "$out_v" | grep -q 'Integrated Costs view'

cat >"$tmp/CHANGELOG.md" <<'EOF'
# Changelog

## [Unreleased]

## [v2.3.4] - 2026-12-30

### Added
- Example feature.

### Fixed
- Example fix.

## [v2.3.3] - 2026-12-29

### Changed
- Earlier change.
EOF

got=$(sh "$script" refs/tags/v2.3.4 "$tmp/CHANGELOG.md")
printf '%s\n' "$got" | grep -q 'Example feature.'
printf '%s\n' "$got" | grep -q 'Example fix.'
if printf '%s\n' "$got" | grep -q 'Earlier change.'; then exit 1; fi
if sh "$script" v9.9.9 "$tmp/CHANGELOG.md" 2>/dev/null; then exit 1; fi
if sh "$script" Unreleased "$tmp/CHANGELOG.md" 2>/dev/null; then exit 1; fi
