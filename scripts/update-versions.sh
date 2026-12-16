#!/bin/sh
set -eu

# update-versions.sh
# Updates dependency versions in versions.env
#
# Usage:
#   ./scripts/update-versions.sh [--openssh TAG] [--openssl TAG] [--libcbor TAG] [--libfido2 TAG] [--zlib TAG]
#
# If a parameter is not provided or is empty, the current value in versions.env is retained.

ROOT=$(cd "$(dirname "$0")/.." && pwd)
ENV_FILE="$ROOT/versions.env"

if [ ! -f "$ENV_FILE" ]; then
  echo "Error: $ENV_FILE not found." >&2
  exit 1
fi

OPENSSH_TAG=""
OPENSSL_TAG=""
LIBCBOR_TAG=""
LIBFIDO2_TAG=""
ZLIB_TAG=""

while [ $# -gt 0 ]; do
  case "$1" in
    --openssh|--openssh-tag)
      OPENSSH_TAG="$2"; shift 2 ;;
    --openssl|--openssl-tag)
      OPENSSL_TAG="$2"; shift 2 ;;
    --libcbor|--libcbor-tag)
      LIBCBOR_TAG="$2"; shift 2 ;;
    --libfido2|--libfido2-tag)
      LIBFIDO2_TAG="$2"; shift 2 ;;
    --zlib|--zlib-tag)
      ZLIB_TAG="$2"; shift 2 ;;
    -h|--help)
      echo "Usage: $0 [--openssh TAG] [--openssl TAG] [--libcbor TAG] [--libfido2 TAG] [--zlib TAG]"
      exit 0
      ;;
    *)
      echo "Unknown option: $1" >&2
      exit 1
      ;;
  esac
done

update_var() {
  var_name="$1"
  new_value="$2"
  if [ -n "$new_value" ]; then
    # Replace the variable line in versions.env
    cp -p "$ENV_FILE" "$ENV_FILE.tmp"
    awk -v var="$var_name" -v val="$new_value" '
      $0 ~ "^" var "=" { print var "=" val; next }
      { print }
    ' "$ENV_FILE" > "$ENV_FILE.tmp"
    mv "$ENV_FILE.tmp" "$ENV_FILE"
    echo "Updated $var_name -> $new_value"
  fi
}

update_var "OPENSSH_TAG" "$OPENSSH_TAG"
update_var "OPENSSL_TAG" "$OPENSSL_TAG"
update_var "LIBCBOR_TAG" "$LIBCBOR_TAG"
update_var "LIBFIDO2_TAG" "$LIBFIDO2_TAG"
update_var "ZLIB_TAG" "$ZLIB_TAG"

echo "Current versions.env:"
cat "$ENV_FILE"
