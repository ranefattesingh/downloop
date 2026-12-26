#!/usr/bin/env bash
# Opens the real window on Ubuntu and Fedora with their own WebKitGTK. Usage: e2e/native/run.sh [folder for pictures]
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd); out=${1:-$(mktemp -d)}; mkdir -p "$out"; out=$(cd "$out" && pwd)
app=$(mktemp -d); trap 'rm -rf "$app"' EXIT
cp "$("$here/../../scripts/build.sh" linux amd64 | sed "s|^|$here/../../|")" "$app/lanehaul"; cp "$here/try.sh" "$app/"
one() {
  docker build -q -t "lanehaul-test-$1" - >/dev/null <<<"$2"
  timeout 90 docker run --rm -v "$app:/app:ro,z" -v "$out:/out:z" "lanehaul-test-$1" /app/try.sh "$1"
}
one ubuntu 'FROM ubuntu:24.04
RUN apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends libwebkitgtk-6.0-4 xvfb dbus imagemagick fonts-dejavu-core' & a=$!
one fedora 'FROM fedora:latest
RUN dnf install -y -q --setopt=install_weak_deps=False webkitgtk6.0 xorg-x11-server-Xvfb dbus-daemon ImageMagick dejavu-sans-fonts' & b=$!
r=0; wait $a || r=1; wait $b || r=1; exit $r
