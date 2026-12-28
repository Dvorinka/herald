#!/bin/sh
# Restore the annotated release tag fetched by the repository.
# actions/checkout can replace an annotated tag ref with a lightweight ref at
# the same commit; scripts/release-latest.sh needs the original tag metadata.
set -eu
ref=${1:?expected a release tag ref}
case "$ref" in
  refs/tags/v*) ;;
  *) echo "expected refs/tags/v*" >&2; exit 1 ;;
esac
git fetch --force --no-tags origin "+$ref:$ref" >/dev/null 2>&1 || {
  echo "failed to restore release tag" >&2
  exit 1
}
git show-ref --verify --quiet "$ref" || { echo "missing release tag" >&2; exit 1; }
