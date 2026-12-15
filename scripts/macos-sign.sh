#!/bin/sh
# GoReleaser build hook: sign, then notarize, one macOS binary.
# Does nothing for other platforms or when no signing identity is configured,
# so snapshots and forks build unsigned.
set -eu
os=$1 binary=$2
[ "$os" = darwin ] && [ -n "${MACOS_SIGN_IDENTITY:-}" ] || exit 0

codesign --force --options runtime --timestamp --sign "$MACOS_SIGN_IDENTITY" "$binary"
codesign --verify --strict "$binary"

[ -n "${APPLE_ID:-}" ] || exit 0
# notarytool takes an archive; Apple records the ticket against the binary inside.
archive=$(mktemp -d)/wt.zip
ditto -c -k "$binary" "$archive"
result=$(xcrun notarytool submit "$archive" --wait --timeout 20m \
  --apple-id "$APPLE_ID" --password "$APPLE_APP_PASSWORD" --team-id "$APPLE_TEAM_ID")
rm -f "$archive"
printf '%s\n' "$result"
# A rejected submission still exits 0.
printf '%s\n' "$result" | grep -q 'status: Accepted'
