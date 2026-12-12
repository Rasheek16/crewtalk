#!/usr/bin/env bash
# Builds the release files into dist/:
#   peerchirp_<os>_<arch>.tar.gz (.zip on Windows) for six platforms,
#   install.sh and install.ps1, and checksums.txt.
# Archive names carry no version, so the installers can always fetch
# .../releases/latest/download/peerchirp_<os>_<arch>.tar.gz.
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
  folder="peerchirp_${version}_${os}_${arch}"
  exe="peerchirp"
  [ "$os" = windows ] && exe="peerchirp.exe"
  mkdir -p "build/$folder"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath \
    -ldflags "-s -w -X main.version=${version}" -o "build/$folder/$exe" ./cmd/peerchirp
  if [ "$os" = windows ]; then
    # The windowless launcher Windows starts at sign-in (see peerchirp setup).
    CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath \
      -ldflags "-s -w -H=windowsgui" -o "build/$folder/peerchirpw.exe" ./cmd/peerchirpw
  fi
  cp LICENSE README.md CHANGELOG.md build/THIRD_PARTY_NOTICES.txt "build/$folder/"
  if [ "$os" = windows ]; then
    if command -v zip >/dev/null 2>&1; then
      (cd build && zip -qr "../dist/peerchirp_${os}_${arch}.zip" "$folder")
    else
      (cd build && python3 -m zipfile -c "../dist/peerchirp_${os}_${arch}.zip" "$folder")
    fi
  else
    tar -C build -czf "dist/peerchirp_${os}_${arch}.tar.gz" "$folder"
  fi
done

cp scripts/install.sh scripts/install.ps1 dist/
(cd dist && sha256sum -- * > checksums.txt)
echo "Built dist/ for PeerChirp ${version}:"
ls -1 dist
