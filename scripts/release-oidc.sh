#!/bin/sh
set -eu

# Sigstore Fulcio only trusts GitHub-issued OIDC tokens. KERN exposes its own
# job OIDC issuer on ACTIONS_ID_TOKEN_REQUEST_URL, which Fulcio rejects, so
# skip keyless Cosign/attestation there instead of failing the release.
if [ -n "${ACTIONS_ID_TOKEN_REQUEST_URL:-}" ] && [ "${KERN:-}" != "true" ]; then
  echo "enabled=true"
else
  echo "enabled=false"
  if [ "${KERN:-}" = "true" ]; then
    echo "KERN job OIDC is not trusted by Sigstore Fulcio; skipping keyless image signing and attestation." >&2
  else
    echo "OIDC token issuer not configured; skipping keyless image signing and attestation." >&2
  fi
fi
