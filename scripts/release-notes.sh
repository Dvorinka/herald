#!/bin/sh
# Extract a matching version section from CHANGELOG.md for GitHub Releases.
set -eu

raw_version=${1:?usage: release-notes.sh <tag-or-version> [CHANGELOG.md]}
changelog=${2:-CHANGELOG.md}

test -f "$changelog" || {
  echo "missing changelog file: $changelog" >&2
  exit 1
}

norm=${raw_version#refs/tags/}
norm=${norm#v}

notes=$(awk -v target="$norm" '
  /^## \[/ {
    if (found) exit
    line = $0
    sub(/^## \[/, "", line)
    sub(/\].*$/, "", line)
    sub(/^v/, "", line)
    if (line == target) {
      found = 1
      next
    }
  }
  found { print }
' "$changelog" | awk '
  NF { seen = 1 }
  seen { lines[++n] = $0; if (NF) last = n }
  END {
    for (i = 1; i <= last; i++) print lines[i]
  }
')

if [ -z "$notes" ]; then
  echo "no changelog section found for $raw_version in $changelog" >&2
  exit 1
fi

printf '%s\n' "$notes"
