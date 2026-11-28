# Tempo Sensitivity Experiment (`scripts/tempo_experiment.sh`)

This guide explains how to measure Chromaprint similarity decay under time-stretching (`ffmpeg -filter:a atempo=...`) before deciding whether to enable tempo-shifted reference registration (`P3.3`) or local sub-window matching ([DESIGN_LOCAL_MATCHING.md](DESIGN_LOCAL_MATCHING.md)).

## Purpose

Chromaprint sub-fingerprints sample roughly one frame every `~0.1238 s`. Because global sliding-window matching compares frame `i` against frame `i + offset` at a fixed 1:1 rate, speeding up or slowing down audio causes frame drift over long clips:

- Moderate tempo changes (`0.90x`–`1.10x`) remain detectable if frames stay aligned over shorter overlaps (`>= --min-overlap`).
- Larger tempo changes (`0.80x` or `1.25x`+) drift across frames within a few seconds and drop toward the `0.68` noise floor unless addressed via additional registered tempo variants or local sub-window matching.

## Prerequisites

- `sonik` binary in `PATH` (or `./bin/sonik`, overridable via `--sonik <path>` or `SONIK_BIN`).
- `ffmpeg` in `PATH`.
- Standard POSIX shell tools (`awk`, `sed`, `mktemp`) — **no `jq` dependency**.

## Usage

```bash
./scripts/tempo_experiment.sh [options] <reference-audio>
```

Options:

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--ref <file>` | Positional `<audio>` | Reference audio file to register and probe |
| `--rates "<list>"` | `0.80 0.85 0.90 0.95 1.00 1.05 1.10 1.15 1.25 1.50` | Space-separated `atempo` factors; each value must be numeric in `[0.5, 2.0]` |
| `--pitch-shifts <csv>` | `0` | Semitone offsets registered for the reference |
| `--min-overlap <n>` | `8` | Passed to both `sonik register` and `sonik analyze` |
| `--sonik <path>` | `sonik` (fallback `./bin/sonik`) | Path to the `sonik` executable |

The script validates every rate in `[0.5, 2.0]`, registers the reference in an isolated temporary directory (`mktemp -d`), transforms copies with FFmpeg (`atempo`), runs `sonik analyze`, prints a table of `RATE`, `SIMILARITY`, `OVERLAP`, `SUFFICIENT`, and `VARIANT`, and deletes the temporary directory on exit via `trap`.

## Synthetic Verification Results

Tested locally with `ffmpeg` (`16 kHz` mono PCM WAV):

1. **Constant `440 Hz` sine wave (`sine=frequency=440:duration=8`):**
   Every frame produces identical chroma content, so similarity remains `1` (`overlap_frames = 8`) across `0.80x`–`1.25x`. Constant tones therefore test script plumbing only, not frame drift.
2. **Linear frequency sweep (`aevalsrc=0.5*sin(2*PI*(220+60*t)*t):d=10:s=16000`):**

```text
RATE     SIMILARITY   OVERLAP        SUFFICIENT   VARIANT
----     ----------   -------        ----------   -------
0.80     0.7442       59             true         original
0.90     0.8623       59             true         original
0.95     0.9137       59             true         original
1.00     1            59             true         original
1.05     0.9125       55             true         original
1.10     0.8678       52             true         original
1.25     0.7587       43             true         original
```

In this 10 s synthetic sweep, similarity stays above `0.85` for `0.90x`–`1.10x`, and drops into the weak/ambiguous `0.74`–`0.76` band at `0.80x` and `1.25x`. Run the script on your own positive corpus and compare against your `sonik calibrate` negative baseline before adopting extra variants.
