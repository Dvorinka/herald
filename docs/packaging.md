# Packaging

How herald artifacts are built and published. Both channels are produced by
`.github/workflows/release.yml` on every `v*` tag push (e.g. `v0.2.0`).

## Static binaries (GoReleaser)

`.goreleaser.yaml` builds CGO-free `herald` binaries for
linux/darwin × amd64/arm64 (tar.gz) and windows × amd64/arm64 (zip),
each stamped with the release version
(`-X main.version=<tag>`, runnable as `herald version`), packaged with
`LICENSE`/`README.md`, plus a sha256 `checksums.txt`.
Verify a download with `sha256sum -c checksums.txt` (or `shasum -a 256 -c`).
Asset names are `herald_<version>_<os>_<arch>.tar.gz` (`.zip` on Windows),
e.g. `herald_1.0.3_linux_amd64.tar.gz` under tag `v1.0.3`.

**Recommended install:** the one-liners in [`scripts/install.sh`](../scripts/install.sh)
(Linux/macOS) and [`scripts/install.ps1`](../scripts/install.ps1) (Windows)
detect OS/arch, download the matching asset from GitHub Releases, verify it
against `checksums.txt` when published, and install `herald` to
`$PREFIX/bin`, `~/.local/bin`, or `%LOCALAPPDATA%\Programs\herald`
(Windows, user PATH updated). Pin with `HERALD_VERSION=vX.Y.Z`;
`install.sh --dry-run` prints the chosen asset URL without downloading.
The scripts only install the binary+embedded dashboard; Postgres is still
required (see `docker-compose.yml`). Windows binaries ship from the first
release cut with the windows build in `.goreleaser.yaml`.

Local checks:

```sh
goreleaser check
goreleaser build --snapshot --clean   # builds into dist/, no publish
```

## Container image (GHCR, signed)

The same tag builds the multi-arch (`linux/amd64`, `linux/arm64`) image
from the repo `Dockerfile` and pushes it to
`ghcr.io/Dvorinka/herald:<version>` (plus `<major>.<minor>` and `latest`).
`VERSION` is passed as a build arg so `herald version` inside the image
matches the tag. The pushed digest is signed keylessly with cosign
(Sigstore, via the workflow's OIDC identity); verify with:

```sh
cosign verify ghcr.io/Dvorinka/herald:<version> \
  --certificate-identity-regexp 'https://github.com/Dvorinka/herald/.*' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

The image is the distroless static base from the `Dockerfile`: no shell,
nonroot, port 8080, `serve` by default. Migrations are embedded in the
binary (`herald migrate up`).

## Cutting a release

1. Land changes on `main`; confirm `just check` is green.
2. Add the release's `CHANGELOG.md` section (and merge it through a PR).
3. Push a tag `vX.Y.Z`. Do not move a published tag; publish `vX.Y.Z+1` instead.
4. The workflow publishes the GitHub release, binaries, and signed image.
5. Smoke the artifacts: run the binary's `herald version`, pull the image,
   `herald migrate up` against a scratch Postgres, send one email.
