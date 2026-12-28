#!/bin/sh
# A release can publish versioned images without updating the production alias.
set -eu
ref=${1:?expected a release tag ref}
case "$ref" in
  refs/tags/v*) ;;
  *) echo "expected refs/tags/v*" >&2; exit 1 ;;
esac
git show-ref --verify --quiet "$ref" || { echo "missing release tag" >&2; exit 1; }
test "$(git rev-parse "$ref^{commit}")" = "$(git rev-parse HEAD)" || {
  echo "release tag does not match the checkout" >&2
  exit 1
}
subject=$(git for-each-ref --format='%(contents:subject)' "$ref")
case "$subject" in
  *'[version-only]'*) echo 'latest=false' ;;
  *) echo 'latest=true' ;;
esac
