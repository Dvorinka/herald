#!/usr/bin/env bash
# Herald self-hosted app installer (Docker Compose, PostgreSQL included).
#
#   curl -fsSL https://raw.githubusercontent.com/Dvorinka/herald/main/scripts/install-app.sh | bash
#
# Downloads a Herald release checkout, generates the required application
# secret in .env, and builds and starts PostgreSQL, migrations and the API +
# dashboard. Use scripts/install.sh for the single-binary CLI deployment.
# Options:
#   --version vX.Y.Z     install a pinned release tag (default: latest release)
#   --dir DIR            target directory (default: ./herald-app)
#   --port PORT          published dashboard port (default: 8080)
#   --no-start           prepare the checkout and .env, do not run Docker Compose
#   --dry-run            print the plan; write and start nothing
#   --force              extract over an existing non-empty target directory
#   -h, --help           show this help
# Environment overrides: HERALD_VERSION, HERALD_DIR, HERALD_PORT,
# HERALD_RELEASE_BASE_URL (source archive base, for mirrors/tests)
set -euo pipefail

REPO="Dvorinka/herald"
VERSION="${HERALD_VERSION:-}"
DIR="${HERALD_DIR:-./herald-app}"
PORT="${HERALD_PORT:-8080}"
NO_START=0
DRY_RUN=0
FORCE=0
RELEASE_BASE="${HERALD_RELEASE_BASE_URL:-}"

say()  { printf '\033[1;34m==>\033[0m %s\n' "$*"; }
info() { printf '    %s\n' "$*"; }
die()  { printf '\033[1;31merror:\033[0m %s\n' "$*" >&2; exit 1; }
need() { command -v "$1" >/dev/null 2>&1 || die "required tool not found: $1"; }
usage() { sed -n '2,16p' "$0" | sed 's/^# \{0,1\}//'; exit 0; }

while [[ $# -gt 0 ]]; do
  case "$1" in
    --version) [[ $# -ge 2 ]] || die "--version needs a value, e.g. --version v1.11.0"; VERSION="$2"; shift ;;
    --version=*) VERSION="${1#--version=}" ;;
    --dir) [[ $# -ge 2 ]] || die "--dir needs a directory"; DIR="$2"; shift ;;
    --dir=*) DIR="${1#--dir=}" ;;
    --port) [[ $# -ge 2 ]] || die "--port needs a value"; PORT="$2"; shift ;;
    --port=*) PORT="${1#--port=}" ;;
    --no-start) NO_START=1 ;;
    --dry-run) DRY_RUN=1 ;;
    --force) FORCE=1 ;;
    -h|--help) usage ;;
    *) die "unknown argument: $1 (try --help)" ;;
  esac
  shift
done

case "$PORT" in ''|*[!0-9]*) die "--port must be a number" ;; esac
need curl
need tar
if [[ $DRY_RUN -eq 0 && $NO_START -eq 0 ]]; then
  need docker
  docker compose version >/dev/null 2>&1 || die "docker compose v2 is required"
fi

if [[ -z "$VERSION" ]]; then
  if [[ $DRY_RUN -eq 1 ]]; then
    say "dry-run: no version pinned (set HERALD_VERSION or --version vX.Y.Z); skipping latest lookup"
    VERSION="vX.Y.Z"
  else
    loc=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest" 2>/dev/null) ||
      die "could not resolve the latest Herald release - pin one with --version v1.11.0"
    VERSION=${loc##*/tag/}
    [[ -n "$VERSION" && "$VERSION" != "$loc" ]] || die "could not read version from '$loc'"
  fi
fi
case "$VERSION" in v*) ;; *) VERSION="v$VERSION" ;; esac
if [[ -n "$RELEASE_BASE" ]]; then
  src_url="${RELEASE_BASE%/}/$VERSION.tar.gz"
else
  src_url="https://github.com/$REPO/archive/refs/tags/$VERSION.tar.gz"
fi

if [[ -e "$DIR" && ! -d "$DIR" ]]; then die "$DIR exists and is not a directory"; fi
if [[ -d "$DIR" ]] && [[ -n "$(ls -A "$DIR" 2>/dev/null)" ]] && [[ $FORCE -eq 0 ]]; then
  die "$DIR is not empty (use --dir elsewhere or --force to extract over it; an existing .env is preserved)"
fi

if [[ $DRY_RUN -eq 1 ]]; then
  say "dry-run: source $src_url"
  say "dry-run: target $DIR"
  info "writes .env with a generated HERALD_SECRET_KEY and HERALD_PORT=${PORT} (keeps an existing .env)"
  info "starts: docker compose up -d --build"
  info "dashboard: http://127.0.0.1:${PORT}/"
  exit 0
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM
say "Downloading Herald $VERSION"
curl -fsSL -o "$tmp/source.tar.gz" "$src_url" || die "download failed: $src_url"
while IFS= read -r member; do
  [[ -n "$member" ]] || continue
  case "$member" in /*) die "unsafe archive member: $member" ;; esac
  case "/$member/" in */../*) die "unsafe archive member: $member" ;; esac
done < <(tar -tzf "$tmp/source.tar.gz")
mkdir -p "$DIR"
tar -xzf "$tmp/source.tar.gz" -C "$DIR" --strip-components=1 || die "could not extract source archive"
[[ -f "$DIR/docker-compose.yml" ]] || die "extracted source is missing docker-compose.yml"

rand_secret() {
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -base64 32 | tr -d '\n'
  else
    head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' | awk '{print substr($0,1,64)}'
  fi
}
if [[ ! -f "$DIR/.env" ]]; then
  [[ -f "$DIR/.env.example" ]] || die "missing .env.example in source release"
  cp "$DIR/.env.example" "$DIR/.env"
  chmod 600 "$DIR/.env"
  secret=$(rand_secret)
  sed -i.bak \
    -e "s|^HERALD_SECRET_KEY=.*|HERALD_SECRET_KEY=${secret}|" \
    -e "s|^HERALD_PORT=.*|HERALD_PORT=${PORT}|" \
    "$DIR/.env"
  rm -f "$DIR/.env.bak"
  info "wrote $DIR/.env with a generated HERALD_SECRET_KEY (mode 0600)"
else
  info "kept existing $DIR/.env"
fi

if [[ $NO_START -eq 1 ]]; then
  say "Prepared $DIR. Start it with: cd $DIR && docker compose up -d --build"
  exit 0
fi

say "Starting Herald (Postgres, migrations, API and dashboard)"
(cd "$DIR" && docker compose --env-file .env -f docker-compose.yml up -d --build) || die "docker compose failed"
say "Herald is starting at http://127.0.0.1:${PORT}/"
info "Create the first account in the dashboard, or bootstrap with: herald init"
info "Logs: cd $DIR && docker compose logs -f api"
