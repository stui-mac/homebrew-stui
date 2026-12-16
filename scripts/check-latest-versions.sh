#!/bin/sh
set -eu

# check-latest-versions.sh
# Resolves the latest upstream release tag for every dependency listed in
# versions.env and prints shell assignments, e.g.:
#   OPENSSH_TAG=V_10_7_P1
#   OPENSSL_TAG=openssl-4.1.1
# Prerelease/RC tags are filtered out per dependency via regex.

ROOT=$(cd "$(dirname "$0")/.." && pwd)
. "$ROOT/versions.env"

# latest_tag <repo> <tag-regex>
# Prints the newest tag (version-sorted) matching the regex, or nothing on failure.
latest_tag() {
  repo="$1"; pattern="$2"
  git ls-remote --tags --refs "$repo" 2>/dev/null \
    | sed 's|.*refs/tags/||' \
    | grep -E "$pattern" \
    | sort -V \
    | tail -n 1
}

resolve() {
  var="$1"; url="$2"; pattern="$3"
  current=$(eval echo "\$$var")
  latest=$(latest_tag "$url" "$pattern" || true)
  if [ -z "$latest" ]; then
    echo "WARN: could not resolve latest tag for $var ($current kept)" >&2
    latest="$current"
  fi
  if [ "$latest" = "$current" ]; then
    echo "OK:   $var up to date ($current)" >&2
  else
    echo "NEW:  $var $current -> $latest" >&2
  fi
  echo "$var=$latest"
}

resolve OPENSSH_TAG "$OPENSSH_URL"  '^V_[0-9]+_[0-9]+(_P[0-9]+)?$'
resolve OPENSSL_TAG "$OPENSSL_URL"   '^openssl-[0-9]+\.[0-9]+\.[0-9]+$'
resolve LIBCBOR_TAG "$LIBCBOR_URL"   '^v[0-9]+\.[0-9]+\.[0-9]+$'
resolve LIBFIDO2_TAG "$LIBFIDO2_URL" '^[0-9]+\.[0-9]+\.[0-9]+$'
resolve ZLIB_TAG "$ZLIB_URL"         '^v?[0-9]+\.[0-9]+(\.[0-9]+)?$'