#!/bin/sh
set -eu

# build-rpm.sh
# Packages an already-built release tarball (from scripts/package-release.sh)
# into an RPM. Requires rpm/rpm-build (Linux; on macOS `brew install rpm`).
#
# Usage:
#   ./scripts/build-rpm.sh <version> <path-to-tarball> [rpm-arch]
#
# The RPM arch is derived from the tarball name (linux-amd64 -> x86_64,
# linux-arm64 -> aarch64) unless given explicitly.
#
# Output lands in dist/rpmbuild/RPMS/<arch>/.

ROOT=$(cd "$(dirname "$0")/.." && pwd)
VERSION="${1:?usage: build-rpm.sh <version> <tarball> [rpm-arch]}"
TARBALL_PATH="${2:?usage: build-rpm.sh <version> <tarball> [rpm-arch]}"
RPMARCH="${3:-}"

[ -f "$TARBALL_PATH" ] || { echo "Tarball not found: $TARBALL_PATH" >&2; exit 1; }
TARBALL=$(basename "$TARBALL_PATH")

if [ -z "$RPMARCH" ]; then
  case "$TARBALL" in
    *-linux-amd64.tar.gz) RPMARCH="x86_64" ;;
    *-linux-arm64.tar.gz) RPMARCH="aarch64" ;;
    *) echo "Cannot derive RPM arch from: $TARBALL (pass it explicitly)" >&2; exit 1 ;;
  esac
fi

command -v rpmbuild >/dev/null 2>&1 || { echo "rpmbuild not found — install rpm/rpm-build" >&2; exit 1; }

TOPDIR="$ROOT/dist/rpmbuild"
rm -rf "$TOPDIR"
mkdir -p "$TOPDIR"/{BUILD,RPMS,SOURCES,SPECS,SRPMS}
cp "$TARBALL_PATH" "$TOPDIR/SOURCES/"

echo "==> Building RPM ($RPMARCH) from $TARBALL..."
rpmbuild \
  --define "_topdir $TOPDIR" \
  --define "_stui_version ${VERSION}" \
  --define "_stui_tarball ${TARBALL}" \
  --target "$RPMARCH" \
  -bb "$ROOT/packaging/rpm/stui.spec"

RPM=$(find "$TOPDIR/RPMS" -name '*.rpm' | head -1)
[ -n "$RPM" ] || { echo "rpmbuild produced no RPM" >&2; exit 1; }

# Checksum next to the RPM (matches the release pipeline convention)
if command -v sha256sum >/dev/null 2>&1; then
  SHA_CMD="sha256sum"
else
  SHA_CMD="shasum -a 256"
fi
( cd "$(dirname "$RPM")" && $SHA_CMD "$(basename "$RPM")" > "$(basename "$RPM").sha256" )

echo
echo "==> RPM built: $RPM"
cat "$RPM.sha256"