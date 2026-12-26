#!/usr/bin/env bash
# Writes THIRD_PARTY.txt: the licences of everything inside the program. Run it after changing go.mod.
set -euo pipefail
cd "$(dirname "$0")/.."
{
  echo "Lanehaul contains the following software, used under these licences."
  for os in linux windows darwin; do
    CGO_ENABLED=0 GOOS=$os go list -deps -tags "production purego" -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}|{{.Dir}}{{end}}{{end}}' ./cmd/lanehaul
  done | sort -u | while IFS='|' read -r name dir; do
    [ -n "$name" ] || continue
    printf '\n\n======== %s ========\n\n' "$name"
    cat "$dir"/LICENSE*
  done
  printf '\n\n======== Go standard library ========\n\n'
  cat "$(go env GOROOT)/LICENSE" 2>/dev/null || curl -fsSL https://go.dev/LICENSE?m=text
} | tr -d '\r' > THIRD_PARTY.txt
grep '^========' THIRD_PARTY.txt
