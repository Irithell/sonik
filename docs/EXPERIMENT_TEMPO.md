<h1 align="center">Tempo Sensitivity Experiment (<code>scripts/tempo_experiment.sh</code>)</h1>

<p align="center">
  <a href="../README.md"><img src="https://img.shields.io/badge/README-1e1e2e?style=flat-square&logo=github&logoColor=cdd6f4" alt="README" /></a>
  <a href="ARCHITECTURE.md"><img src="https://img.shields.io/badge/Architecture-1e1e2e?style=flat-square&logo=readthedocs&logoColor=89b4fa" alt="Architecture" /></a>
  <a href="ERROR_CODES.md"><img src="https://img.shields.io/badge/Error_Codes-1e1e2e?style=flat-square&logo=data:image/svg%2bxml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHdpZHRoPSIyNCIgaGVpZ2h0PSIyNCIgdmlld0JveD0iMCAwIDI0IDI0IiBmaWxsPSJub25lIiBzdHJva2U9IiNmMzhiYTgiIHN0cm9rZS13aWR0aD0iMiIgc3Ryb2tlLWxpbmVjYXA9InJvdW5kIiBzdHJva2UtbGluZWpvaW49InJvdW5kIj48cGF0aCBkPSJNMjIgMTdhMiAyIDAgMCAxLTIgMkg2LjgyOGEyIDIgMCAwIDAtMS40MTQuNTg2bC0yLjIwMiAyLjIwMkEuNzEuNzEgMCAwIDEgMiAyMS4yODZWNWEyIDIgMCAwIDEgMi0yaDE2YTIgMiAwIDAgMSAyIDJ6Ii8+PHBhdGggZD0iTTEyIDE1aC4wMSIvPjxwYXRoIGQ9Ik0xMiA3djQiLz48L3N2Zz4=" alt="Error Codes" /></a>
  <a href="BENCHMARKS.md"><img src="https://img.shields.io/badge/Benchmarks-1e1e2e?style=flat-square&logo=speedtest&logoColor=a6e3a1" alt="Benchmarks" /></a>
</p>

Related: [Design: Local Matching](DESIGN_LOCAL_MATCHING.md)

---

This guide explains how to measure Chromaprint sensitivity under time-stretching (`ffmpeg -filter:a atempo=...`) before deciding whether to enable `--tempo-shifts` registration (not implemented) or local sub-window matching ([DESIGN_LOCAL_MATCHING.md](DESIGN_LOCAL_MATCHING.md)).

## Purpose

Chromaprint sub-fingerprints sample roughly one frame every `~0.1238 s`. Because global sliding-window matching compares frame `i` against frame `i + offset` at a fixed 1:1 rate, speeding up or slowing down audio causes frame drift over long clips:

- Moderate tempo changes (`0.90x`–`1.10x`) remain detectable if frames stay aligned over shorter overlaps (`>= --min-overlap`).
- Larger tempo changes (`0.80x` or `1.25x`+) drift across frames within a few seconds and drop toward the `0.68` noise floor unless addressed via additional registered tempo variants or local sub-window matching.

## Prerequisites

- `sonik` binary in `PATH` (or `./bin/sonik`, overridable via `--sonik <path>` or `SONIK_BIN`).
- `ffmpeg` in `PATH`.
- Standard POSIX/bash shell tools (`bash`, `awk`, `sed`, `find`, `mktemp`) — **no `jq` dependency**.

## Modes and Usage

Every rate is validated to be numeric inside `[0.5, 2.0]` (single-stage FFmpeg `atempo` range), and all temporary audio copies are removed via `trap` on exit.

### 1. Corpus Calibration Mode (`--positives` + `--negatives`)

Transforms copies of `--positives` at each tempo ratio with `atempo=<ratio>`, runs `sonik calibrate` against `--negatives` and the target `--store`, and prints one compact JSON line per ratio:

```json
{"ratio": <r>, "calibrate": <data object from sonik calibrate>}
```

Command:

```bash
./scripts/tempo_experiment.sh \
  --positives ./corpus/positives \
  --negatives ./corpus/negatives \
  --store ./signatures.json \
  [--store ./extra.db] [--store-format auto|json|jsonl|sqlite] \
  [--recursive] [--rates "0.85 0.95 1.00 1.05 1.15"] \
  [--min-overlap 8] [--concurrency 4] [--sonik ./bin/sonik]
```

Supported positive extensions match `sonik` directory discovery (`.ogg`, `.opus`, `.mp3`, `.wav`, `.flac`, `.m4a`, `.aac`, `.wma`, case-insensitive).

### 2. Single-Reference Probe Mode (`<audio>` / `--ref <audio>`)

When given a single reference audio file without `--positives`/`--negatives`, registers that single file in a temporary store and prints a summary table of `RATE`, `SIMILARITY`, `OVERLAP`, `SUFFICIENT`, and `VARIANT`:

```bash
./scripts/tempo_experiment.sh [--ref] ./reference.ogg [--rates "0.85 0.95 1.00 1.05 1.15"] [--pitch-shifts 0] [--min-overlap 8]
```

## Results on the Maintainer Corpus

Setup: the 5 positives are the registered references themselves, time-stretched with `atempo`; the 4 negatives are unrelated clips (one is too short to fingerprint and counts as similarity 0). The corpus is small, so treat these numbers as an indication, not a guarantee.

| Ratio | Positive min | Positive p50 | Positive max | Negative max | Suggested threshold |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 0.80 | 0.7194 | 0.8125 | 0.8372 | 0.6523 | 0.71 |
| 0.85 | 0.7493 | 0.8618 | 0.8717 | 0.6523 | 0.74 |
| 0.90 | 0.7945 | 0.8832 | 0.9079 | 0.6523 | 0.79 |
| 0.95 | 0.8755 | 0.9276 | 0.9441 | 0.6523 | 0.87 |
| 1.00 | 1.0000 | 1.0000 | 1.0000 | 0.6523 | 1.00 |
| 1.05 | 0.9014 | 0.9141 | 0.9387 | 0.6523 | 0.90 |
| 1.10 | 0.8377 | 0.8880 | 0.9013 | 0.6523 | 0.83 |
| 1.15 | 0.8004 | 0.8693 | 0.8951 | 0.6523 | 0.80 |
| 1.25 | 0.7599 | 0.8059 | 0.8239 | 0.6523 | 0.75 |

Reading: at every tested ratio all positives stay above the highest negative (0.6523). A cut of 0.85 would miss ratios below 0.90 or above 1.10; a threshold near 0.75 separates both groups at every ratio on this corpus.

### Re-run on `2026-12-02` (v0.2.4 matching, `--min-coverage 0` and `0.7`)

Same corpus and ratios. Since v0.2.4 repeated query frames are not compared, so the negative maximum dropped from 0.6523 to 0.6389. With the default `--min-coverage 0` the positives match the table above within 0.01; `0.7` drops the weakest positive by up to 0.045 but keeps every positive above the highest negative.

| Ratio | Positive min (cov 0) | Positive min (cov 0.7) | Positive p50 | Positive max | Negative max |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 0.80 | 0.7201 | 0.6853 | 0.8125 | 0.8333 | 0.6389 |
| 0.85 | 0.7493 | 0.7193 | 0.8618 | 0.8717 | 0.6389 |
| 0.90 | 0.7945 | 0.7697 | 0.8802 | 0.9007 | 0.6389 |
| 0.95 | 0.8755 | 0.8646 | 0.9276 | 0.9427 | 0.6389 |
| 1.00 | 1.0000 | 1.0000 | 1.0000 | 1.0000 | 0.6389 |
| 1.05 | 0.9014 | 0.8644 | 0.9141 | 0.9387 | 0.6389 |
| 1.10 | 0.8370 | 0.7931 | 0.8880 | 0.9013 | 0.6389 |
| 1.15 | 0.7988 | 0.7480 | 0.8693 | 0.8951 | 0.6389 |
| 1.25 | 0.7599 | 0.7203 | 0.8059 | 0.8239 | 0.6389 |

## Synthetic Script Validation

> **Note:** The numbers below were measured on synthetic `ffmpeg` frequency-sweep waveforms (`aevalsrc`) strictly to validate `scripts/tempo_experiment.sh` plumbing, JSON formatting, and FFmpeg `atempo` invocations. They are **not** real validation corpus results; run corpus calibration mode against your labeled dataset to determine operational thresholds.

Corpus mode validation (`2` synthetic positives, `2` synthetic negatives, `--rates "0.85 1.00 1.15"`):

```json
{"ratio": 0.85, "calibrate": {"positives":{"count":2,"insufficient_fingerprint":0,"min":0.8374,"p05":0.8374,"p50":0.8374,"p95":0.9613,"max":0.9613},"negatives":{"count":2,"insufficient_fingerprint":0,"min":0.6213,"p05":0.6213,"p50":0.6213,"p95":0.9455,"max":0.9455},"suggested_threshold":0.96,"at_suggested":{"true_positives":1,"false_negatives":1,"true_negatives":2,"false_positives":0}}}
{"ratio": 1.00, "calibrate": {"positives":{"count":2,"insufficient_fingerprint":0,"min":1,"p05":1,"p50":1,"p95":1,"max":1},"negatives":{"count":2,"insufficient_fingerprint":0,"min":0.6213,"p05":0.6213,"p50":0.6213,"p95":0.9455,"max":0.9455},"suggested_threshold":1,"at_suggested":{"true_positives":2,"false_negatives":0,"true_negatives":2,"false_positives":0}}}
{"ratio": 1.15, "calibrate": {"positives":{"count":2,"insufficient_fingerprint":0,"min":0.8157,"p05":0.8157,"p50":0.8157,"p95":0.9279,"max":0.9279},"negatives":{"count":2,"insufficient_fingerprint":0,"min":0.6213,"p05":0.6213,"p50":0.6213,"p95":0.9455,"max":0.9455},"suggested_threshold":0.81,"at_suggested":{"true_positives":2,"false_negatives":0,"true_negatives":1,"false_positives":1}}}
```

Single-probe mode validation on a `10 s` synthetic frequency sweep (`aevalsrc=0.5*sin(2*PI*(220+60*t)*t):d=10:s=16000`):

```text
RATE     SIMILARITY   OVERLAP        SUFFICIENT   VARIANT
----     ----------   -------        ----------   -------
0.85     0.8067       59             true         original
1.00     1            59             true         original
1.15     0.8157       49             true         original
```
