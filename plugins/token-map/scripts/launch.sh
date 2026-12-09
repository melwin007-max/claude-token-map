#!/bin/sh
# Finds (or downloads once) the token-map program for this computer, then runs it.
# Falls back to Node.js if the program can't be downloaded and Node is installed.
#   sh launch.sh [open|start|stop|status] [--hook]
VERSION="0.2.2"
REPO="melwin007-max/claude-token-map"   # your GitHub repo: release files are downloaded from here

ROOT=$(cd "$(dirname "$0")" && pwd)
HOOK=0; FETCH=0
for a in "$@"; do
  [ "$a" = "--hook" ] && HOOK=1
  [ "$a" = "--fetch" ] && FETCH=1
done
say() { [ "$HOOK" = 1 ] || echo "$@"; }

case "$(uname -s)" in
  Darwin) os=darwin ;; Linux) os=linux ;;
  MINGW*|MSYS*|CYGWIN*|Windows_NT) os=windows ;; *) os=unknown ;;
esac
case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;; arm64|aarch64) arch=arm64 ;; *) arch=unknown ;;
esac
ext=""; [ "$os" = windows ] && ext=".exe"
NAME="token-map-$os-$arch$ext"
DIR="$HOME/.claude/token-map/bin"
BIN="$DIR/token-map-$VERSION-$os-$arch$ext"
[ -f "$ROOT/bin/$NAME" ] && BIN="$ROOT/bin/$NAME"   # a copy bundled in the plugin wins

fetch() {
  [ "$os" = unknown ] || [ "$arch" = unknown ] && return 1
  command -v curl >/dev/null 2>&1 || return 1
  [ -z "$TOKEN_MAP_DOWNLOAD_URL" ] && case "$REPO" in OWNER/*) return 1 ;; esac
  mkdir -p "$DIR" || return 1
  # after a failed try, wait an hour before trying again from the hook
  if [ "$HOOK" = 1 ] && [ -n "$(find "$DIR" -name .failed -mmin -60 2>/dev/null)" ]; then return 1; fi
  say "Downloading the token map program for $os/$arch (one time, about 6 MB)…"
  url="${TOKEN_MAP_DOWNLOAD_URL:-https://github.com/$REPO/releases/download/v$VERSION}"
  tmp="$BIN.part.$$"
  if curl -fsL --max-time 120 -o "$tmp" "$url/$NAME" 2>/dev/null && curl -fsL --max-time 30 -o "$tmp.sums" "$url/checksums.txt" 2>/dev/null; then
    want=$(grep " \*\{0,1\}$NAME\$" "$tmp.sums" | cut -d' ' -f1)
    got=$( (sha256sum "$tmp" 2>/dev/null || shasum -a 256 "$tmp" 2>/dev/null) | cut -d' ' -f1)
    if [ -n "$want" ] && [ "$want" = "$got" ]; then
      chmod +x "$tmp" && mv "$tmp" "$BIN" && rm -f "$tmp.sums" "$DIR/.failed" && return 0
    fi
  fi
  rm -f "$tmp" "$tmp.sums"; : > "$DIR/.failed"
  return 1
}

if [ "$FETCH" = 1 ]; then fetch; exit 0; fi

if [ ! -f "$BIN" ]; then
  if [ "$HOOK" = 1 ]; then
    # don't hold up the session: download in the background, use Node this time if there is one
    ( sh "$0" --fetch --hook >/dev/null 2>&1 & )
  else
    fetch
  fi
fi

if [ -f "$BIN" ]; then exec "$BIN" "$@"; fi
if command -v node >/dev/null 2>&1; then exec node "$ROOT/launch.js" "$@"; fi

say "TOKEN_MAP_NEEDS_SETUP: could not get the token map program for $os/$arch from github.com/$REPO, and Node.js is not installed."
exit 0
