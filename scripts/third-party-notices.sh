#!/usr/bin/env bash
# Writes THIRD_PARTY_NOTICES.txt: the license text of every module compiled
# into the peerchirp binary. Release archives must include it.
#
# Usage: scripts/third-party-notices.sh [output file]
set -euo pipefail

out="${1:-THIRD_PARTY_NOTICES.txt}"
cd "$(dirname "$0")/.."

{
  echo "PeerChirp includes the following third-party software."
  echo "Each component is listed with its license, as distributed by its authors."
  echo
  echo "================================================================"
  echo "Go standard library $(go env GOVERSION)"
  echo "================================================================"
  echo
  cat "$(go env GOROOT)/LICENSE"
  for target in linux/amd64 darwin/arm64 windows/amd64; do
    GOOS="${target%/*}" GOARCH="${target#*/}" go list -deps \
      -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}{{end}}{{end}}' ./cmd/peerchirp
  done | sort -u | while read -r path version; do
    dir="$(go list -m -f '{{.Dir}}' "$path")"
    echo
    echo "================================================================"
    echo "$path $version"
    echo "================================================================"
    found=0
    for f in "$dir"/LICENSE* "$dir"/LICENCE* "$dir"/COPYING* "$dir"/NOTICE*; do
      [ -f "$f" ] || continue
      found=1
      echo
      echo "--- $(basename "$f")"
      echo
      cat "$f"
    done
    if [ "$found" = 0 ]; then
      echo "ERROR: no license file found for $path" >&2
      exit 1
    fi
  done
} > "$out"

echo "wrote $out"
