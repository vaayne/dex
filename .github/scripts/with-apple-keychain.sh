#!/usr/bin/env bash
set -euo pipefail

: "${DEX_APPLE_P12_B64:?Set the base64 signing identity}"
: "${DEX_APPLE_P12_PASSWORD:?Set the signing identity password}"
: "${DEX_APPLE_CERT_SHA256:?Set the signing certificate SHA-256}"
if [[ $# -eq 0 ]]; then
  echo 'Usage: with-apple-keychain.sh command [args...]' >&2
  exit 2
fi

original_umask=$(umask)
umask 077
work=$(mktemp -d)
keychain="$work/release.keychain-db"
cleanup() {
  local status=$?
  if [[ -f "$keychain" ]]; then
    asc signing keychain delete --keychain "$keychain" --confirm >/dev/null || true
  fi
  rm -rf "$work" || true
  exit "$status"
}
trap cleanup EXIT

printf '%s' "$DEX_APPLE_P12_B64" | base64 --decode > "$work/identity.p12"
printf '%s' "$DEX_APPLE_P12_PASSWORD" > "$work/identity-password"
unset DEX_APPLE_P12_B64 DEX_APPLE_P12_PASSWORD
openssl rand -hex 32 > "$work/keychain-password"
receipt=$(asc signing keychain install --identity "$work/identity.p12" \
  --identity-password-file "$work/identity-password" --keychain "$keychain" \
  --keychain-password-file "$work/keychain-password" \
  --expected-certificate-sha256 "$DEX_APPLE_CERT_SHA256" --add-apple-intermediates \
  --add-to-search-list --confirm --output json)
rm -f "$work/identity.p12" "$work/identity-password" "$work/keychain-password"
DEX_APPLE_SIGN_IDENTITY=$(jq -er '.certificateSha1 | select(length > 0)' <<< "$receipt")
export DEX_APPLE_SIGN_IDENTITY
umask "$original_umask"
"$@"
