#!/usr/bin/env bash
# Builds Lanehaul for one system: scripts/build.sh linux|windows|darwin amd64|arm64 [version]
# Needs only Go, and works from any system. The result is dist/lanehaul-<os>-<arch>[.exe].
set -euo pipefail
cd "$(dirname "$0")/.."
os=$1 arch=$2 version=${3:-dev}
flags="-s -w -X main.version=$version"
case $os in
  # Name the standard loader: some Go builds (Nix) would bake in their own path.
  linux) [ "$arch" = arm64 ] && flags+=" -I /lib/ld-linux-aarch64.so.1" || flags+=" -I /lib64/ld-linux-x86-64.so.2" ;;
  windows) flags+=" -H windowsgui" ;;
esac
out=dist/lanehaul-$os-$arch
[ "$os" = windows ] && out+=.exe
mkdir -p dist
CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -tags "production purego" -ldflags "$flags" -o "$out" ./cmd/lanehaul
echo "$out"
