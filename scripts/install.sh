#!/bin/sh
# PeerChirp installer for macOS and Linux.
#
#   curl -fsSL https://github.com/Rasheek16/peerchirp/releases/latest/download/install.sh | sh
#
# Downloads the latest PeerChirp release for this computer, checks its SHA-256
# checksum, installs the `peerchirp` binary into ~/.local/bin, and runs
# `peerchirp setup`, which installs the PeerChirp plugin into every supported agent
# it finds (Claude Code, Codex, Hermes Agent: command line, editor extensions
# and desktop apps), makes PeerChirp start at login, and starts it.
#
# Settings, all optional:
#   PEERCHIRP_VERSION=0.1.0        install this version instead of the latest
#   PEERCHIRP_INSTALL_DIR=<dir>    install the binary here (default ~/.local/bin)
#   PEERCHIRP_NO_SETUP=1           only install the binary; run `peerchirp setup` later
#   PEERCHIRP_NO_MODIFY_PATH=1     do not add the install folder to your shell profile
#   PEERCHIRP_NO_AUTOSTART=1       do not start PeerChirp at login
#   PEERCHIRP_DOWNLOAD_URL=<url>   download from this folder instead of GitHub
#
# The whole script is a function called on its last line, so nothing runs
# until it has been downloaded completely.

set -eu

repo="Rasheek16/peerchirp"

say() { printf '%s\n' "$*"; }
fail() {
  printf 'PeerChirp install failed: %s\n' "$*" >&2
  exit 1
}

fetch() {
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL "$1" -o "$2" || fail "could not download $1"
  elif command -v wget >/dev/null 2>&1; then
    wget -qO "$2" "$1" || fail "could not download $1"
  else
    fail "curl or wget is required"
  fi
}

sha256() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  elif command -v openssl >/dev/null 2>&1; then
    openssl dgst -sha256 -r "$1" | awk '{print $1}'
  else
    fail "sha256sum, shasum or openssl is required to check the download"
  fi
}

platform() {
  case "$(uname -s)" in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  *) fail "this installer is for macOS and Linux; on Windows use install.ps1" ;;
  esac
  case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  arm64 | aarch64) arch=arm64 ;;
  *) fail "PeerChirp is built for amd64 and arm64; this computer is $(uname -m)" ;;
  esac
  # A shell running under Rosetta reports x86_64 on Apple silicon.
  if [ "$os" = darwin ] && [ "$arch" = amd64 ] && [ "$(sysctl -n sysctl.proc_translated 2>/dev/null || echo 0)" = 1 ]; then
    arch=arm64
  fi
}

add_to_path() {
  dir="$1"
  case ":${PATH}:" in
  *":${dir}:"*) return 0 ;;
  esac
  if [ "${PEERCHIRP_NO_MODIFY_PATH:-}" = 1 ]; then
    say "Add ${dir} to your PATH to run \`peerchirp\` by name."
    return 0
  fi
  marker="# Added by the PeerChirp installer"
  case "$(basename "${SHELL:-sh}")" in
  zsh) profiles="${ZDOTDIR:-$HOME}/.zshrc" ;;
  bash)
    profiles="$HOME/.bashrc"
    [ "$os" = darwin ] && profiles="$profiles $HOME/.bash_profile"
    ;;
  fish) profiles="$HOME/.config/fish/conf.d/peerchirp.fish" ;;
  *) profiles="$HOME/.profile" ;;
  esac
  for profile in $profiles; do
    if [ -f "$profile" ] && grep -qF "$marker" "$profile"; then
      continue
    fi
    mkdir -p "$(dirname "$profile")"
    case "$profile" in
    *.fish) line="fish_add_path \"${dir}\"" ;;
    *) line="export PATH=\"${dir}:\$PATH\"" ;;
    esac
    printf '\n%s\n%s\n' "$marker" "$line" >>"$profile"
    say "Added ${dir} to PATH in ${profile}."
  done
  say "Open a new terminal to run \`peerchirp\` by name."
}

main() {
  platform
  if [ -n "${PEERCHIRP_DOWNLOAD_URL:-}" ]; then
    base="${PEERCHIRP_DOWNLOAD_URL%/}"
  elif [ -n "${PEERCHIRP_VERSION:-}" ]; then
    base="https://github.com/${repo}/releases/download/v${PEERCHIRP_VERSION#v}"
  else
    base="https://github.com/${repo}/releases/latest/download"
  fi
  archive="peerchirp_${os}_${arch}.tar.gz"
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' EXIT INT TERM

  say "Downloading PeerChirp for ${os}/${arch}..."
  fetch "${base}/${archive}" "${tmp}/${archive}"
  fetch "${base}/checksums.txt" "${tmp}/checksums.txt"
  expected="$(awk -v f="$archive" '$2 == f || $2 == "*" f {print $1}' "${tmp}/checksums.txt")"
  [ -n "$expected" ] || fail "checksums.txt has no entry for ${archive}"
  [ "$(sha256 "${tmp}/${archive}")" = "$expected" ] || fail "the download does not match its published SHA-256 checksum"

  tar -xzf "${tmp}/${archive}" -C "$tmp"
  bin="$(find "$tmp" -type f -name peerchirp | head -n 1)"
  [ -n "$bin" ] || fail "the archive does not contain peerchirp"

  dir="${PEERCHIRP_INSTALL_DIR:-$HOME/.local/bin}"
  mkdir -p "$dir"
  # Stop the daemon of an earlier version; setup starts the new one.
  if [ -x "${dir}/peerchirp" ]; then
    "${dir}/peerchirp" stop >/dev/null 2>&1 </dev/null || true
  fi
  # Replace by rename, so a running daemon keeps its file and the swap is atomic.
  cp "$bin" "${dir}/peerchirp.new"
  chmod 755 "${dir}/peerchirp.new"
  mv -f "${dir}/peerchirp.new" "${dir}/peerchirp"
  say "Installed $("${dir}/peerchirp" version) to ${dir}/peerchirp"
  add_to_path "$dir"

  if [ "${PEERCHIRP_NO_SETUP:-}" = 1 ]; then
    say "Run \`peerchirp setup\` to install the plugin into your agents."
    return 0
  fi
  say ""
  "${dir}/peerchirp" setup </dev/null
}

main "$@"
