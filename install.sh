#!/usr/bin/env bash
set -eu
if (set -o pipefail) 2>/dev/null; then
  set -o pipefail
fi

REPO="Irithell/sonik"
BASE_URL="https://github.com/${REPO}/releases/latest/download"
tmp_dir=""

detect_os() {
  local uname_s
  uname_s="$(uname -s | tr '[:upper:]' '[:lower:]')"
  case "$uname_s" in
    linux*) echo "linux" ;;
    darwin*) echo "darwin" ;;
    *)
      echo "Unsupported OS: $uname_s" >&2
      exit 1
      ;;
  esac
}

detect_arch() {
  local uname_m
  uname_m="$(uname -m)"
  case "$uname_m" in
    x86_64|amd64) echo "amd64" ;;
    aarch64|arm64) echo "arm64" ;;
    *)
      echo "Unsupported architecture: $uname_m" >&2
      exit 1
      ;;
  esac
}

resolve_install_dir() {
  if [ -n "${SONIK_INSTALL_DIR:-}" ]; then
    echo "$SONIK_INSTALL_DIR"
    return
  fi

  if [ -n "${PREFIX:-}" ] && [ -d "${PREFIX}/bin" ] && [ -w "${PREFIX}/bin" ]; then
    echo "${PREFIX}/bin"
    return
  fi

  if [ -d "/usr/local/bin" ] && [ -w "/usr/local/bin" ]; then
    echo "/usr/local/bin"
    return
  fi

  echo "${HOME}/.local/bin"
}

verify_checksum() {
  local file="$1"
  local expected_file="$2"
  local asset_name="$3"

  local expected
  expected="$(awk -v target="$asset_name" 'NF >= 2 && $NF == target { print $1; exit }' "$expected_file")"
  if [ -z "$expected" ]; then
    echo "Checksum entry not found for ${asset_name}" >&2
    exit 1
  fi

  local actual=""
  if command -v sha256sum >/dev/null 2>&1; then
    actual="$(sha256sum "$file" | awk '{print $1}')"
  elif command -v shasum >/dev/null 2>&1; then
    actual="$(shasum -a 256 "$file" | awk '{print $1}')"
  else
    echo "Warning: sha256sum/shasum not found, skipping checksum verification" >&2
    return
  fi

  if [ "$actual" != "$expected" ]; then
    echo "Checksum mismatch for ${asset_name}: expected ${expected}, got ${actual}" >&2
    exit 1
  fi
}

main() {
  local os arch asset_name install_dir
  os="$(detect_os)"
  arch="$(detect_arch)"
  asset_name="sonik-${os}-${arch}"
  install_dir="$(resolve_install_dir)"

  trap 'if [ -n "${tmp_dir:-}" ]; then rm -rf "$tmp_dir"; fi' EXIT
  tmp_dir=$(mktemp -d)

  echo "Downloading ${asset_name} from ${REPO}..."
  curl -fsSL "${BASE_URL}/${asset_name}" -o "${tmp_dir}/${asset_name}"
  curl -fsSL "${BASE_URL}/checksums.sha256" -o "${tmp_dir}/checksums.sha256"

  verify_checksum "${tmp_dir}/${asset_name}" "${tmp_dir}/checksums.sha256" "${asset_name}"

  mkdir -p "$install_dir"
  chmod +x "${tmp_dir}/${asset_name}"
  mv "${tmp_dir}/${asset_name}" "${install_dir}/sonik"

  echo "Installed sonik to ${install_dir}/sonik"
  if ! echo ":${PATH}:" | grep -q ":${install_dir}:"; then
    echo "Add ${install_dir} to your PATH:"
    echo "  export PATH=\"${install_dir}:\$PATH\""
  fi
}

main "$@"
