#!/usr/bin/env bash
# Fails when a module compiled into the peerchirp binary is not under a
# permissive license compatible with Apache-2.0 distribution (MIT, BSD, ISC,
# Apache-2.0). It checks each module's own LICENSE file; a module's catalog of
# third-party notices (for example modernc's LICENSE-3RD-PARTY.md) is copied
# into the release notices, but it is not a license of the compiled code.
set -euo pipefail
cd "$(dirname "$0")/.."

for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
  GOOS="${target%/*}" GOARCH="${target#*/}" go list -deps \
    -f '{{with .Module}}{{if not .Main}}{{.Path}}{{end}}{{end}}' ./cmd/peerchirp
done | sort -u | {
status=0
while read -r path; do
  dir="$(go list -m -f '{{.Dir}}' "$path")"
  lic=""
  for f in "$dir"/LICENSE "$dir"/LICENSE.txt "$dir"/LICENSE.md "$dir"/COPYING; do
    [ -f "$f" ] && { lic="$f"; break; }
  done
  if [ -z "$lic" ]; then
    echo "FAIL $path: no LICENSE file"; status=1; continue
  fi
  text="$(head -c 4000 "$lic" | tr -s '[:space:]' ' ')"
  case "$text" in
    *"Permission is hereby granted, free of charge"*) kind="MIT" ;;
    *"Redistribution and use in source and binary forms"*) kind="BSD" ;;
    *"Permission to use, copy, modify, and/or distribute this software for any purpose"*) kind="ISC" ;;
    *"Apache License"*"Version 2.0"*) kind="Apache-2.0" ;;
    *) kind="" ;;
  esac
  if [ -z "$kind" ]; then
    echo "FAIL $path: license not recognized as permissive ($lic)"; status=1
  else
    echo "ok   $path: $kind"
  fi
done
exit $status
}
