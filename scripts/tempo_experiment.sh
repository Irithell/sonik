#!/usr/bin/env bash
set -euo pipefail

# Evaluates Chromaprint sensitivity under FFmpeg atempo scaling in [0.5, 2.0]
# without requiring jq or leaving temporary files behind.
#
# Modes:
#   1. Corpus calibration (--positives <dir> --negatives <dir> --store <path>):
#      transforms copies of --positives with atempo=<ratio> and prints one JSON line
#      per ratio: {"ratio": <r>, "calibrate": <data from sonik calibrate>}.
#   2. Single-reference probe (--ref <audio> or positional <audio>):
#      registers the single reference in a temporary store and prints a table of
#      SIMILARITY, OVERLAP, SUFFICIENT, and VARIANT across rates.

SONIK_BIN="${SONIK_BIN:-sonik}"
if ! command -v "$SONIK_BIN" >/dev/null 2>&1 && [[ -x "./bin/sonik" ]]; then
  SONIK_BIN="./bin/sonik"
fi

RATES="0.80 0.85 0.90 0.95 1.00 1.05 1.10 1.15 1.25 1.50"
PITCH_SHIFTS="0"
MIN_OVERLAP="8"
CONCURRENCY=""
STORE_FORMAT=""
RECURSIVE="false"
POS_DIR=""
NEG_DIR=""
REF_FILE=""
declare -a STORE_ARGS=()

usage() {
  cat <<'EOF'
Usage:
  Corpus calibration mode:
    scripts/tempo_experiment.sh --positives <dir> --negatives <dir> --store <path> [--store <path> ...]
      [--store-format auto|json|jsonl|sqlite] [--recursive] [--rates "0.85 0.95 1.00 1.05 1.15"]
      [--min-overlap 8] [--concurrency N] [--sonik <bin>]

  Single-reference probe mode:
    scripts/tempo_experiment.sh [--ref] <audio> [--rates "0.85 0.95 1.00 1.05 1.15"]
      [--pitch-shifts "0"] [--min-overlap 8] [--sonik <bin>]
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --positives)
      POS_DIR="${2:-}"
      shift 2
      ;;
    --negatives)
      NEG_DIR="${2:-}"
      shift 2
      ;;
    --store)
      STORE_ARGS+=(--store "${2:-}")
      shift 2
      ;;
    --store-format)
      STORE_FORMAT="${2:-}"
      shift 2
      ;;
    --recursive)
      RECURSIVE="true"
      shift
      ;;
    --ref)
      REF_FILE="${2:-}"
      shift 2
      ;;
    --rates|--ratios)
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
    --concurrency)
      CONCURRENCY="${2:-}"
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

CORPUS_MODE="false"
if [[ -n "$POS_DIR" || -n "$NEG_DIR" ]]; then
  if [[ -z "$POS_DIR" || -z "$NEG_DIR" ]]; then
    echo "error: both --positives and --negatives are required together" >&2
    usage >&2
    exit 2
  fi
  if [[ -n "$REF_FILE" ]]; then
    echo "error: cannot combine --positives/--negatives with a single <audio> probe" >&2
    usage >&2
    exit 2
  fi
  if [[ ! -d "$POS_DIR" ]]; then
    echo "error: positives directory not found: $POS_DIR" >&2
    exit 2
  fi
  if [[ ! -d "$NEG_DIR" ]]; then
    echo "error: negatives directory not found: $NEG_DIR" >&2
    exit 2
  fi
  CORPUS_MODE="true"
else
  if [[ -z "$REF_FILE" ]]; then
    echo "error: provide --positives/--negatives or a single reference <audio> file" >&2
    usage >&2
    exit 2
  fi
  if [[ ! -f "$REF_FILE" ]]; then
    echo "error: reference audio file not found: $REF_FILE" >&2
    exit 2
  fi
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

is_supported_ext() {
  local lower
  lower="$(printf '%s' "$1" | tr '[:upper:]' '[:lower:]')"
  case "$lower" in
    *.ogg|*.opus|*.mp3|*.wav|*.flac|*.m4a|*.aac|*.wma) return 0 ;;
    *) return 1 ;;
  esac
}

extract_data_json() {
  local json="$1"
  local extracted
  extracted="$(printf '%s' "$json" | sed -n 's/^{"ok":true,"data":\(.*\)}$/\1/p')"
  if [[ -z "$extracted" ]]; then
    echo "error: unexpected sonik JSON output: $json" >&2
    return 1
  fi
  printf '%s' "$extracted"
}

run_corpus_mode() {
  local -a pos_files=()
  local find_depth_args=()
  if [[ "$RECURSIVE" != "true" ]]; then
    find_depth_args=(-maxdepth 1)
  fi

  local abs_pos
  abs_pos="$(cd "$POS_DIR" && pwd)"

  while IFS= read -r -d '' file; do
    if is_supported_ext "$file"; then
      pos_files+=("$file")
    fi
  done < <(find "$abs_pos" "${find_depth_args[@]}" -type f -print0 | LC_ALL=C sort -z)

  if [[ "${#pos_files[@]}" -eq 0 ]]; then
    echo "error: no supported audio files found in positives directory: $POS_DIR" >&2
    exit 2
  fi

  local -a common_flags=()
  if [[ "${#STORE_ARGS[@]}" -gt 0 ]]; then
    common_flags+=("${STORE_ARGS[@]}")
  fi
  if [[ -n "$STORE_FORMAT" ]]; then
    common_flags+=(--store-format "$STORE_FORMAT")
  fi
  if [[ "$RECURSIVE" == "true" ]]; then
    common_flags+=(--recursive)
  fi
  if [[ -n "$CONCURRENCY" ]]; then
    common_flags+=(--concurrency "$CONCURRENCY")
  fi
  common_flags+=(--min-overlap "$MIN_OVERLAP")

  for rate in $RATES; do
    local pos_scaled="$TMP_DIR/pos_${rate}"
    mkdir -p "$pos_scaled"

    for src in "${pos_files[@]}"; do
      local rel="${src#"$abs_pos"/}"
      local dst="$pos_scaled/${rel}.wav"
      mkdir -p "$(dirname "$dst")"
      if awk -v r="$rate" 'BEGIN { exit !(r == 1.0) }'; then
        ffmpeg -y -v error -i "$src" -ar 16000 -ac 1 "$dst"
      else
        ffmpeg -y -v error -i "$src" -filter:a "atempo=${rate}" -ar 16000 -ac 1 "$dst"
      fi
    done

    local cal_resp cal_data
    cal_resp="$(SONIK_PRETTY=false "$SONIK_BIN" calibrate "${common_flags[@]}" --positives "$pos_scaled" --negatives "$NEG_DIR")"
    cal_data="$(extract_data_json "$cal_resp")"
    printf '{"ratio": %s, "calibrate": %s}\n' "$rate" "$cal_data"

    rm -rf "$pos_scaled"
  done
}

extract_top_field() {
  local json="$1"
  local key="$2"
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

run_single_probe_mode() {
  local store_path="$TMP_DIR/tempo-ref.json"

  SONIK_PRETTY=false "$SONIK_BIN" register \
    --store "$store_path" \
    --label "tempo-ref" \
    --pitch-shifts "$PITCH_SHIFTS" \
    --min-overlap "$MIN_OVERLAP" \
    "$REF_FILE" >/dev/null

  printf '%-8s %-12s %-14s %-12s %-14s\n' "RATE" "SIMILARITY" "OVERLAP" "SUFFICIENT" "VARIANT"
  printf '%-8s %-12s %-14s %-12s %-14s\n' "----" "----------" "-------" "----------" "-------"

  for rate in $RATES; do
    local probe_wav="$TMP_DIR/probe_${rate}.wav"
    if awk -v r="$rate" 'BEGIN { exit !(r == 1.0) }'; then
      ffmpeg -y -v error -i "$REF_FILE" -ar 16000 -ac 1 "$probe_wav"
    else
      ffmpeg -y -v error -i "$REF_FILE" -filter:a "atempo=${rate}" -ar 16000 -ac 1 "$probe_wav"
    fi

    local resp sim overlap variant sufficient
    resp="$(SONIK_PRETTY=false "$SONIK_BIN" analyze --store "$store_path" --min-overlap "$MIN_OVERLAP" "$probe_wav")"
    sim="$(extract_top_field "$resp" "similarity")"
    overlap="$(extract_top_field "$resp" "overlap_frames")"
    variant="$(extract_top_field "$resp" "variant")"
    sufficient="$(extract_bool_field "$resp" "has_sufficient_fingerprint")"

    printf '%-8s %-12s %-14s %-12s %-14s\n' "$rate" "$sim" "$overlap" "$sufficient" "$variant"
  done
}

if [[ "$CORPUS_MODE" == "true" ]]; then
  run_corpus_mode
else
  run_single_probe_mode
fi
