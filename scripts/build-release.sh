#!/usr/bin/env bash
# Builds the release files into dist/:
#   crewtalk_<os>_<arch>.tar.gz (.zip on Windows) for six platforms,
#   install.sh and install.ps1, and checksums.txt.
# Archive names carry no version, so the installers can always fetch
# .../releases/latest/download/crewtalk_<os>_<arch>.tar.gz.
#
# Usage: scripts/build-release.sh <version>   (for example 0.1.0 or v0.1.0)
set -euo pipefail

version="${1:?usage: scripts/build-release.sh <version>}"
version="${version#v}"
cd "$(dirname "$0")/.."

rm -rf build dist
mkdir -p build dist
bash scripts/third-party-notices.sh build/THIRD_PARTY_NOTICES.txt

for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
  os="${target%/*}"
  arch="${target#*/}"
  folder="crewtalk_${version}_${os}_${arch}"
  exe="crewtalk"
  [ "$os" = windows ] && exe="crewtalk.exe"
  mkdir -p "build/$folder"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath \
    -ldflags "-s -w -X main.version=${version}" -o "build/$folder/$exe" ./cmd/crewtalk
  if [ "$os" = windows ]; then
    # The windowless launcher Windows starts at sign-in (see crewtalk setup).
    CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath \
      -ldflags "-s -w -H=windowsgui" -o "build/$folder/crewtalkw.exe" ./cmd/crewtalkw
  fi
  cp LICENSE README.md CHANGELOG.md build/THIRD_PARTY_NOTICES.txt "build/$folder/"
  if [ "$os" = windows ]; then
    if command -v zip >/dev/null 2>&1; then
      (cd build && zip -qr "../dist/crewtalk_${os}_${arch}.zip" "$folder")
    else
      (cd build && python3 -m zipfile -c "../dist/crewtalk_${os}_${arch}.zip" "$folder")
    fi
  else
    tar -C build -czf "dist/crewtalk_${os}_${arch}.tar.gz" "$folder"
  fi
done

cp scripts/install.sh scripts/install.ps1 dist/
(cd dist && sha256sum -- * > checksums.txt)
echo "Built dist/ for Crewtalk ${version}:"
ls -1 dist
