#!/bin/sh
# Checksum-verified installer for TracePipe (Linux / macOS).
# Inspect this script before running:
#   curl -fsSL -o install.sh https://github.com/aminshahid573/tracepipe/releases/download/v1.1.0/install.sh
#   sh install.sh
#
# Environment overrides:
#   VERSION           Release version to install (default: v1.1.0)
#   REPO              GitHub repository (default: aminshahid573/tracepipe)
#   INSTALL_DIR       Binary install directory (default: $HOME/.local/bin)
#   FORCE             Set to 1 to overwrite existing binary and completion files
#   RELEASE_BASE_URL  Override base download URL (for mirrors or offline tests)

set -eu

RAW_VERSION="${VERSION:-v1.1.0}"
REPO="${REPO:-aminshahid573/tracepipe}"
FORCE="${FORCE:-0}"

TMP_DIR=""
TMP_TARGET=""

cleanup() {
    if [ -n "$TMP_TARGET" ] && [ -e "$TMP_TARGET" ]; then
        rm -f "$TMP_TARGET"
    fi
    if [ -n "$TMP_DIR" ] && [ -d "$TMP_DIR" ]; then
        rm -rf "$TMP_DIR"
    fi
}
trap cleanup EXIT HUP INT TERM

die() {
    printf 'tracepipe-install: error: %s\n' "$1" >&2
    exit 1
}

die_usage() {
    printf 'tracepipe-install: error: %s\n' "$1" >&2
    exit 2
}

# Normalize VERSION: accept "v1.1.0" or "1.1.0".
VER="${RAW_VERSION#v}"
if [ -z "$VER" ]; then
    die_usage "VERSION cannot be empty"
fi
case "$VER" in
    *[!A-Za-z0-9._+-]*)
        die_usage "invalid VERSION '$RAW_VERSION'"
        ;;
esac
TAG="v${VER}"

case "$REPO" in
    ""|*/*/*|*[!A-Za-z0-9._/-]*)
        die_usage "invalid REPO '$REPO'"
        ;;
    */*) ;;
    *)
        die_usage "invalid REPO '$REPO' (expected owner/name)"
        ;;
esac

# Detect OS and architecture.
UNAME_S=$(uname -s 2>/dev/null || printf 'unknown')
case "$UNAME_S" in
    Linux)
        OS="linux"
        ;;
    Darwin)
        OS="darwin"
        ;;
    MINGW*|MSYS*|CYGWIN*|Windows_NT)
        printf 'tracepipe-install: Windows is not supported by install.sh.\n' >&2
        printf 'Download tracepipe_%s_windows_<amd64|arm64>.zip and checksums.txt from:\n' "$VER" >&2
        printf '  https://github.com/%s/releases/tag/%s\n' "$REPO" "$TAG" >&2
        exit 2
        ;;
    *)
        die_usage "unsupported OS '$UNAME_S' (supported: Linux, Darwin)"
        ;;
esac

UNAME_M=$(uname -m 2>/dev/null || printf 'unknown')
case "$UNAME_M" in
    x86_64|amd64)
        ARCH="amd64"
        ;;
    aarch64|arm64)
        ARCH="arm64"
        ;;
    *)
        die_usage "unsupported architecture '$UNAME_M' (supported: amd64, arm64)"
        ;;
esac

if [ -n "${INSTALL_DIR:-}" ]; then
    TARGET_DIR="$INSTALL_DIR"
else
    if [ -z "${HOME:-}" ]; then
        die "HOME is not set; set INSTALL_DIR explicitly"
    fi
    TARGET_DIR="${HOME}/.local/bin"
fi

# Check required tools before downloading anything.
if command -v curl >/dev/null 2>&1; then
    DOWNLOADER="curl"
elif command -v wget >/dev/null 2>&1; then
    DOWNLOADER="wget"
else
    die "missing required download tool: install curl or wget"
fi

if ! command -v tar >/dev/null 2>&1; then
    die "missing required tool: tar"
fi

if command -v sha256sum >/dev/null 2>&1; then
    HASH_TOOL="sha256sum"
elif command -v shasum >/dev/null 2>&1; then
    HASH_TOOL="shasum"
else
    die "missing required checksum tool: install sha256sum or shasum"
fi

if ! command -v mktemp >/dev/null 2>&1; then
    die "missing required tool: mktemp"
fi

download_file() {
    dl_url="$1"
    dl_dest="$2"
    if [ "$DOWNLOADER" = "curl" ]; then
        curl -fsSL -o "$dl_dest" "$dl_url" || return 1
    else
        wget -q -O "$dl_dest" "$dl_url" || return 1
    fi
}

compute_sha256() {
    hash_file="$1"
    if [ "$HASH_TOOL" = "sha256sum" ]; then
        sha256sum "$hash_file" | awk '{print tolower($1)}'
    else
        shasum -a 256 "$hash_file" | awk '{print tolower($1)}'
    fi
}

ARCHIVE="tracepipe_${VER}_${OS}_${ARCH}.tar.gz"
BASE_URL="${RELEASE_BASE_URL:-https://github.com/${REPO}/releases/download/${TAG}}"
BASE_URL="${BASE_URL%/}"
ARCHIVE_URL="${BASE_URL}/${ARCHIVE}"
CHECKSUMS_URL="${BASE_URL}/checksums.txt"

TMP_DIR=$(mktemp -d) || die "failed to create temporary directory"
ARCHIVE_PATH="${TMP_DIR}/${ARCHIVE}"
CHECKSUMS_PATH="${TMP_DIR}/checksums.txt"

printf 'Downloading %s (%s/%s)...\n' "$ARCHIVE" "$OS" "$ARCH"
download_file "$ARCHIVE_URL" "$ARCHIVE_PATH" || die "failed to download ${ARCHIVE_URL}"
download_file "$CHECKSUMS_URL" "$CHECKSUMS_PATH" || die "failed to download ${CHECKSUMS_URL}"

EXPECTED_SHA=$(awk -v target="$ARCHIVE" '
    $2 == target || $2 == "*" target || $2 == "./" target {
        print tolower($1)
        found = 1
        exit
    }
    END {
        if (!found) exit 1
    }
' "$CHECKSUMS_PATH" 2>/dev/null) || die "no checksum entry found for ${ARCHIVE} in checksums.txt"

if ! printf '%s\n' "$EXPECTED_SHA" | grep -Eq '^[0-9a-f]{64}$'; then
    die "invalid SHA-256 entry for ${ARCHIVE} in checksums.txt"
fi

ACTUAL_SHA=$(compute_sha256 "$ARCHIVE_PATH")
if [ "$ACTUAL_SHA" != "$EXPECTED_SHA" ]; then
    die "checksum mismatch for ${ARCHIVE}: expected ${EXPECTED_SHA}, got ${ACTUAL_SHA}"
fi
printf 'Verified SHA-256 checksum for %s\n' "$ARCHIVE"

EXTRACT_DIR="${TMP_DIR}/extract"
mkdir -p "$EXTRACT_DIR"
tar -xzf "$ARCHIVE_PATH" -C "$EXTRACT_DIR" || die "failed to extract ${ARCHIVE}"

EXTRACTED_BIN="${EXTRACT_DIR}/tracepipe"
if [ ! -f "$EXTRACTED_BIN" ]; then
    die "archive ${ARCHIVE} did not contain tracepipe binary"
fi

TARGET_BIN="${TARGET_DIR}/tracepipe"
if [ -e "$TARGET_BIN" ] || [ -L "$TARGET_BIN" ]; then
    if [ "$FORCE" != "1" ]; then
        die "${TARGET_BIN} already exists (re-run with FORCE=1 to overwrite)"
    fi
fi

mkdir -p "$TARGET_DIR" || die "failed to create install directory ${TARGET_DIR}"
TMP_TARGET="${TARGET_DIR}/.tracepipe.tmp.$$"
cp "$EXTRACTED_BIN" "$TMP_TARGET" || die "failed to copy binary to ${TARGET_DIR}"
chmod 0755 "$TMP_TARGET" || die "failed to chmod ${TMP_TARGET}"
mv -f "$TMP_TARGET" "$TARGET_BIN" || die "failed to install ${TARGET_BIN}"
TMP_TARGET=""

printf 'Installed tracepipe to %s\n' "$TARGET_BIN"

resolve_zsh_comp_dir() {
    default_zsh_dir="${XDG_DATA_HOME:-${HOME}/.local/share}/zsh/site-functions"
    if [ -n "${ZSH_VERSION:-}" ] && command -v zsh >/dev/null 2>&1; then
        first_fpath=$(zsh -c 'print -r -- "${fpath[1]:-}"' 2>/dev/null || true)
        if [ -n "$first_fpath" ] && [ -d "$first_fpath" ] && [ -w "$first_fpath" ]; then
            printf '%s\n' "$first_fpath"
            return 0
        fi
    fi
    printf '%s\n' "$default_zsh_dir"
}

install_completion() {
    comp_shell="$1"
    comp_dest="$2"
    if [ -e "$comp_dest" ] || [ -L "$comp_dest" ]; then
        if [ "$FORCE" != "1" ]; then
            printf 'Skipping existing %s completion: %s (re-run with FORCE=1 to overwrite)\n' "$comp_shell" "$comp_dest"
            return 0
        fi
    fi

    comp_tmp="${TMP_DIR}/completion.${comp_shell}"
    if ! "$TARGET_BIN" completion "$comp_shell" > "$comp_tmp" 2>/dev/null || [ ! -s "$comp_tmp" ]; then
        printf 'tracepipe-install: warning: could not generate %s completion\n' "$comp_shell" >&2
        return 0
    fi

    comp_parent=$(dirname "$comp_dest")
    if ! mkdir -p "$comp_parent" 2>/dev/null; then
        printf 'tracepipe-install: warning: could not create %s\n' "$comp_parent" >&2
        return 0
    fi
    cp "$comp_tmp" "$comp_dest" || {
        printf 'tracepipe-install: warning: could not write %s\n' "$comp_dest" >&2
        return 0
    }
    chmod 0644 "$comp_dest" 2>/dev/null || true
    printf 'Installed %s completion: %s\n' "$comp_shell" "$comp_dest"
}

if [ -n "${HOME:-}" ]; then
    BASH_COMP_DEST="${XDG_DATA_HOME:-${HOME}/.local/share}/bash-completion/completions/tracepipe"
    ZSH_COMP_DIR=$(resolve_zsh_comp_dir)
    ZSH_COMP_DEST="${ZSH_COMP_DIR}/_tracepipe"
    FISH_COMP_DEST="${XDG_CONFIG_HOME:-${HOME}/.config}/fish/completions/tracepipe.fish"

    install_completion bash "$BASH_COMP_DEST"
    install_completion zsh "$ZSH_COMP_DEST"
    install_completion fish "$FISH_COMP_DEST"

    printf 'Note: Bash completion requires the bash-completion package to be installed and sourced.\n'
    if [ "$ZSH_COMP_DIR" = "${XDG_DATA_HOME:-${HOME}/.local/share}/zsh/site-functions" ]; then
        printf 'Note: For Zsh, ensure %s is in fpath before compinit.\n' "$ZSH_COMP_DIR"
    fi
fi

case ":${PATH:-}:" in
    *":${TARGET_DIR}:"*) ;;
    *)
        printf '\nNote: %s is not on your PATH. Add it to your shell profile:\n' "$TARGET_DIR"
        printf '  export PATH="%s:$PATH"\n' "$TARGET_DIR"
        ;;
esac
