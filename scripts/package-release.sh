#!/bin/sh
set -eu

# package-release.sh
# Builds, packages, and prepares stui and its isolated OpenSSH bundle for Homebrew distribution.
#
# Usage:
#   ./scripts/package-release.sh [version] [signing_identity]
#
# Examples:
#   ./scripts/package-release.sh 0.1.0
#   ./scripts/package-release.sh 0.1.0 "Developer ID Application: Your Name (TEAM_ID)"

ROOT=$(cd "$(dirname "$0")/.." && pwd)
VERSION="${1:-0.1.0}"
IDENTITY="${2:--}"

ARCH=$(uname -m)
case "$ARCH" in
  arm64)  GOARCH=arm64; BREW_ARCH=arm64 ;;
  x86_64) GOARCH=amd64; BREW_ARCH=amd64 ;;
  *) echo "Unsupported architecture: $ARCH" >&2; exit 1 ;;
esac

DIST_DIR="$ROOT/dist"
STAGE_DIR="$DIST_DIR/stage"
PKG_NAME="stui-v${VERSION}-darwin-${BREW_ARCH}"
TARBALL="${PKG_NAME}.tar.gz"

echo "==> Building stui v${VERSION} for darwin-${BREW_ARCH}..."

# 1. Build isolated OpenSSH bundle if needed
if [ ! -f "$ROOT/build/openssh/bin/ssh" ] || [ ! -f "$ROOT/build/openssh/libexec/ssh-sk-helper" ]; then
  echo "==> Building OpenSSH bundle..."
  sh "$ROOT/build-stui.sh"
else
  echo "==> Existing OpenSSH bundle found at $ROOT/build/openssh"
fi

# 2. Verify OpenSSH bundle integrity and static linkage
echo "==> Verifying OpenSSH bundle integrity..."
. "$ROOT/stui-env.sh"
stui_verify

# 3. Clean and prepare staging directory
rm -rf "$STAGE_DIR" "$DIST_DIR/$TARBALL"
mkdir -p "$STAGE_DIR/bin" "$STAGE_DIR/libexec/openssh"

# 4. Build Go binary
echo "==> Compiling stui Go binary..."
CGO_ENABLED=0 GOOS=darwin GOARCH="$GOARCH" go build \
  -trimpath \
  -ldflags="-s -w -X main.Version=v${VERSION}" \
  -o "$STAGE_DIR/bin/stui" \
  "$ROOT/cmd/stui"

# 5. Copy OpenSSH bundle to libexec/openssh
echo "==> Staging OpenSSH bundle to libexec/openssh..."
cp -R "$ROOT/build/openssh/"* "$STAGE_DIR/libexec/openssh/"

# 6. Sign binaries with codesign
echo "==> Signing binaries (identity: $IDENTITY)..."
"$ROOT/scripts/sign-and-notarize.sh" "$STAGE_DIR/libexec/openssh" "$IDENTITY"

SIGN_FLAGS="--force"
if [ "$IDENTITY" != "-" ]; then
  SIGN_FLAGS="$SIGN_FLAGS --options runtime --timestamp --sign $IDENTITY"
else
  SIGN_FLAGS="$SIGN_FLAGS --sign -"
fi
codesign $SIGN_FLAGS "$STAGE_DIR/bin/stui"
codesign --verify --deep --strict --verbose=2 "$STAGE_DIR/bin/stui"

# 7. Create distribution tarball
echo "==> Creating distribution archive: $DIST_DIR/$TARBALL"
mkdir -p "$DIST_DIR"
(cd "$STAGE_DIR" && tar -czf "$DIST_DIR/$TARBALL" bin libexec)

# 8. Compute SHA256 checksum
SHA256=$(shasum -a 256 "$DIST_DIR/$TARBALL" | awk '{print $1}')
echo "$SHA256  $TARBALL" > "$DIST_DIR/${TARBALL}.sha256"

echo
echo "============================================================"
echo "Release package created successfully!"
echo "Archive:  $DIST_DIR/$TARBALL"
echo "SHA256:   $SHA256"
echo "Checksum: $DIST_DIR/${TARBALL}.sha256"
echo "============================================================"
