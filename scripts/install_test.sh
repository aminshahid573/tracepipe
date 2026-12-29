#!/bin/sh
# Offline test suite for scripts/install.sh (no network required).

set -eu

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
REPO_ROOT=$(CDPATH= cd -- "${SCRIPT_DIR}/.." && pwd)
INSTALL_SCRIPT="${REPO_ROOT}/scripts/install.sh"
GORELEASER_FILE="${REPO_ROOT}/.goreleaser.yaml"
INSTALL_DOC="${REPO_ROOT}/docs/installation.md"

WORK_DIR=$(mktemp -d)
cleanup() {
    rm -rf "$WORK_DIR"
}
trap cleanup EXIT HUP INT TERM

fail() {
    printf 'FAIL: %s\n' "$1" >&2
    exit 1
}

assert_contains() {
    haystack="$1"
    needle="$2"
    label="$3"
    case "$haystack" in
        *"$needle"*) ;;
        *) fail "${label}: expected output to contain '${needle}', got:\n${haystack}" ;;
    esac
}

assert_file_contains() {
    file="$1"
    needle="$2"
    label="$3"
    [ -f "$file" ] || fail "${label}: missing file ${file}"
    grep -Fq "$needle" "$file" || fail "${label}: ${file} missing '${needle}'"
}

# 1. POSIX syntax check.
sh -n "$INSTALL_SCRIPT" || fail "sh -n scripts/install.sh failed"
printf 'ok: sh -n scripts/install.sh\n'

# 2. Verify .goreleaser.yaml extra_files publishes install.sh matching docs/installation.md URL.
grep -Fq 'glob: ./scripts/install.sh' "$GORELEASER_FILE" || fail ".goreleaser.yaml missing extra_files glob ./scripts/install.sh"
grep -Fq 'name_template: install.sh' "$GORELEASER_FILE" || fail ".goreleaser.yaml missing name_template: install.sh"
grep -Fq 'generate_completions_from_executable(bin/"tracepipe", "completion")' "$GORELEASER_FILE" || fail ".goreleaser.yaml missing Homebrew completion helper"
grep -Fq 'https://github.com/aminshahid573/tracepipe/releases/download/v1.4.0/install.sh' "$INSTALL_DOC" || fail "docs/installation.md missing exact v1.4.0 install.sh URL"
printf 'ok: release.extra_files and documented v1.4.0 URL match\n'

# Detect host OS/arch matching install.sh so we build the right fake archive name.
case "$(uname -s)" in
    Linux) HOST_OS="linux" ;;
    Darwin) HOST_OS="darwin" ;;
    *) fail "unsupported test host OS: $(uname -s)" ;;
esac
case "$(uname -m)" in
    x86_64|amd64) HOST_ARCH="amd64" ;;
    aarch64|arm64) HOST_ARCH="arm64" ;;
    *) fail "unsupported test host arch: $(uname -m)" ;;
esac

compute_sha() {
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$1" | awk '{print tolower($1)}'
    else
        shasum -a 256 "$1" | awk '{print tolower($1)}'
    fi
}

# Build a fake release directory with a real tarball + checksums.txt.
build_fake_release() {
    rel_dir="$1"
    ver="$2"
    marker="$3"
    mkdir -p "$rel_dir" "${rel_dir}/stage"

    cat > "${rel_dir}/stage/tracepipe" <<EOF
#!/bin/sh
set -eu
if [ "\${1:-}" = "--version" ]; then
    printf 'tracepipe v%s (%s)\n' "${ver}" "${marker}"
    exit 0
fi
if [ "\${1:-}" = "completion" ]; then
    case "\${2:-}" in
        bash) printf '# bash completion for tracepipe %s\ncomplete -o default tracepipe\n' "${marker}" ;;
        zsh)  printf '#compdef tracepipe\n# zsh completion %s\n' "${marker}" ;;
        fish) printf '# fish completion for tracepipe %s\ncomplete -c tracepipe\n' "${marker}" ;;
        *)    printf 'unsupported shell\n' >&2; exit 2 ;;
    esac
    exit 0
fi
exit 0
EOF
    chmod 0755 "${rel_dir}/stage/tracepipe"

    archive_name="tracepipe_${ver}_${HOST_OS}_${HOST_ARCH}.tar.gz"
    tar -czf "${rel_dir}/${archive_name}" -C "${rel_dir}/stage" tracepipe
    rm -rf "${rel_dir}/stage"

    archive_sha=$(compute_sha "${rel_dir}/${archive_name}")
    printf '%s  %s\n' "$archive_sha" "$archive_name" > "${rel_dir}/checksums.txt"
}

REL_DIR="${WORK_DIR}/release"
build_fake_release "$REL_DIR" "1.4.0" "v1"

# 3. Happy path with default VERSION=v1.4.0, offline file:// URL, completions + PATH hint.
HOME1="${WORK_DIR}/home1"
BIN1="${HOME1}/.local/bin"
mkdir -p "$HOME1"
OUT1=$(HOME="$HOME1" XDG_DATA_HOME="" XDG_CONFIG_HOME="" VERSION="v1.4.0" \
    RELEASE_BASE_URL="file://${REL_DIR}" \
    sh "$INSTALL_SCRIPT" 2>&1) || fail "happy path install failed: ${OUT1}"

[ -x "${BIN1}/tracepipe" ] || fail "installed binary not executable"
# Verify 0755 permissions portably using ls -l.
PERM=$(ls -ld "${BIN1}/tracepipe" | awk '{print $1}')
case "$PERM" in
    -rwxr-xr-x*) ;;
    *) fail "expected mode 0755 (-rwxr-xr-x), got ${PERM}" ;;
esac

VER_OUT=$("${BIN1}/tracepipe" --version)
assert_contains "$VER_OUT" "tracepipe v1.4.0 (v1)" "installed binary version"
assert_contains "$OUT1" "Verified SHA-256 checksum" "checksum verification message"
assert_contains "$OUT1" "bash-completion" "bash-completion note"
assert_contains "$OUT1" "is not on your PATH" "PATH hint"

assert_file_contains "${HOME1}/.local/share/bash-completion/completions/tracepipe" "bash completion for tracepipe v1" "bash completion"
assert_file_contains "${HOME1}/.local/share/zsh/site-functions/_tracepipe" "#compdef tracepipe" "zsh completion"
assert_file_contains "${HOME1}/.config/fish/completions/tracepipe.fish" "fish completion for tracepipe v1" "fish completion"
printf 'ok: happy path install (VERSION=v1.4.0), checksum, 0755, completions, PATH hint\n'

# 4. Refuse silent overwrite when binary already exists (FORCE=0).
set +e
OUT_OVERWRITE=$(HOME="$HOME1" XDG_DATA_HOME="" XDG_CONFIG_HOME="" VERSION="1.4.0" \
    RELEASE_BASE_URL="file://${REL_DIR}" \
    sh "$INSTALL_SCRIPT" 2>&1)
RC_OVERWRITE=$?
set -e
[ "$RC_OVERWRITE" -ne 0 ] || fail "expected non-zero exit when binary exists without FORCE=1"
assert_contains "$OUT_OVERWRITE" "already exists" "overwrite error message"
assert_contains "$OUT_OVERWRITE" "FORCE=1" "overwrite FORCE hint"
printf 'ok: refuses silent overwrite without FORCE=1\n'

# 5. FORCE=1 overwrites binary and completion files (also exercises VERSION=1.4.0 without leading v).
REL_DIR2="${WORK_DIR}/release2"
build_fake_release "$REL_DIR2" "1.4.0" "v2"
OUT_FORCE=$(HOME="$HOME1" XDG_DATA_HOME="" XDG_CONFIG_HOME="" VERSION="1.4.0" FORCE=1 \
    RELEASE_BASE_URL="file://${REL_DIR2}" \
    sh "$INSTALL_SCRIPT" 2>&1) || fail "FORCE=1 install failed: ${OUT_FORCE}"

VER_OUT2=$("${BIN1}/tracepipe" --version)
assert_contains "$VER_OUT2" "tracepipe v1.4.0 (v2)" "FORCE=1 updated binary"
assert_file_contains "${HOME1}/.local/share/bash-completion/completions/tracepipe" "v2" "FORCE=1 bash completion"
assert_file_contains "${HOME1}/.local/share/zsh/site-functions/_tracepipe" "v2" "FORCE=1 zsh completion"
assert_file_contains "${HOME1}/.config/fish/completions/tracepipe.fish" "v2" "FORCE=1 fish completion"
printf 'ok: FORCE=1 overwrites binary and completions (VERSION=1.4.0)\n'

# 6. Checksum mismatch fails cleanly and does not install binary.
REL_BAD="${WORK_DIR}/release_bad"
build_fake_release "$REL_BAD" "1.4.0" "bad"
printf '0000000000000000000000000000000000000000000000000000000000000000  tracepipe_1.4.0_%s_%s.tar.gz\n' "$HOST_OS" "$HOST_ARCH" > "${REL_BAD}/checksums.txt"

HOME_BAD="${WORK_DIR}/home_bad"
mkdir -p "$HOME_BAD"
set +e
OUT_BAD=$(HOME="$HOME_BAD" RELEASE_BASE_URL="file://${REL_BAD}" sh "$INSTALL_SCRIPT" 2>&1)
RC_BAD=$?
set -e
[ "$RC_BAD" -ne 0 ] || fail "expected non-zero exit on checksum mismatch"
assert_contains "$OUT_BAD" "checksum mismatch" "checksum mismatch error"
[ ! -e "${HOME_BAD}/.local/bin/tracepipe" ] || fail "binary should not be installed on checksum mismatch"
printf 'ok: checksum mismatch fails cleanly without installing\n'

# 7. Missing archive entry in checksums.txt fails cleanly.
REL_MISSING="${WORK_DIR}/release_missing"
build_fake_release "$REL_MISSING" "1.4.0" "missing"
printf '0000000000000000000000000000000000000000000000000000000000000000  some_other_file.tar.gz\n' > "${REL_MISSING}/checksums.txt"

HOME_MISSING="${WORK_DIR}/home_missing"
mkdir -p "$HOME_MISSING"
set +e
OUT_MISSING=$(HOME="$HOME_MISSING" RELEASE_BASE_URL="file://${REL_MISSING}" sh "$INSTALL_SCRIPT" 2>&1)
RC_MISSING=$?
set -e
[ "$RC_MISSING" -ne 0 ] || fail "expected non-zero exit on missing checksum entry"
assert_contains "$OUT_MISSING" "no checksum entry" "missing checksum entry error"
printf 'ok: missing checksum entry fails cleanly\n'

# 8. Windows detection prints .zip + checksums.txt message and exits 2.
WIN_BIN="${WORK_DIR}/win_bin"
mkdir -p "$WIN_BIN"
cat > "${WIN_BIN}/uname" <<'EOF'
#!/bin/sh
if [ "${1:-}" = "-s" ]; then
    printf 'MINGW64_NT-10.0\n'
else
    printf 'x86_64\n'
fi
EOF
chmod 0755 "${WIN_BIN}/uname"

set +e
OUT_WIN=$(PATH="${WIN_BIN}:${PATH}" sh "$INSTALL_SCRIPT" 2>&1)
RC_WIN=$?
set -e
[ "$RC_WIN" -eq 2 ] || fail "expected exit 2 on Windows, got ${RC_WIN}: ${OUT_WIN}"
assert_contains "$OUT_WIN" ".zip" "Windows zip hint"
assert_contains "$OUT_WIN" "checksums.txt" "Windows checksums hint"
printf 'ok: Windows detection exits 2 with zip and checksums.txt message\n'

# 9. Invalid VERSION exits 2.
set +e
OUT_INV=$(VERSION="../evil" sh "$INSTALL_SCRIPT" 2>&1)
RC_INV=$?
set -e
[ "$RC_INV" -eq 2 ] || fail "expected exit 2 on invalid VERSION, got ${RC_INV}"
assert_contains "$OUT_INV" "invalid VERSION" "invalid VERSION error"
printf 'ok: invalid VERSION rejected with exit 2\n'

# 10. shasum fallback works when sha256sum is absent (if shasum exists on host).
if command -v shasum >/dev/null 2>&1; then
    NO_SHA256_BIN="${WORK_DIR}/no_sha256_bin"
    mkdir -p "$NO_SHA256_BIN"
    for tool in sh uname curl tar gzip mktemp awk grep cp chmod mv mkdir rm dirname shasum ls; do
        tool_path=$(command -v "$tool" || true)
        if [ -n "$tool_path" ]; then
            ln -s "$tool_path" "${NO_SHA256_BIN}/${tool}"
        fi
    done
    HOME_SHASUM="${WORK_DIR}/home_shasum"
    mkdir -p "$HOME_SHASUM"
    OUT_SHASUM=$(PATH="$NO_SHA256_BIN" HOME="$HOME_SHASUM" XDG_DATA_HOME="" XDG_CONFIG_HOME="" \
        RELEASE_BASE_URL="file://${REL_DIR}" \
        /bin/sh "$INSTALL_SCRIPT" 2>&1) || fail "shasum fallback failed: ${OUT_SHASUM}"
    [ -x "${HOME_SHASUM}/.local/bin/tracepipe" ] || fail "shasum fallback did not install binary"
    printf 'ok: shasum -a 256 fallback works\n'
fi

# 11. Missing downloader (no curl or wget) fails with clear error.
NO_DL_BIN="${WORK_DIR}/no_dl_bin"
mkdir -p "$NO_DL_BIN"
for tool in sh uname tar mktemp; do
    tool_path=$(command -v "$tool" || true)
    if [ -n "$tool_path" ]; then
        ln -s "$tool_path" "${NO_DL_BIN}/${tool}"
    fi
done
set +e
OUT_NODL=$(PATH="$NO_DL_BIN" HOME="$HOME1" /bin/sh "$INSTALL_SCRIPT" 2>&1)
RC_NODL=$?
set -e
[ "$RC_NODL" -ne 0 ] || fail "expected failure when curl/wget missing"
assert_contains "$OUT_NODL" "curl or wget" "missing downloader error"
printf 'ok: missing curl/wget fails with clear error\n'

printf 'ALL INSTALL SCRIPT TESTS PASSED\n'
