#!/usr/bin/env bash
# ROADMAP 7.4 constrained re-run: the harness and a dedicated Postgres
# share two logical CPUs (0,1 - SMT siblings of one physical core,
# stricter than a 2-physical-core reading) under a combined 4 GiB
# ceiling (Postgres 3g + harness 1g). This is the executable form of
# the constrained runs recorded in docs/load-testing.md; before this
# script they were ad-hoc shell commands reproducible only from prose.
#
# Usage: scripts/loadtest-constrained.sh [loadtest flags...]
#   scripts/loadtest-constrained.sh -only send -send-requests 3000 -send-concurrency 16
#   scripts/loadtest-constrained.sh -only outbound -send-requests 3000 -outbox-workers 1
# Env: LOADTEST_CPUS (default 0,1), LOADTEST_PORT (default 55432),
#      HERALD_PG_IMAGE (default postgres:16). The scratch container is
#      always removed on exit; the harness drops its own database.
set -euo pipefail

CPUS="${LOADTEST_CPUS:-0,1}"
PORT="${LOADTEST_PORT:-55432}"
IMAGE="${HERALD_PG_IMAGE:-postgres:16}"
NAME="herald-loadtest-pg-$$"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
BIN="${TMPDIR:-$ROOT/.cache-tmp}/loadtest-constrained-bin"
mkdir -p "$(dirname "$BIN")"

cleanup() { docker rm -f "$NAME" >/dev/null 2>&1 || true; }
trap cleanup EXIT

docker rm -f "$NAME" >/dev/null 2>&1 || true
docker run -d --name "$NAME" --cpus=2 --cpuset-cpus="$CPUS" --memory=3g \
  -e POSTGRES_USER=herald -e POSTGRES_PASSWORD=herald -e POSTGRES_DB=herald \
  -p "127.0.0.1:$PORT:5432" "$IMAGE" >/dev/null
for _ in $(seq 1 60); do
  docker exec "$NAME" pg_isready -U herald >/dev/null 2>&1 && break
  sleep 1
done
docker exec "$NAME" pg_isready -U herald >/dev/null
# Give the port-forward/startup a moment to settle before the first connection.
sleep 1 >/dev/null

export HERALD_DATABASE_URL="postgres://herald:herald@127.0.0.1:$PORT/herald?sslmode=disable"
(cd "$ROOT" && go build -o "$BIN" ./scripts/loadtest)

set +e
if command -v systemd-run >/dev/null 2>&1 && command -v taskset >/dev/null 2>&1; then
  systemd-run --user --scope -q -p MemoryMax=1G \
    --setenv=GOMAXPROCS=2 --setenv=HERALD_DATABASE_URL="$HERALD_DATABASE_URL" \
    taskset -c "$CPUS" "$BIN" "$@"
  RC=$?
elif command -v taskset >/dev/null 2>&1; then
  echo "warning: systemd-run absent; memory ceiling not applied" >&2
  taskset -c "$CPUS" "$BIN" "$@"
  RC=$?
else
  echo "warning: taskset absent; CPU pinning not applied - results are not the constrained method" >&2
  "$BIN" "$@"
  RC=$?
fi
set -e
cleanup
exit "$RC"
