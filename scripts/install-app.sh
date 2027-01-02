#!/usr/bin/env bash
# Herald self-hosted app installer (Docker Compose, PostgreSQL included).
#
#   curl -fsSL https://raw.githubusercontent.com/Dvorinka/herald/main/scripts/install-app.sh | bash
#
# Downloads a Herald release checkout, generates bootstrap-only secrets in .env
# (with HERALD_ENV_FILE=/etc/herald/herald.env for Settings Sovereignty), and
# starts PostgreSQL, migrations, and the API + dashboard. Use scripts/install.sh
# for the single-binary CLI deployment.
# Options:
#   --version vX.Y.Z     install a pinned release tag (default: latest release)
#   --dir DIR            target directory (default: ./herald-app)
#   --port PORT          published dashboard port (default: 8080)
#   --image IMAGE        use a prebuilt container image instead of building
#   --build              build the image locally from the release checkout
#   --caddy              enable the optional Caddy TLS 1.3 reverse proxy profile
#   --domain HOST        public domain for Caddy and HERALD_PUBLIC_URL
#   --ha                 use docker-compose.ha.yml (multi-replica topology)
#   --no-start           prepare the checkout and .env, do not run Docker Compose
#   --dry-run            print the plan; write and start nothing
#   --force              extract over an existing non-empty target directory
#   -h, --help           show this help
# Environment overrides: HERALD_VERSION, HERALD_DIR, HERALD_PORT, HERALD_IMAGE,
# HERALD_DOMAIN, HERALD_RELEASE_BASE_URL (source archive base, for mirrors/tests)
set -euo pipefail

REPO="Dvorinka/herald"
VERSION="${HERALD_VERSION:-}"
DIR="${HERALD_DIR:-./herald-app}"
PORT="${HERALD_PORT:-8080}"
IMAGE="${HERALD_IMAGE:-}"
BUILD_MODE=""
USE_CADDY=0
DOMAIN="${HERALD_DOMAIN:-}"
USE_HA=0
NO_START=0
DRY_RUN=0
FORCE=0
RELEASE_BASE="${HERALD_RELEASE_BASE_URL:-}"

say()  { printf '\033[1;34m==>\033[0m %s\n' "$*"; }
info() { printf '    %s\n' "$*"; }
die()  { printf '\033[1;31merror:\033[0m %s\n' "$*" >&2; exit 1; }
need() { command -v "$1" >/dev/null 2>&1 || die "required tool not found: $1"; }
usage() { sed -n '2,23p' "$0" | sed 's/^# \{0,1\}//'; exit 0; }

while [[ $# -gt 0 ]]; do
  case "$1" in
    --version) [[ $# -ge 2 ]] || die "--version needs a value, e.g. --version v1.16.1"; VERSION="$2"; shift ;;
    --version=*) VERSION="${1#--version=}" ;;
    --dir) [[ $# -ge 2 ]] || die "--dir needs a directory"; DIR="$2"; shift ;;
    --dir=*) DIR="${1#--dir=}" ;;
    --port) [[ $# -ge 2 ]] || die "--port needs a value"; PORT="$2"; shift ;;
    --port=*) PORT="${1#--port=}" ;;
    --image) [[ $# -ge 2 ]] || die "--image needs a container image reference"; IMAGE="$2"; BUILD_MODE="pull"; shift ;;
    --image=*) IMAGE="${1#--image=}"; BUILD_MODE="pull" ;;
    --build) BUILD_MODE="build" ;;
    --caddy) USE_CADDY=1 ;;
    --domain) [[ $# -ge 2 ]] || die "--domain needs a hostname"; DOMAIN="$2"; shift ;;
    --domain=*) DOMAIN="${1#--domain=}" ;;
    --ha) USE_HA=1 ;;
    --no-start) NO_START=1 ;;
    --dry-run) DRY_RUN=1 ;;
    --force) FORCE=1 ;;
    -h|--help) usage ;;
    *) die "unknown argument: $1 (try --help)" ;;
  esac
  shift
done

case "$PORT" in ''|*[!0-9]*) die "--port must be a number" ;; esac
if [[ $USE_CADDY -eq 1 && -z "$DOMAIN" ]]; then
  die "--caddy requires --domain HOST"
fi
if [[ -n "$IMAGE" && "$BUILD_MODE" == "build" ]]; then
  die "cannot combine --image and --build"
fi
if [[ -z "$BUILD_MODE" ]]; then
  if [[ -n "$IMAGE" ]]; then BUILD_MODE="pull"; else BUILD_MODE="build"; fi
fi

COMPOSE_FILE="docker-compose.yml"
if [[ $USE_HA -eq 1 ]]; then
  COMPOSE_FILE="docker-compose.ha.yml"
elif [[ $USE_CADDY -eq 1 || "$BUILD_MODE" == "pull" ]]; then
  COMPOSE_FILE="docker-compose.prod.yml"
fi

COMPOSE_ARGS=("-f" "$COMPOSE_FILE")
if [[ $USE_CADDY -eq 1 ]]; then
  COMPOSE_ARGS+=("--profile" "caddy")
fi
UP_ARGS=("up" "-d")
if [[ "$BUILD_MODE" == "build" ]]; then
  UP_ARGS+=("--build")
fi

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
      die "could not resolve the latest Herald release - pin one with --version v1.16.1"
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
  info "compose: docker compose --env-file .env ${COMPOSE_ARGS[*]} ${UP_ARGS[*]}"
  info "writes bootstrap .env with generated HERALD_SECRET_KEY, HERALD_ENV_FILE=/etc/herald/herald.env, HERALD_PORT=${PORT}"
  [[ -n "$IMAGE" ]] && info "image: $IMAGE"
  [[ $USE_CADDY -eq 1 ]] && info "caddy domain: $DOMAIN (HERALD_PUBLIC_URL=https://${DOMAIN})"
  [[ $USE_HA -eq 1 ]] && info "topology: high-availability ($COMPOSE_FILE)"
  if [[ $USE_CADDY -eq 1 ]]; then
    info "dashboard: https://${DOMAIN}/"
  else
    info "dashboard: http://127.0.0.1:${PORT}/"
  fi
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
[[ -f "$DIR/$COMPOSE_FILE" ]] || die "extracted source is missing $COMPOSE_FILE"

rand_secret() {
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -base64 32 | tr -d '\n'
  else
    head -c 32 /dev/urandom | base64 | tr -d '\n'
  fi
}

upsert_env() {
  local file="$1" key="$2" val="$3"
  if grep -q "^${key}=" "$file"; then
    sed -i.bak "s|^${key}=.*|${key}=${val}|" "$file"
    rm -f "$file.bak"
  else
    printf '%s=%s\n' "$key" "$val" >> "$file"
  fi
}

if [[ ! -f "$DIR/.env" ]]; then
  if [[ -f "$DIR/.env.example" ]]; then
    cp "$DIR/.env.example" "$DIR/.env"
  else
    : > "$DIR/.env"
  fi
  chmod 600 "$DIR/.env"
  secret=$(rand_secret)
  upsert_env "$DIR/.env" "HERALD_SECRET_KEY" "$secret"
  upsert_env "$DIR/.env" "HERALD_PORT" "$PORT"
  upsert_env "$DIR/.env" "HERALD_ENV_FILE" "/etc/herald/herald.env"
  upsert_env "$DIR/.env" "HERALD_TLS_PQ_MODE" "hybrid"
  if [[ -n "$IMAGE" ]]; then
    upsert_env "$DIR/.env" "HERALD_IMAGE" "$IMAGE"
  fi
  if [[ $USE_CADDY -eq 1 ]]; then
    upsert_env "$DIR/.env" "HERALD_DOMAIN" "$DOMAIN"
    upsert_env "$DIR/.env" "HERALD_PUBLIC_URL" "https://${DOMAIN}"
    upsert_env "$DIR/.env" "HERALD_SECURE_COOKIES" "true"
  fi
  info "wrote $DIR/.env with bootstrap secrets (mode 0600)"
else
  info "kept existing $DIR/.env"
fi

if [[ $NO_START -eq 1 ]]; then
  say "Prepared $DIR. Start it with: cd $DIR && docker compose --env-file .env ${COMPOSE_ARGS[*]} ${UP_ARGS[*]}"
  exit 0
fi

say "Starting Herald (Postgres, migrations, API and dashboard)"
(cd "$DIR" && docker compose --env-file .env "${COMPOSE_ARGS[@]}" "${UP_ARGS[@]}") || die "docker compose failed"
if [[ $USE_CADDY -eq 1 ]]; then
  say "Herald is starting at https://${DOMAIN}/"
else
  say "Herald is starting at http://127.0.0.1:${PORT}/"
fi
info "Create the first account in the dashboard, or bootstrap with: herald init"
info "Configure providers, storage, OIDC, and limits in Settings -> Instance."
info "Logs: cd $DIR && docker compose -f $COMPOSE_FILE logs -f api"
