#!/bin/sh
set -eu

# Offline regression tests for install.sh using a stubbed curl binary and fixtures.
# Usage: scripts/test_install.sh [path/to/install.sh]

TARGET_SCRIPT="${1:-./install.sh}"
if [ ! -f "$TARGET_SCRIPT" ]; then
  printf 'test_install.sh: target script not found: %s\n' "$TARGET_SCRIPT" >&2
  exit 2
fi

TARGET_DIR="$(cd "$(dirname "$TARGET_SCRIPT")" && pwd)"
TARGET_BASE="$(basename "$TARGET_SCRIPT")"
TARGET_ABS="${TARGET_DIR}/${TARGET_BASE}"

work_dir=""
cleanup() {
  if [ -n "${work_dir:-}" ]; then
    rm -rf "$work_dir"
  fi
}
trap cleanup EXIT

work_dir="$(mktemp -d)"

detect_os() {
  uname_s="$(uname -s | tr '[:upper:]' '[:lower:]')"
  case "$uname_s" in
    linux*) printf 'linux' ;;
    darwin*) printf 'darwin' ;;
    *)
      printf 'Unsupported OS for test: %s\n' "$uname_s" >&2
      exit 1
      ;;
  esac
}

detect_arch() {
  uname_m="$(uname -m)"
  case "$uname_m" in
    x86_64|amd64) printf 'amd64' ;;
    aarch64|arm64) printf 'arm64' ;;
    *)
      printf 'Unsupported arch for test: %s\n' "$uname_m" >&2
      exit 1
      ;;
  esac
}

compute_sha256() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  else
    printf 'Neither sha256sum nor shasum found\n' >&2
    exit 1
  fi
}

OS="$(detect_os)"
ARCH="$(detect_arch)"
ASSET="sonik-${OS}-${ARCH}"

BIN_STUB="${work_dir}/bin-stub"
FIXTURES="${work_dir}/fixtures"
mkdir -p "$BIN_STUB" "$FIXTURES"

cat > "${FIXTURES}/${ASSET}" <<'EOF'
#!/bin/sh
printf '{"ok":true,"data":{"version":"v0.0.0-stub"}}\n'
EOF
chmod +x "${FIXTURES}/${ASSET}"

GOOD_HASH="$(compute_sha256 "${FIXTURES}/${ASSET}")"
BAD_HASH="0000000000000000000000000000000000000000000000000000000000000000"

printf '%s  %s\n' "$GOOD_HASH" "$ASSET" > "${FIXTURES}/checksums.good.sha256"
printf '%s  %s\n' "$BAD_HASH" "$ASSET" > "${FIXTURES}/checksums.bad.sha256"
printf '%s  %s\n' "$GOOD_HASH" "sonik-other-arch" > "${FIXTURES}/checksums.missing-asset.sha256"
printf '%s  %s\n%s  %s\n' "$GOOD_HASH" "$ASSET" "$GOOD_HASH" "$ASSET" > "${FIXTURES}/checksums.duplicate.sha256"
: > "${FIXTURES}/checksums.empty.sha256"

cat > "${BIN_STUB}/curl" <<'EOF'
#!/bin/sh
set -eu
out=""
url=""
while [ $# -gt 0 ]; do
  case "$1" in
    -o)
      out="$2"
      shift 2
      ;;
    -*)
      shift
      ;;
    *)
      url="$1"
      shift
      ;;
  esac
done
if [ -z "$out" ] || [ -z "$url" ]; then
  printf 'stub curl: missing -o or URL\n' >&2
  exit 2
fi
case "$url" in
  */checksums.sha256)
    if [ "${STUB_FAIL_CHECKSUMS:-0}" = "1" ]; then
      exit 22
    fi
    cp "$STUB_CHECKSUMS_FILE" "$out"
    ;;
  */sonik-*)
    if [ "${STUB_FAIL_BIN:-0}" = "1" ]; then
      exit 22
    fi
    cp "$STUB_BIN_FILE" "$out"
    ;;
  *)
    printf 'stub curl: unexpected URL %s\n' "$url" >&2
    exit 1
    ;;
esac
EOF
chmod +x "${BIN_STUB}/curl"

assert_dir_empty() {
  _dir="$1"
  _tag="$2"
  _leftover="$(ls -A "$_dir")"
  if [ -n "$_leftover" ]; then
    printf 'FAIL [%s]: leftover files in %s: %s\n' "$_tag" "$_dir" "$_leftover" >&2
    return 1
  fi
}

run_valid_case() {
  label="$1"
  shell_bin="$2"
  checksum_file="$3"
  case_dir="${work_dir}/${label}-${shell_bin}"
  inst_dir="${case_dir}/bin"
  priv_tmp="${case_dir}/tmp"
  mkdir -p "$inst_dir" "$priv_tmp"

  set +e
  TMPDIR="$priv_tmp" \
  SONIK_INSTALL_DIR="$inst_dir" \
  PATH="${BIN_STUB}:${PATH}" \
  STUB_BIN_FILE="${FIXTURES}/${ASSET}" \
  STUB_CHECKSUMS_FILE="$checksum_file" \
  STUB_FAIL_BIN=0 \
  STUB_FAIL_CHECKSUMS=0 \
  "$shell_bin" "$TARGET_ABS" >"${case_dir}/stdout" 2>"${case_dir}/stderr"
  rc=$?
  set -e

  if [ "$rc" -ne 0 ]; then
    printf 'FAIL [%s/%s]: expected exit 0, got %d; stderr:\n%s\n' "$label" "$shell_bin" "$rc" "$(cat "${case_dir}/stderr")" >&2
    return 1
  fi
  if [ -s "${case_dir}/stderr" ]; then
    printf 'FAIL [%s/%s]: expected empty stderr, got:\n%s\n' "$label" "$shell_bin" "$(cat "${case_dir}/stderr")" >&2
    return 1
  fi
  if [ ! -x "${inst_dir}/sonik" ]; then
    printf 'FAIL [%s/%s]: %s/sonik is missing or not executable\n' "$label" "$shell_bin" "$inst_dir" >&2
    return 1
  fi
  ver_out="$("${inst_dir}/sonik" version)"
  case "$ver_out" in
    *'v0.0.0-stub'*) ;;
    *)
      printf 'FAIL [%s/%s]: unexpected stub version output: %s\n' "$label" "$shell_bin" "$ver_out" >&2
      return 1
      ;;
  esac
  assert_dir_empty "$priv_tmp" "${label}/${shell_bin}"
  printf 'PASS [%s/%s]: exit=0 empty_stderr=true cleaned_tmpdir=true\n' "$label" "$shell_bin"
}

run_failure_case() {
  label="$1"
  shell_bin="$2"
  checksum_file="$3"
  fail_bin="$4"
  fail_checksums="$5"
  expected_err="$6"

  case_dir="${work_dir}/${label}-${shell_bin}"
  inst_dir="${case_dir}/bin"
  priv_tmp="${case_dir}/tmp"
  mkdir -p "$inst_dir" "$priv_tmp"

  set +e
  TMPDIR="$priv_tmp" \
  SONIK_INSTALL_DIR="$inst_dir" \
  PATH="${BIN_STUB}:${PATH}" \
  STUB_BIN_FILE="${FIXTURES}/${ASSET}" \
  STUB_CHECKSUMS_FILE="$checksum_file" \
  STUB_FAIL_BIN="$fail_bin" \
  STUB_FAIL_CHECKSUMS="$fail_checksums" \
  "$shell_bin" "$TARGET_ABS" >"${case_dir}/stdout" 2>"${case_dir}/stderr"
  rc=$?
  set -e

  if [ "$rc" -eq 0 ]; then
    printf 'FAIL [%s/%s]: expected non-zero exit, got 0\n' "$label" "$shell_bin" >&2
    return 1
  fi
  if [ -e "${inst_dir}/sonik" ]; then
    printf 'FAIL [%s/%s]: unexpected binary installed on failure\n' "$label" "$shell_bin" >&2
    return 1
  fi
  if [ -n "$expected_err" ] && ! grep -q "$expected_err" "${case_dir}/stderr"; then
    printf 'FAIL [%s/%s]: expected stderr containing %s, got:\n%s\n' "$label" "$shell_bin" "$expected_err" "$(cat "${case_dir}/stderr")" >&2
    return 1
  fi
  assert_dir_empty "$priv_tmp" "${label}/${shell_bin}"
  printf 'PASS [%s/%s]: exit=%d no_binary=true cleaned_tmpdir=true\n' "$label" "$shell_bin" "$rc"
}

SHELLS="sh bash"
if command -v dash >/dev/null 2>&1; then
  SHELLS="sh bash dash"
fi

for s in $SHELLS; do
  run_valid_case "valid" "$s" "${FIXTURES}/checksums.good.sha256"
  run_valid_case "duplicate-checksum-lines" "$s" "${FIXTURES}/checksums.duplicate.sha256"
  run_failure_case "bad-checksum" "$s" "${FIXTURES}/checksums.bad.sha256" 0 0 "Checksum mismatch"
  run_failure_case "missing-asset-checksum" "$s" "${FIXTURES}/checksums.missing-asset.sha256" 0 0 "Checksum entry not found"
  run_failure_case "empty-checksums" "$s" "${FIXTURES}/checksums.empty.sha256" 0 0 "Checksum entry not found"
  run_failure_case "curl-fail-binary" "$s" "${FIXTURES}/checksums.good.sha256" 1 0 ""
  run_failure_case "curl-fail-checksums" "$s" "${FIXTURES}/checksums.good.sha256" 0 1 ""
done
