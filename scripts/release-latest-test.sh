#!/bin/sh
set -eu
script=$(dirname "$(realpath "$0")")/release-latest.sh
repo=$(mktemp -d)
trap 'rm -rf "$repo"' EXIT
cd "$repo"
git init -q
git config user.name "Release test"
git config user.email "release@example.org"
git config tag.gpgSign false
git config commit.gpgSign false
git commit -qm "Test" --allow-empty
git tag v1.0.0
git tag -a v1.1.0 -m 'Release v1.1.0'
git tag -a v1.2.0 -m 'Release v1.2.0 [version-only]'
test "$(sh "$script" refs/tags/v1.0.0)" = latest=true
test "$(sh "$script" refs/tags/v1.1.0)" = latest=true
test "$(sh "$script" refs/tags/v1.2.0)" = latest=false
if sh "$script" refs/tags/v2.0.0 2>/dev/null; then exit 1; fi
git commit -qm "Advance" --allow-empty
if sh "$script" refs/tags/v1.2.0 2>/dev/null; then exit 1; fi
