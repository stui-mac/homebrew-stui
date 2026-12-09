STUI_ROOT=${STUI_ROOT:-$PWD}
if [ ! -f "$STUI_ROOT/versions.env" ] || [ ! -f "$STUI_ROOT/build-stui.sh" ]; then
  echo "versions.env oder build-stui.sh fehlt in $STUI_ROOT. Erst in den Projektordner wechseln." >&2
  return 1 2>/dev/null || exit 1
fi

ROOT=$STUI_ROOT
BUILD=$ROOT/build
SRC=$BUILD/src
OBJ=$BUILD/obj
DEPS=$BUILD/deps
OUT=$BUILD/openssh
JOBS=$(sysctl -n hw.ncpu 2>/dev/null || echo 4)

. "$ROOT/versions.env"

unset CFLAGS CPPFLAGS LDFLAGS LIBS CC CXX PKG_CONFIG_PATH

SDKROOT=$(xcrun --sdk macosx --show-sdk-path 2>/dev/null) || SDKROOT=
if [ -n "$SDKROOT" ]; then
  export SDKROOT
else
  unset SDKROOT
  echo "Warnung: SDK-Pfad per xcrun nicht ermittelbar." >&2
fi
export PKG_CONFIG_LIBDIR="$DEPS/lib/pkgconfig"

stui_info() {
  local t n u g
  echo "Projekt:            $ROOT"
  echo "BUILD:              $BUILD"
  echo "DEPS:               $DEPS"
  echo "OUT:                $OUT"
  echo "JOBS:               $JOBS"
  echo "SDKROOT:            ${SDKROOT:-<leer>}"
  echo "PKG_CONFIG_LIBDIR:  $PKG_CONFIG_LIBDIR"
  echo "xcode-select -p:    $(xcode-select -p 2>/dev/null || echo '?')"
  echo "cc:                 $(xcrun --find cc 2>/dev/null || echo '?')"
  echo "Werkzeuge:"
  for t in cc cmake pkg-config perl git xcrun otool; do
    if command -v "$t" >/dev/null 2>&1; then
      printf '  %-11s %s\n' "$t" "$(command -v "$t")"
    else
      printf '  %-11s FEHLT\n' "$t"
    fi
  done
  echo "Quellen (Git-Tags):"
  for n in OPENSSH OPENSSL LIBCBOR LIBFIDO2 ZLIB; do
    eval "u=\${${n}_URL:-}; g=\${${n}_TAG:-}"
    printf '  %-9s %-16s %s\n' "$n" "$g" "$u"
  done
}

stui_clean() {
  case "$BUILD" in
    */build) ;;
    *) echo "BUILD sieht unplausibel aus: $BUILD" >&2; return 1 ;;
  esac
  rm -rf "$DEPS" "$OBJ" "$OUT" "$BUILD/openssh-build.log"
  if [ "${1:-}" = "all" ]; then
    rm -rf "$SRC"
    echo "Alles gelöscht, auch die Git-Klone in $SRC."
  else
    local d
    for d in "$SRC"/*/; do
      [ -d "${d}.git" ] || continue
      git -C "$d" reset --hard --quiet
      git -C "$d" clean -fdxq
    done
    echo "Gelöscht: deps, obj, openssh. Git-Klone in $SRC auf sauberen Stand zurückgesetzt."
  fi
}

stui_build() {
  env -i \
    HOME="$HOME" USER="${USER:-}" LOGNAME="${LOGNAME:-}" \
    TERM="${TERM:-xterm-256color}" LANG="${LANG:-en_US.UTF-8}" \
    TMPDIR="${TMPDIR:-/tmp}" \
    PATH="${STUI_TEST_PATH:-/usr/bin:/bin:/usr/sbin:/sbin:/opt/homebrew/bin}" \
    sh "$ROOT/build-stui.sh"
}

stui_verify() {
  local b bad=0 libs lic
  if [ ! -x "$OUT/bin/ssh" ]; then
    echo "Kein Build in $OUT. Erst stui_build ausführen." >&2
    return 1
  fi
  "$OUT/bin/ssh" -V
  for b in "$OUT"/bin/* "$OUT"/libexec/*; do
    [ -f "$b" ] || continue
    libs=$(otool -L "$b" | tail -n +2 | awk '{print $1}' \
             | grep -vE '^(/usr/lib/|/System/Library/)' || true)
    if [ -n "$libs" ]; then
      echo "EXTERN: ${b#$OUT/}"
      echo "$libs" | sed 's/^/    /'
      bad=1
    else
      echo "ok:     ${b#$OUT/}"
    fi
  done
  for lic in OpenSSH-LICENCE OpenSSL-LICENSE libfido2-LICENSE libcbor-LICENSE zlib-LICENSE; do
    if [ ! -f "$OUT/share/licenses/$lic" ]; then
      echo "FEHLT:  share/licenses/$lic"
      bad=1
    else
      echo "ok:     share/licenses/$lic"
    fi
  done
  if [ "$bad" -eq 0 ]; then
    echo "Alle Binaries linken nur System-Bibliotheken und alle Lizenzen sind vorhanden."
  else
    echo "Es gibt Validierungsfehler, siehe oben." >&2
    return 1
  fi
}

stui_fido() {
  local d rc
  if [ ! -x "$OUT/bin/ssh-keygen" ]; then
    echo "Kein Build in $OUT. Erst stui_build ausführen." >&2
    return 1
  fi
  d=$(mktemp -d) || return 1
  SSH_SK_HELPER="$OUT/libexec/ssh-sk-helper" \
    "$OUT/bin/ssh-keygen" -t ed25519-sk -N "" -f "$d/testkey"
  rc=$?
  rm -rf "$d"
  if [ "$rc" -eq 0 ]; then echo "FIDO-Test ok."; else echo "FIDO-Test fehlgeschlagen ($rc)." >&2; fi
  return "$rc"
}

echo "stui-env geladen. Befehle: stui_info  stui_clean [all]  stui_build  stui_verify  stui_fido"
stui_info