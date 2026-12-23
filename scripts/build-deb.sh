#!/bin/sh
set -eu

# build-deb.sh
# Packages an already-built release tarball (from scripts/package-release.sh)
# into a .deb. Requires dpkg-deb (Linux).
#
# Usage:
#   ./scripts/build-deb.sh <version> <path-to-tarball> [deb-arch]
#
# The deb arch is derived from the tarball name (linux-amd64 -> amd64,
# linux-arm64 -> arm64) unless given explicitly.
#
# Output lands in dist/.

ROOT=$(cd "$(dirname "$0")/.." && pwd)
VERSION="${1:?usage: build-deb.sh <version> <tarball> [deb-arch]}"
TARBALL_PATH="${2:?usage: build-deb.sh <version> <tarball> [deb-arch]}"
DEBARCH="${3:-}"

[ -f "$TARBALL_PATH" ] || { echo "Tarball not found: $TARBALL_PATH" >&2; exit 1; }
TARBALL=$(basename "$TARBALL_PATH")

if [ -z "$DEBARCH" ]; then
  case "$TARBALL" in
    *-linux-amd64.tar.gz) DEBARCH="amd64" ;;
    *-linux-arm64.tar.gz) DEBARCH="arm64" ;;
    *) echo "Cannot derive deb arch from: $TARBALL (pass it explicitly)" >&2; exit 1 ;;
  esac
fi

command -v dpkg-deb >/dev/null 2>&1 || { echo "dpkg-deb not found (Linux required)" >&2; exit 1; }

DIST_DIR="$ROOT/dist"
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT

# Tarball layout: bin/stui (+ LICENSE)
tar -xzf "$TARBALL_PATH" -C "$WORK"

PKG="$WORK/pkgroot"
mkdir -p "$PKG/DEBIAN" "$PKG/usr/bin" "$PKG/usr/share/doc/stui"
install -m 0755 "$WORK/bin/stui" "$PKG/usr/bin/stui"
if [ -f "$WORK/LICENSE" ]; then
  install -m 0644 "$WORK/LICENSE" "$PKG/usr/share/doc/stui/copyright"
fi

SIZE_KB=$(du -k "$PKG/usr/bin/stui" | awk '{print $1}')

cat > "$PKG/DEBIAN/control" <<CONTROL
Package: stui
Version: ${VERSION}
Architecture: ${DEBARCH}
Maintainer: Noel <weewoo@kabelsalat.ch>
Section: net
Priority: optional
Depends: openssh-client
Installed-Size: ${SIZE_KB}
Description: Terminal SSH/SFTP client with FIDO2/YubiKey support
 stui is a keyboard-driven terminal SSH/SFTP client built on the Charm
 ecosystem. It manages hosts and keys from ~/.ssh/config, keeps one
 multiplexed OpenSSH ControlMaster connection per instance, offers a
 dual-pane SFTP browser and port forwarding, and supports FIDO2/YubiKey
 security keys via OpenSSH's ssh-sk-helper.
CONTROL

NAME="stui_${VERSION}_${DEBARCH}.deb"
mkdir -p "$DIST_DIR"
rm -f "$DIST_DIR/$NAME" "$DIST_DIR/$NAME.sha256"
dpkg-deb --build --root-owner-group "$PKG" "$DIST_DIR/$NAME"

if command -v sha256sum >/dev/null 2>&1; then
  SHA_CMD="sha256sum"
else
  SHA_CMD="shasum -a 256"
fi
( cd "$DIST_DIR" && $SHA_CMD "$NAME" > "$NAME.sha256" )

echo
echo "==> DEB built: $DIST_DIR/$NAME"
cat "$DIST_DIR/$NAME.sha256"