#!/usr/bin/env bash
# Builds Auto Emailer for Windows, Linux and macOS from any one of them. Output goes to dist/.
#
#   scripts/build.sh              build everything
#   scripts/build.sh windows      only Windows (also: linux, mac)
#   VERSION=v1.0.0 scripts/build.sh
#
# No C compiler is needed: every dependency is pure Go, so each target is a plain cross-compile.
set -euo pipefail
cd "$(dirname "$0")/.."

VERSION="${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}"
OUT=dist
want="${1:-all}"
case "$want" in all|windows) command -v zip >/dev/null || { echo "The Windows download is a .zip, so the zip program is needed: sudo apt install zip"; exit 1; } ;; esac
rm -rf "$OUT"; mkdir -p "$OUT"

build() { # os arch exe-name archive-kind
  local os=$1 arch=$2 name=$3 kind=$4 ldflags="-s -w -X main.version=$VERSION"
  [ "$os" = windows ] && ldflags="$ldflags -H=windowsgui" # no console window behind the app
  local dir="$OUT/autoemailer-$VERSION-$os-$arch"
  mkdir -p "$dir"
  echo "building $os/$arch"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "$ldflags" -o "$dir/$name" ./cmd/autoemailer
  cp LICENSE README.md "$dir/"
  if [ "$kind" = zip ]; then (cd "$OUT" && zip -qr "$(basename "$dir").zip" "$(basename "$dir")")
  else tar -C "$OUT" -czf "$dir.tar.gz" "$(basename "$dir")"; fi
  rm -rf "$dir"
}

case "$want" in all|windows) build windows amd64 autoemailer.exe zip ;; esac
case "$want" in all|linux)   build linux amd64 autoemailer tar; build linux arm64 autoemailer tar ;; esac
case "$want" in all|mac)     build darwin amd64 autoemailer tar; build darwin arm64 autoemailer tar ;; esac

(cd "$OUT" && sha256sum * > SHA256SUMS.txt)
echo; ls -lh "$OUT"
