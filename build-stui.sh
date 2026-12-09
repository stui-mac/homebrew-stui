#!/bin/sh
set -eu

ROOT=$(cd "$(dirname "$0")" && pwd)
. "$ROOT/versions.env"

BUILD="$ROOT/build"
SRC="$BUILD/src"
OBJ="$BUILD/obj"
DEPS="$BUILD/deps"
OUT="$BUILD/openssh"
JOBS=$(sysctl -n hw.ncpu)

for tool in cc cmake pkg-config perl git xcrun otool; do
  command -v "$tool" >/dev/null 2>&1 || { echo "Werkzeug fehlt: $tool" >&2; exit 1; }
done

case "$(uname -m)" in
  arm64)  OPENSSL_TARGET=darwin64-arm64-cc ;;
  x86_64) OPENSSL_TARGET=darwin64-x86_64-cc ;;
  *) echo "Unbekannte Architektur: $(uname -m)" >&2; exit 1 ;;
esac

SDKROOT=$(xcrun --sdk macosx --show-sdk-path)
export SDKROOT
export PKG_CONFIG_LIBDIR="$DEPS/lib/pkgconfig"
unset PKG_CONFIG_PATH

mkdir -p "$SRC" "$OBJ" "$DEPS"
echo "SDK: $SDKROOT"

fetch() {
  url=$1; tag=$2; dir=$3
  if [ -d "$SRC/$dir/.git" ] && [ "$(cat "$SRC/$dir.tag" 2>/dev/null)" = "$tag" ]; then
    return
  fi
  rm -rf "$SRC/$dir" "$SRC/$dir.tag"
  git -c advice.detachedHead=false clone --quiet --depth 1 --branch "$tag" "$url" "$SRC/$dir"
  echo "$tag" > "$SRC/$dir.tag"
}

if [ ! -f "$DEPS/lib/libz.a" ]; then
  echo "== zlib $ZLIB_TAG"
  fetch "$ZLIB_URL" "$ZLIB_TAG" zlib
  (cd "$SRC/zlib" && ./configure --static --prefix="$DEPS" \
    && make -j"$JOBS" && make install)
fi

if [ ! -f "$DEPS/lib/libcrypto.a" ]; then
  echo "== OpenSSL $OPENSSL_TAG"
  fetch "$OPENSSL_URL" "$OPENSSL_TAG" openssl
  (cd "$SRC/openssl" \
    && ./Configure "$OPENSSL_TARGET" no-shared no-tests \
         --prefix="$DEPS" --openssldir="$DEPS/ssl" --libdir=lib \
    && make -j"$JOBS" && make install_sw)
fi

if [ ! -f "$DEPS/lib/libcbor.a" ]; then
  echo "== libcbor $LIBCBOR_TAG"
  fetch "$LIBCBOR_URL" "$LIBCBOR_TAG" libcbor
  cmake -S "$SRC/libcbor" -B "$OBJ/cbor" \
    -DCMAKE_BUILD_TYPE=Release -DBUILD_SHARED_LIBS=OFF -DWITH_EXAMPLES=OFF \
    -DCMAKE_INSTALL_PREFIX="$DEPS" -DCMAKE_INSTALL_LIBDIR=lib
  cmake --build "$OBJ/cbor" -j"$JOBS"
  cmake --install "$OBJ/cbor"
fi

if [ ! -f "$DEPS/lib/libfido2.a" ]; then
  echo "== libfido2 $LIBFIDO2_TAG"
  fetch "$LIBFIDO2_URL" "$LIBFIDO2_TAG" libfido2
  rm -rf "$OBJ/fido"
  cmake -S "$SRC/libfido2" -B "$OBJ/fido" \
    -DCMAKE_BUILD_TYPE=Release -DBUILD_SHARED_LIBS=OFF \
    -DBUILD_EXAMPLES=OFF -DBUILD_TOOLS=OFF -DBUILD_MANPAGES=OFF \
    -DCMAKE_PREFIX_PATH="$DEPS" -DCMAKE_INSTALL_PREFIX="$DEPS" \
    -DCMAKE_INSTALL_LIBDIR=lib
  cmake --build "$OBJ/fido" -j"$JOBS"
  cmake --install "$OBJ/fido"
fi

echo "== OpenSSH $OPENSSH_TAG"
fetch "$OPENSSH_URL" "$OPENSSH_TAG" openssh
cd "$SRC/openssh"
if [ -f Makefile ]; then make distclean >/dev/null 2>&1 || true; fi

./configure \
  --prefix="$OUT" \
  --with-ssl-dir="$DEPS" \
  --with-zlib="$DEPS" \
  --with-security-key-builtin \
  --disable-strip \
  CPPFLAGS="-I$DEPS/include" \
  LDFLAGS="-L$DEPS/lib" \
  LIBS="-lfido2 -lcbor -lcrypto -lz -framework IOKit -framework CoreFoundation" \
  ac_cv_func_explicit_bzero=no \
  ac_cv_func_freezero=no \
  ac_cv_func_recallocarray=no

BINS="ssh ssh-keygen ssh-add ssh-agent sftp sftp-server ssh-sk-helper"
make -j"$JOBS" $BINS > "$BUILD/openssh-build.log" 2>&1 || {
  echo "OpenSSH-Build fehlgeschlagen, siehe $BUILD/openssh-build.log" >&2
  grep -nE "error:|\*\*\*|undefined symbol|ld: " "$BUILD/openssh-build.log" | head -20 >&2
  exit 1
}

bad=0
for b in $BINS; do
  if otool -L "$b" | tail -n +2 | awk '{print $1}' \
       | grep -vE '^(/usr/lib/|/System/Library/)'; then
    echo "FEHLER: $b linkt externe Bibliotheken (siehe oben)" >&2
    bad=1
  fi
done
[ "$bad" -eq 0 ] || exit 1

mkdir -p "$OUT/bin" "$OUT/libexec" "$OUT/share/licenses"
cp ssh ssh-keygen ssh-add ssh-agent sftp "$OUT/bin/"
cp ssh-sk-helper sftp-server "$OUT/libexec/"

# Copy all third-party license files
cp "$SRC/openssh/LICENCE" "$OUT/share/licenses/OpenSSH-LICENCE"
cp "$SRC/openssl/LICENSE.txt" "$OUT/share/licenses/OpenSSL-LICENSE"
cp "$SRC/libfido2/LICENSE" "$OUT/share/licenses/libfido2-LICENSE"
cp "$SRC/libcbor/LICENSE.md" "$OUT/share/licenses/libcbor-LICENSE"
cp "$SRC/zlib/LICENSE" "$OUT/share/licenses/zlib-LICENSE"

# Ad-hoc code signing for macOS
for b in "$OUT"/bin/* "$OUT"/libexec/*; do
  [ -f "$b" ] || continue
  codesign --force --sign - "$b" >/dev/null 2>&1 || true
done

"$OUT/bin/ssh" -V
echo
echo "Fertig: $OUT"
echo "Für ein verschiebbares Bundle setzt der Go-Client bei jedem Aufruf:"
echo "  SSH_SK_HELPER=<bundle>/libexec/ssh-sk-helper"