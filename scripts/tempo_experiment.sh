#!/usr/bin/env bash
set -euo pipefail

# Measures Chromaprint similarity decay across atempo factors in [0.5, 2.0]
# without requiring jq or leaving artifacts behind.

SONIK_BIN="${SONIK_BIN:-sonik}"
if ! command -v "$SONIK_BIN" >/dev/null 2>&1 && [[ -x "./bin/sonik" ]]; then
  SONIK_BIN="./bin/sonik"
fi

RATES="0.80 0.85 0.90 0.95 1.00 1.05 1.10 1.15 1.25 1.50"
PITCH_SHIFTS="0"
MIN_OVERLAP="8"
REF_FILE=""

usage() {
  cat <<'EOF'
Usage: scripts/tempo_experiment.sh [--ref <audio>] [--rates "0.85 0.95 1.00 1.05 1.15"] [--pitch-shifts "0"] [--min-overlap 8] [--sonik <bin>] <audio>

Generates tempo-scaled copies via FFmpeg atempo in [0.5, 2.0] and analyzes each
against a temporary store containing the reference audio.
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --ref)
      REF_FILE="${2:-}"
      shift 2
      ;;
    --rates)
      RATES="${2:-}"
      shift 2
      ;;
    --pitch-shifts)
      PITCH_SHIFTS="${2:-}"
      shift 2
      ;;
    --min-overlap)
      MIN_OVERLAP="${2:-}"
      shift 2
      ;;
    --sonik)
      SONIK_BIN="${2:-}"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    -*)
      echo "error: unknown flag $1" >&2
      usage >&2
      exit 2
      ;;
    *)
      if [[ -z "$REF_FILE" ]]; then
        REF_FILE="$1"
        shift
      else
        echo "error: unexpected positional argument $1" >&2
        usage >&2
        exit 2
      fi
      ;;
  esac
done

if [[ -z "$REF_FILE" ]]; then
  echo "error: reference audio file is required" >&2
  usage >&2
  exit 2
fi

if [[ ! -f "$REF_FILE" ]]; then
  echo "error: reference audio file not found: $REF_FILE" >&2
  exit 2
fi

if ! command -v "$SONIK_BIN" >/dev/null 2>&1 && [[ ! -x "$SONIK_BIN" ]]; then
  echo "error: sonik binary not found: $SONIK_BIN" >&2
  exit 1
fi

if ! command -v ffmpeg >/dev/null 2>&1; then
  echo "error: ffmpeg not found in PATH" >&2
  exit 1
fi

for rate in $RATES; do
  if ! awk -v r="$rate" 'BEGIN {
    if (r !~ /^[0-9]+(\.[0-9]+)?$/) exit 1;
    val = r + 0;
    if (val < 0.5 || val > 2.0) exit 1;
  }'; then
    echo "error: invalid tempo rate '$rate' (must be a number in [0.5, 2.0])" >&2
    exit 2
  fi
done

TMP_DIR="$(mktemp -d)"
cleanup() {
  rm -rf "$TMP_DIR"
}
trap cleanup EXIT INT TERM

STORE_PATH="$TMP_DIR/tempo-ref.json"

"$SONIK_BIN" register \
  --store "$STORE_PATH" \
  --label "tempo-ref" \
  --pitch-shifts "$PITCH_SHIFTS" \
  --min-overlap "$MIN_OVERLAP" \
  "$REF_FILE" >/dev/null

extract_top_field() {
  local json="$1"
  local key="$2"
  # Isolate top_match object if present, avoiding jq dependency.
  local top_segment
  top_segment="$(printf '%s' "$json" | sed -n 's/.*"top_match":{\([^}]*\)}.*/\1/p')"
  if [[ -z "$top_segment" ]]; then
    printf 'null'
    return 0
  fi
  if [[ "$key" == "variant" ]]; then
    local val
    val="$(printf '%s' "$top_segment" | sed -n 's/.*"variant":"\([^"]*\)".*/\1/p')"
    printf '%s' "${val:-null}"
  else
    local val
    val="$(printf '%s' "$top_segment" | sed -n "s/.*\"${key}\":\([0-9.-]*\).*/\1/p")"
    printf '%s' "${val:-null}"
  fi
}

extract_bool_field() {
  local json="$1"
  local key="$2"
  local val
  val="$(printf '%s' "$json" | sed -n "s/.*\"${key}\":\(true\|false\).*/\1/p")"
  printf '%s' "${val:-false}"
}

printf '%-8s %-12s %-14s %-12s %-14s\n' "RATE" "SIMILARITY" "OVERLAP" "SUFFICIENT" "VARIANT"
printf '%-8s %-12s %-14s %-12s %-14s\n' "----" "----------" "-------" "----------" "-------"

for rate in $RATES; do
  probe_wav="$TMP_DIR/probe_${rate}.wav"
  if awk -v r="$rate" 'BEGIN { exit !(r == 1.0) }'; then
    ffmpeg -y -v error -i "$REF_FILE" -ar 16000 -ac 1 "$probe_wav"
  else
    ffmpeg -y -v error -i "$REF_FILE" -filter:a "atempo=${rate}" -ar 16000 -ac 1 "$probe_wav"
  fi

  resp="$("$SONIK_BIN" analyze --store "$STORE_PATH" --min-overlap "$MIN_OVERLAP" "$probe_wav")"
  sim="$(extract_top_field "$resp" "similarity")"
  overlap="$(extract_top_field "$resp" "overlap_frames")"
  variant="$(extract_top_field "$resp" "variant")"
  sufficient="$(extract_bool_field "$resp" "has_sufficient_fingerprint")"

  printf '%-8s %-12s %-14s %-12s %-14s\n' "$rate" "$sim" "$overlap" "$sufficient" "$variant"
done
