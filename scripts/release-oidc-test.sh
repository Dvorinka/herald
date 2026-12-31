#!/bin/sh
set -eu
dir=$(dirname "$(realpath "$0")")
script="$dir/release-oidc.sh"

test "$(env -u KERN ACTIONS_ID_TOKEN_REQUEST_URL=https://pipelines.actions.githubusercontent.com/token sh "$script" 2>/dev/null)" = "enabled=true"
test "$(env -u KERN -u ACTIONS_ID_TOKEN_REQUEST_URL sh "$script" 2>/dev/null)" = "enabled=false"
test "$(env KERN=true ACTIONS_ID_TOKEN_REQUEST_URL=https://kern.tdvorak.dev/api/v1/runners/jobs/j/oidc-token sh "$script" 2>/dev/null)" = "enabled=false"
test "$(env -u ACTIONS_ID_TOKEN_REQUEST_URL KERN=true sh "$script" 2>/dev/null)" = "enabled=false"
