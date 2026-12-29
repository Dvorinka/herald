#!/bin/sh
# herald one-liner installer (Linux/macOS).
#   curl -fsSL https://raw.githubusercontent.com/Dvorinka/herald/main/scripts/install.sh | sh
# Options: --version v1.2.3 | --prefix DIR | --dry-run   Env: HERALD_VERSION, PREFIX, HERALD_OS, HERALD_ARCH
set -eu

REPO="Dvorinka/herald"
VERSION="${HERALD_VERSION:-}"
PREFIX="${PREFIX:-}"
DRY_RUN=0
while [ $# -gt 0 ]; do
  case "$1" in
  --dry-run) DRY_RUN=1 ;;
  --prefix)
    [ $# -ge 2 ] || {
      echo "error: --prefix needs a directory" >&2; exit 2
    }
    PREFIX=$2; shift
    ;;
  --prefix=*) PREFIX=${1#--prefix=} ;;
  --version=*) VERSION=${1#--version=} ;;
  --version)
    [ $# -ge 2 ] || {
      echo "error: --version needs a value, e.g. --version v1.2.3" >&2; exit 2
    }
    VERSION=$2; shift
    ;;
  -h | --help)
    sed -n '2,4p' "$0"; exit 0
    ;;
  *)
    echo "error: unknown argument: $1 (try --help)" >&2; exit 2
    ;;
  esac
  shift
done

os=$(uname -s)
arch=$(uname -m)
[ -n "${HERALD_OS:-}" ] && os="$HERALD_OS"
[ -n "${HERALD_ARCH:-}" ] && arch="$HERALD_ARCH"
case "$os" in
Linux) os=linux ;;
Darwin) os=darwin ;;
linux | darwin) ;;
*)
  echo "error: unsupported OS '$os' — herald publishes linux/darwin binaries; on Windows use install.ps1" >&2; exit 1
  ;;
esac
case "$arch" in
x86_64 | amd64) arch=amd64 ;;
aarch64 | arm64) arch=arm64 ;;
*)
  echo "error: unsupported architecture '$arch' (amd64/arm64 only)" >&2; exit 1
  ;;
esac

die() {
  echo "error: $*" >&2; exit 1
}
need() { command -v "$1" >/dev/null 2>&1 || die "required tool '$1' not found — install it and re-run"; }
need curl
need tar

if [ -z "$VERSION" ]; then
  if [ "$DRY_RUN" = 1 ]; then
    echo "dry-run: no version pinned (set HERALD_VERSION or --version vX.Y.Z for a URL); skipping latest lookup"
    VERSION="vX.Y.Z"
  else
    loc=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest" 2>/dev/null) ||
      die "could not resolve the latest herald release — check your network, or pin one: --version v1.2.3"
    VERSION=${loc##*/tag/}
    [ -n "$VERSION" ] && [ "$VERSION" != "$loc" ] || die "could not read version from '$loc'"
  fi
fi
case "$VERSION" in v*) vnum=${VERSION#v} ;; *)
  vnum=$VERSION
  VERSION="v$VERSION"
  ;;
esac
asset="herald_${vnum}_${os}_${arch}.tar.gz"
if [ -n "${HERALD_RELEASE_BASE_URL:-}" ]; then
  url="${HERALD_RELEASE_BASE_URL%/}/$VERSION/$asset"
  sumurl="${HERALD_RELEASE_BASE_URL%/}/$VERSION/checksums.txt"
else
  url="https://github.com/$REPO/releases/download/$VERSION/$asset"
  sumurl="https://github.com/$REPO/releases/download/$VERSION/checksums.txt"
fi

if [ "$DRY_RUN" = 1 ]; then
  echo "dry-run: $url"
  echo "dry-run: checksums $sumurl"
  echo "dry-run: os=$os arch=$arch asset=$asset"
  exit 0
fi

# Install directory: $PREFIX/bin, then ~/.local/bin (no sudo), then /usr/local/bin (sudo).
if [ -n "${PREFIX:-}" ]; then
  bin_dir="$PREFIX/bin"
  SUDO=""
elif mkdir -p "$HOME/.local/bin" 2>/dev/null && [ -w "$HOME/.local/bin" ]; then
  bin_dir="$HOME/.local/bin"
  SUDO=""
else
  bin_dir="/usr/local/bin"
  SUDO="sudo"
  command -v sudo >/dev/null 2>&1 || die "no writable install dir found; set PREFIX=/somewhere/writable or install sudo"
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM
echo "herald $VERSION ($os/$arch) -> $url"
curl -fsSL -o "$tmp/$asset" "$url" || die "download failed (404? this release may publish no binary assets yet: https://github.com/$REPO/releases/tag/$VERSION)"
if curl -fsSL -o "$tmp/checksums.txt" "$sumurl" 2>/dev/null; then
  grep " $asset\$" "$tmp/checksums.txt" >"$tmp/one.sum" || die "checksums.txt has no entry for $asset"
  # shellcheck disable=SC2002
  if command -v sha256sum >/dev/null 2>&1; then
    (cd "$tmp" && sha256sum -c one.sum)
  elif command -v shasum >/dev/null 2>&1; then
    (cd "$tmp" && shasum -a 256 -c one.sum)
  else echo "warning: no sha256sum/shasum found — skipping checksum verification" >&2; fi
else
  echo "warning: no checksums.txt for $VERSION — skipping checksum verification" >&2
fi
tar -xzf "$tmp/$asset" -C "$tmp" || die "could not extract $asset"
[ -f "$tmp/herald" ] || die "$asset did not contain a herald binary"
$SUDO mkdir -p "$bin_dir"
$SUDO install -m 0755 "$tmp/herald" "$bin_dir/herald"
echo "installed $bin_dir/herald ($VERSION)"
case ":$PATH:" in *":$bin_dir:"*) ;; *) echo "note: $bin_dir is not on your PATH — add it or run with the full path" ;; esac
"$bin_dir/herald" version 2>/dev/null || true
echo "next: herald needs Postgres (see docker-compose.yml), then 'herald init <slug>' — docs/first-send.md"
