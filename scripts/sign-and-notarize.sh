#!/bin/sh
set -eu

# Usage:
#   ./scripts/sign-and-notarize.sh [bundle_dir] [signing_identity] [notary_profile]
#
# Examples:
#   # Ad-hoc sign for local development:
#   ./scripts/sign-and-notarize.sh build/openssh
#
#   # Developer ID Application signing:
#   ./scripts/sign-and-notarize.sh build/openssh "Developer ID Application: Your Name (TEAM_ID)"
#
#   # Developer ID signing + Notarization:
#   ./scripts/sign-and-notarize.sh build/openssh "Developer ID Application: Your Name (TEAM_ID)" "NOTARY_PROFILE"

BUNDLE_DIR="${1:-build/openssh}"
IDENTITY="${2:--}"
NOTARY_PROFILE="${3:-}"

if [ ! -d "$BUNDLE_DIR" ]; then
  echo "Error: Bundle directory $BUNDLE_DIR does not exist." >&2
  exit 1
fi

echo "==> Signing binaries in $BUNDLE_DIR with identity: $IDENTITY"

SIGN_FLAGS="--force"
if [ "$IDENTITY" != "-" ]; then
  SIGN_FLAGS="$SIGN_FLAGS --options runtime --timestamp --sign $IDENTITY"
else
  SIGN_FLAGS="$SIGN_FLAGS --sign -"
fi

# Sign all binaries in bin/ and libexec/
for b in "$BUNDLE_DIR"/bin/* "$BUNDLE_DIR"/libexec/*; do
  [ -f "$b" ] || continue
  echo "Signing $b..."
  codesign $SIGN_FLAGS "$b"
  echo "Verifying signature of $b..."
  codesign --verify --deep --strict --verbose=2 "$b"
done

echo "==> All binaries in $BUNDLE_DIR signed and verified successfully."

if [ -n "$NOTARY_PROFILE" ] && [ "$IDENTITY" != "-" ]; then
  echo "==> Packaging and submitting for notarization using profile: $NOTARY_PROFILE"
  ARCHIVE="/tmp/stui-openssh-bundle-$$.zip"
  (cd "$BUNDLE_DIR" && zip -r -q "$ARCHIVE" bin libexec share)
  
  echo "Submitting $ARCHIVE to Apple Notary Service..."
  xcrun notarytool submit "$ARCHIVE" --keychain-profile "$NOTARY_PROFILE" --wait
  rm -f "$ARCHIVE"
  echo "==> Notarization completed."
fi
