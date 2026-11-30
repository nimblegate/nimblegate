#!/usr/bin/env bash
#
# nimblegate installer.
#
# Usage:
#   curl -fsSL https://nimblegate.com/install.sh | bash
#
# To read it first:
#   curl -fsSL https://nimblegate.com/install.sh -o install.sh
#   less install.sh
#   bash install.sh
#
# Environment variables:
#   NIMBLEGATE_VERSION      Release to install, e.g. 0.7.10 or v0.7.10.
#                           Default: the latest release.
#   NIMBLEGATE_BINARY       Install this local binary instead of downloading.
#   NIMBLEGATE_INSTALL_DIR  Where the binary goes. Default: ~/.appframes/bin
#                           (`nimblegate purge` removes ~/.appframes/).
#
# Downloads are checked against the release's checksums.txt; the script
# stops if the checksum does not match or no SHA-256 tool is available.
#
# Exit codes: 0 success, 1 install failed, 2 unsupported OS/arch.

set -euo pipefail

REPO="nimblegate/nimblegate"
NIMBLEGATE_INSTALL_DIR="${NIMBLEGATE_INSTALL_DIR:-$HOME/.appframes/bin}"
NIMBLEGATE_VERSION="${NIMBLEGATE_VERSION:-}"
NIMBLEGATE_BINARY="${NIMBLEGATE_BINARY:-}"

# Markers - must stay in sync with internal/commands/purge.go.
PATH_MARKER_BEGIN="# >>> nimblegate install PATH"
PATH_MARKER_END="# <<< nimblegate install PATH"

log() { printf '%s\n' "$*"; }
err() { printf 'ERROR: %s\n' "$*" >&2; }

detect_os() {
    case "$(uname -s)" in
        Linux)  echo "linux" ;;
        Darwin) echo "darwin" ;;
        *)      err "unsupported OS: $(uname -s)"; exit 2 ;;
    esac
}

detect_arch() {
    case "$(uname -m)" in
        x86_64|amd64)  echo "amd64" ;;
        arm64|aarch64) echo "arm64" ;;
        *)             err "unsupported architecture: $(uname -m)"; exit 2 ;;
    esac
}

download() {
    local url="$1" dest="$2"
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL "$url" -o "$dest"
    elif command -v wget >/dev/null 2>&1; then
        wget -q "$url" -O "$dest"
    else
        err "need curl or wget to download"
        exit 1
    fi
}

# latest_version prints the newest release tag without the leading "v".
latest_version() {
    local tag=""
    if command -v curl >/dev/null 2>&1; then
        tag="$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest")"
        tag="${tag##*/}"
    elif command -v wget >/dev/null 2>&1; then
        tag="$(wget -qO- "https://api.github.com/repos/$REPO/releases/latest" \
            | sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -n 1)"
    else
        err "need curl or wget to download"
        exit 1
    fi
    case "$tag" in
        v[0-9]*) echo "${tag#v}" ;;
        *) err "could not find the latest release (got '$tag'); set NIMBLEGATE_VERSION"; exit 1 ;;
    esac
}

sha256_of() {
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$1" | awk '{print $1}'
    elif command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$1" | awk '{print $1}'
    else
        err "need sha256sum or shasum to verify the download"
        exit 1
    fi
}

# fetch_release downloads, verifies and unpacks the release binary to dest.
fetch_release() {
    local dest="$1" tmp="$2"
    local os arch version archive base want got
    os="$(detect_os)"
    arch="$(detect_arch)"
    version="${NIMBLEGATE_VERSION#v}"
    if [ -z "$version" ]; then
        version="$(latest_version)"
    fi
    archive="nimblegate_${version}_${os}_${arch}.tar.gz"
    base="https://github.com/$REPO/releases/download/v$version"

    log "  version:       $version ($os/$arch)"
    download "$base/$archive" "$tmp/$archive" || { err "download failed: $base/$archive"; exit 1; }
    download "$base/checksums.txt" "$tmp/checksums.txt" || { err "download failed: $base/checksums.txt"; exit 1; }

    want="$(awk -v f="$archive" '$2 == f {print $1}' "$tmp/checksums.txt")"
    if [ -z "$want" ]; then
        err "$archive is not listed in checksums.txt"
        exit 1
    fi
    got="$(sha256_of "$tmp/$archive")"
    if [ "$got" != "$want" ]; then
        err "checksum mismatch for $archive (expected $want, got $got); not installing"
        exit 1
    fi
    log "  ✓ checksum verified"

    tar -xzf "$tmp/$archive" -C "$tmp" nimblegate
    mv "$tmp/nimblegate" "$dest"
}

detect_rc_file() {
    case "${SHELL:-/bin/bash}" in
        */zsh) echo "$HOME/.zshrc" ;;
        *)     echo "$HOME/.bashrc" ;;
    esac
}

# add_install_path_to_rc appends a fenced PATH block once; purge removes it.
add_install_path_to_rc() {
    local rc_path="$1" install_dir="$2"

    if [ -f "$rc_path" ] && grep -q "$PATH_MARKER_BEGIN" "$rc_path" 2>/dev/null; then
        log "  (PATH already set in $rc_path)"
        return 0
    fi
    if [ -f "$rc_path" ] && [ -n "$(tail -c 1 "$rc_path" 2>/dev/null)" ]; then
        printf '\n' >> "$rc_path"
    fi
    {
        printf '\n'
        printf '%s (added %s) >>>\n' "$PATH_MARKER_BEGIN" "$(date '+%Y-%m-%d')"
        # shellcheck disable=SC2016 # $PATH is written literally, expanded by the shell rc
        printf 'export PATH="%s:$PATH"\n' "$install_dir"
        printf '%s <<<\n' "$PATH_MARKER_END"
    } >> "$rc_path"
    log "  ✓ added $install_dir to PATH in $rc_path"
}

main() {
    log "nimblegate installer"
    log "  install dir:   $NIMBLEGATE_INSTALL_DIR"

    mkdir -p "$NIMBLEGATE_INSTALL_DIR"
    local dest="$NIMBLEGATE_INSTALL_DIR/nimblegate"
    TMP_DIR="$(mktemp -d)"
    trap 'rm -rf "$TMP_DIR"' EXIT

    if [ -n "$NIMBLEGATE_BINARY" ]; then
        if [ ! -f "$NIMBLEGATE_BINARY" ]; then
            err "NIMBLEGATE_BINARY=$NIMBLEGATE_BINARY does not exist"
            exit 1
        fi
        log "  source:        $NIMBLEGATE_BINARY"
        cp "$NIMBLEGATE_BINARY" "$TMP_DIR/nimblegate"
        mv "$TMP_DIR/nimblegate" "$dest"
    else
        fetch_release "$dest" "$TMP_DIR"
    fi
    chmod +x "$dest"
    if ! "$dest" version >/dev/null 2>&1; then
        err "the installed binary does not run: $dest"
        exit 1
    fi
    log "  ✓ installed:   $dest ($("$dest" version 2>/dev/null | head -n 1))"

    local rc_path
    rc_path="$(detect_rc_file)"
    add_install_path_to_rc "$rc_path" "$NIMBLEGATE_INSTALL_DIR"

    log ""
    log "Next:"
    log "  source $rc_path              # or open a new terminal"
    log "  cd <your repo> && nimblegate init   # rules + pre-commit check"
    log "  nimblegate check                    # check the repo now"
    log ""
    log "Optional: nimblegate setup   (wraps git for agents so --no-verify cannot skip the check)"
    log "Uninstall: nimblegate purge"
}

main "$@"
