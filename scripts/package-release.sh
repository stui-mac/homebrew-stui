#!/bin/sh
set -eu

# package-release.sh
# Builds and packages the stui binary for Homebrew distribution.
# OpenSSH is provided at runtime by the Homebrew "openssh" dependency,
# so the release tarball only contains the stui binary (plus LICENSE,
# which the RPM packaging consumes).
#
# Usage:
#   ./scripts/package-release.sh [version] [signing_identity]
#
# Environment:
#   GOOS    target OS (default: darwin; also supports linux)
#   GOARCH  target arch (default: host arch; supports arm64, amd64)
#
# Examples:
#   ./scripts/package-release.sh 0.1.0
#   ./scripts/package-release.sh 0.1.0 "Developer ID Application: Your Name (TEAM_ID)"
#   GOOS=linux GOARCH=amd64 ./scripts/package-release.sh 0.1.0

ROOT=$(cd "$(dirname "$0")/.." && pwd)
VERSION="${1:-0.1.0}"
IDENTITY="${2:--}"

GOOS="${GOOS:-darwin}"
GOARCH="${GOARCH:-$(uname -m)}"
case "$GOOS" in
  darwin|linux) ;;
  *) echo "Unsupported GOOS: $GOOS" >&2; exit 1 ;;
esac
case "$GOARCH" in
  arm64|amd64) ;;
  *) echo "Unsupported GOARCH: $GOARCH" >&2; exit 1 ;;
esac

DIST_DIR="$ROOT/dist"
STAGE_DIR="$DIST_DIR/stage"
PKG_NAME="stui-v${VERSION}-${GOOS}-${GOARCH}"
TARBALL="${PKG_NAME}.tar.gz"

echo "==> Building stui v${VERSION} for ${GOOS}-${GOARCH}..."

# 1. Clean and prepare staging directory
rm -rf "$STAGE_DIR" "$DIST_DIR/$TARBALL"
mkdir -p "$STAGE_DIR/bin"

# Bundle the license (used by the RPM/DEB packaging)
PKG_FILES="bin"
if [ -f "$ROOT/LICENSE" ]; then
  cp "$ROOT/LICENSE" "$STAGE_DIR/LICENSE"
  PKG_FILES="bin LICENSE"
fi

# 2. Build Go binary
echo "==> Compiling stui Go binary..."
CGO_ENABLED=0 GOOS="$GOOS" GOARCH="$GOARCH" go build \
  -trimpath \
  -ldflags="-s -w -X main.Version=v${VERSION}" \
  -o "$STAGE_DIR/bin/stui" \
  "$ROOT/cmd/stui"

# 3. Sign the binary (macOS only)
if [ "$GOOS" = "darwin" ]; then
  echo "==> Signing stui (identity: $IDENTITY)..."
  SIGN_FLAGS="--force"
  if [ "$IDENTITY" != "-" ]; then
    SIGN_FLAGS="$SIGN_FLAGS --options runtime --timestamp --sign $IDENTITY"
  else
    SIGN_FLAGS="$SIGN_FLAGS --sign -"
  fi
  codesign $SIGN_FLAGS "$STAGE_DIR/bin/stui"
  codesign --verify --deep --strict --verbose=2 "$STAGE_DIR/bin/stui"
else
  echo "==> Skipping codesign (GOOS=$GOOS)"
fi

# 4. Create distribution tarball
echo "==> Creating distribution archive: $DIST_DIR/$TARBALL"
mkdir -p "$DIST_DIR"
# shellcheck disable=SC2086  # PKG_FILES is intentionally word-split
(cd "$STAGE_DIR" && tar -czf "$DIST_DIR/$TARBALL" $PKG_FILES)

# 5. Compute SHA256 checksum
SHA256=$(shasum -a 256 "$DIST_DIR/$TARBALL" | awk '{print $1}')
echo "$SHA256  $TARBALL" > "$DIST_DIR/${TARBALL}.sha256"

echo
echo "============================================================"
echo "Release package created successfully!"
echo "Archive:  $DIST_DIR/$TARBALL"
echo "SHA256:   $SHA256"
echo "Checksum: $DIST_DIR/${TARBALL}.sha256"
echo "============================================================"