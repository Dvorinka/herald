#!/bin/sh
set -eu
dir=$(dirname "$(realpath "$0")")
script="$dir/release-latest.sh"
restore="$dir/restore-release-tag.sh"
repo=$(mktemp -d)
checkout=
trap 'rm -rf "$repo" $checkout' EXIT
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
# actions/checkout replaces an annotated tag ref with a lightweight ref at
# the same commit; the restore step must recover the [version-only] subject.
git init -q --bare "$repo/remote.git"
git remote add origin "$repo/remote.git"
git push -q origin HEAD:refs/heads/main refs/tags/v1.2.0
git -C "$repo/remote.git" symbolic-ref HEAD refs/heads/main
checkout=$(mktemp -d)
git clone -q "$repo/remote.git" "$checkout"
cd "$checkout"
git fetch -q --no-tags origin "+$(git rev-parse HEAD):refs/tags/v1.2.0"
test "$(sh "$script" refs/tags/v1.2.0)" = latest=true
sh "$restore" refs/tags/v1.2.0
test "$(sh "$script" refs/tags/v1.2.0)" = latest=false
cd "$repo"
git commit -qm "Advance" --allow-empty
if sh "$script" refs/tags/v1.2.0 2>/dev/null; then exit 1; fi
