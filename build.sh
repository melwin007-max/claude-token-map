#!/bin/sh
# Builds the token-map program for every system into dist/, with checksums.
# Usage: ./build.sh 0.2.0
set -e
VERSION="${1:-dev}"
cd "$(dirname "$0")"
cp plugins/token-map/scripts/token-map.html src/token-map.html
rm -rf dist && mkdir dist
for target in darwin/amd64 darwin/arm64 linux/amd64 linux/arm64 windows/amd64 windows/arm64; do
  os=${target%/*}; arch=${target#*/}; ext=""; [ "$os" = windows ] && ext=".exe"
  echo "building $os/$arch"
  (cd src && CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o "../dist/token-map-$os-$arch$ext" .)
done
(cd dist && (sha256sum token-map-* 2>/dev/null || shasum -a 256 token-map-*) > checksums.txt)
ls -lh dist
