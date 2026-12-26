#!/usr/bin/env bash
# Makes the installers for one system in dist/: scripts/package.sh linux|windows|darwin VERSION
# linux needs only Go; windows needs makensis; darwin must run on a Mac.
set -euo pipefail
cd "$(dirname "$0")/.."
os=$1 v=${2#v}
[[ $v =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || { echo "The version must look like 1.2.3" >&2; exit 1; }
mkdir -p dist
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

case $os in
linux)
  for arch in amd64 arm64; do
    scripts/build.sh linux $arch "$v"
    for kind in deb rpm; do
      ARCH=$arch VERSION=$v go run github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.49.2 package -f packaging/nfpm.yaml -p $kind -t "dist/downloop-$v-linux-$arch.$kind"
    done
    d=$tmp/downloop-$v
    rm -rf "$d"; mkdir "$d"
    cp "dist/downloop-linux-$arch" "$d/downloop"
    cp packaging/downloop.desktop cmd/downloop/icon.png README.md LICENSE THIRD_PARTY.txt "$d/"
    tar -C "$tmp" -czf "dist/downloop-$v-linux-$arch.tar.gz" "downloop-$v"
    rm "dist/downloop-linux-$arch"
  done
  ;;
windows)
  go run ./scripts/icons cmd/downloop/icon.png "$tmp"
  for arch in amd64 arm64; do
    # icon, version and manifest inside the .exe
    go run github.com/tc-hib/go-winres@v0.3.3 simply --arch $arch --icon "$tmp/downloop.ico" --manifest gui --out cmd/downloop/rsrc \
      --product-name "Downloop" --file-description "Downloop" \
      --product-version "$v" --file-version "$v" --original-filename downloop.exe
    scripts/build.sh windows $arch "$v"
    rm -f cmd/downloop/rsrc_windows_*.syso
    path() { command -v cygpath >/dev/null && cygpath -w "$1" || echo "$1"; }
    extra=()
    [ -n "${WEBVIEW:-}" ] && extra=("-DWEBVIEW=$(path "$WEBVIEW")")
    makensis -V2 "-DVERSION=$v" "-DEXE=$(path "$PWD/dist/downloop-windows-$arch.exe")" "-DICON=$(path "$tmp/downloop.ico")" \
      "-DOUT=$(path "$PWD/dist/downloop-$v-windows-$arch-setup.exe")" "${extra[@]}" packaging/windows.nsi
    mv "dist/downloop-windows-$arch.exe" "dist/downloop-$v-windows-$arch-portable.exe"
  done
  ;;
darwin)
  scripts/build.sh darwin amd64 "$v"
  scripts/build.sh darwin arm64 "$v"
  app=$tmp/dmg/Downloop.app
  mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
  lipo -create -output "$app/Contents/MacOS/downloop" dist/downloop-darwin-amd64 dist/downloop-darwin-arm64
  rm dist/downloop-darwin-*
  go run ./scripts/icons cmd/downloop/icon.png "$app/Contents/Resources"
  rm "$app/Contents/Resources/downloop.ico"
  cp LICENSE THIRD_PARTY.txt "$app/Contents/Resources/"
  sed "s/VERSION/${v%%-*}/" packaging/Info.plist > "$app/Contents/Info.plist"
  # MAC_SIGN_ID is a "Developer ID Application" name; "-" signs for local use only
  codesign --force --options runtime --sign "${MAC_SIGN_ID:--}" "$app"
  codesign --verify --strict "$app"
  ln -s /Applications "$tmp/dmg/Applications"
  hdiutil create -quiet -volname Downloop -srcfolder "$tmp/dmg" -format UDZO "dist/downloop-$v-macos-universal.dmg"
  ;;
*) echo "Unknown system: $os" >&2; exit 1 ;;
esac
ls -l dist
