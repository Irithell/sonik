<h1 align="center">
  <img src="assets/logo/sonik-logo.png" alt="sonik" width="360">
</h1>

<p align="center">
  <a href="https://go.dev/"><img src="https://img.shields.io/badge/Go-1.23+-00ADD8?style=for-the-badge&logo=go&logoColor=white" alt="Go 1.23+" /></a>
  <a href="https://ffmpeg.org/"><img src="https://img.shields.io/badge/FFmpeg-PCM_16kHz-007808?style=for-the-badge&logo=ffmpeg&logoColor=white" alt="FFmpeg" /></a>
  <a href="https://acoustid.org/chromaprint"><img src="https://img.shields.io/badge/Chromaprint-fpcalc-4a90e2?style=for-the-badge&logo=musicbrainz&logoColor=white" alt="Chromaprint fpcalc" /></a>
  <a href="#usage"><img src="https://img.shields.io/badge/Interface-CLI_%7C_Worker_JSON-a6e3a1?style=for-the-badge&logo=json&logoColor=181825" alt="CLI and JSON Worker" /></a>
  <a href="#license"><img src="https://img.shields.io/badge/License-MIT-cba6f7?style=for-the-badge" alt="MIT License" /></a>
</p>

<p align="center">
  <img src="https://img.shields.io/badge/Linux-amd64%20%7C%20arm64-1e1e2e?style=flat-square&logo=linux&logoColor=FCC624" alt="Linux" />
  <img src="https://img.shields.io/badge/macOS-arm64%20%7C%20amd64-1e1e2e?style=flat-square&logo=apple&logoColor=white" alt="macOS" />
  <img src="https://img.shields.io/badge/Windows-amd64-1e1e2e?style=flat-square&logo=dotnet&logoColor=0078D6" alt="Windows" />
  <img src="https://img.shields.io/badge/Android-Termux_arm64-1e1e2e?style=flat-square&logo=android&logoColor=3DDC84" alt="Android Termux" />
  <img src="https://img.shields.io/badge/Containers-No_sudo_%7C_Zero_Ports-1e1e2e?style=flat-square&logo=docker&logoColor=2496ED" alt="No sudo containers" />
</p>

<p align="center">
  <b>Chromaprint acoustic fingerprinting and PCM signal extraction CLI and stdio worker.</b>
</p>

`sonik` compares incoming audio against user-registered references and returns ranked similarity scores and raw acoustic metrics in JSON.

---

## Table of Contents

<div align="center">

[![Overview](https://img.shields.io/badge/Overview-1e1e2e?style=for-the-badge&labelColor=89b4fa&color=181825)](#overview)
[![Concepts](https://img.shields.io/badge/Concepts-1e1e2e?style=for-the-badge&labelColor=b4befe&color=181825)](#concepts)
[![Quick Start](https://img.shields.io/badge/Quick_Start-1e1e2e?style=for-the-badge&labelColor=cba6f7&color=181825)](#quick-start)
[![Install](https://img.shields.io/badge/Install-1e1e2e?style=for-the-badge&labelColor=a6e3a1&color=181825)](#install)
[![Usage](https://img.shields.io/badge/Usage-1e1e2e?style=for-the-badge&labelColor=f9e2af&color=181825)](#usage)
[![Reading the Results](https://img.shields.io/badge/Reading_the_Results-1e1e2e?style=for-the-badge&labelColor=fab387&color=181825)](#reading-the-results)
[![Output Reference](https://img.shields.io/badge/Output_Reference-1e1e2e?style=for-the-badge&labelColor=f38ba8&color=181825)](#output-reference)
[![Documentation](https://img.shields.io/badge/Documentation-1e1e2e?style=for-the-badge&labelColor=74c7ec&color=181825)](#documentation)
[![Contributing](https://img.shields.io/badge/Contributing-1e1e2e?style=for-the-badge&labelColor=94e2d5&color=181825)](#contributing)
[![License](https://img.shields.io/badge/License-1e1e2e?style=for-the-badge&labelColor=cdd6f4&color=181825)](#license)

</div>

---

## Overview

`sonik` decodes an audio file once, extracts Chromaprint sub-fingerprints and raw acoustic measurements, and compares the fingerprints against signatures you registered beforehand. Every command prints JSON, so it can be called from scripts or kept running as a stdio worker.

Typical uses:

- Detecting a known sound (for example an alert tone or a jingle) inside incoming audio files, including pitch-shifted copies.
- Measuring loudness, clipping, and sudden volume jumps of an audio file without a separate tool.
- Screening uploaded audio before it reaches a person or a downstream service.

## Concepts

| Term | Meaning |
| :--- | :--- |
| Reference | The audio file you register with `sonik register`. |
| Signature | One stored entry: the fingerprint of one variant of one reference. Each signature has its own `id`. |
| Label | The name given with `--label`. All signatures created from one reference share the same label. |
| Variant | `original` or `pitch:<signed semitones>` (e.g., `pitch:+2`, `pitch:-2`) for a pitch-shifted copy generated at registration time. |
| Frame | One 32-bit Chromaprint sub-fingerprint. Roughly 1 frame per 0.12 s of audio after a warm-up at the start. |
| Query | The audio file passed to `sonik analyze`. |

## Quick Start

Install with a package manager (it also installs `ffmpeg` and `fpcalc`):

```bash
# macOS / Linux (Homebrew)
brew install irithell/sonik/sonik

# Windows (Scoop)
scoop bucket add sonik https://github.com/Irithell/scoop-sonik
scoop install sonik/sonik

# Android / Termux (TUR)
pkg install tur-repo
pkg install sonik
```

Or with the installer script on Linux, macOS, or Termux (needs `ffmpeg` and `fpcalc`, see [Prerequisites](#prerequisites)):

```bash
curl -fsSL https://github.com/Irithell/sonik/releases/latest/download/install.sh | bash
```

Then register a reference and analyze a file:

```bash
sonik register --label alert-sample ./reference.ogg
sonik analyze ./input.ogg
```

To compile it yourself, see [Build](#build).

`register` stores the reference in `sonik-signatures.json` in the current directory (the default `--store`). `analyze` prints JSON; read `data.top_match.similarity` and see [Reading the Results](#reading-the-results) to interpret it.

---

## Install

### Package Managers

These packages install `ffmpeg` and `fpcalc` as dependencies.

| Platform | Package Manager | Command |
| :--- | :--- | :--- |
| ![Homebrew](https://img.shields.io/badge/macOS%20%2F%20Linux-Homebrew-FBB040?style=flat-square&logo=homebrew&logoColor=white) | [`brew` tap](https://github.com/Irithell/homebrew-sonik) | `brew install irithell/sonik/sonik` |
| ![Windows](https://img.shields.io/badge/Windows-0078D6?style=flat-square&logo=dotnet&logoColor=white) | [`scoop` bucket](https://github.com/Irithell/scoop-sonik) | `scoop bucket add sonik https://github.com/Irithell/scoop-sonik` then `scoop install sonik/sonik` |
| ![Android Termux](https://img.shields.io/badge/Android_Termux-3DDC84?style=flat-square&logo=android&logoColor=181825) | [TUR](https://github.com/termux-user-repository/tur) | `pkg install tur-repo` then `pkg install sonik` |

### Prerequisites

For the installer script or a manual build:

- Go `1.23+` (manual build only)
- `ffmpeg` in `PATH` or configured via `--ffmpeg` / `SONIK_FFMPEG_PATH`
- `fpcalc` in `PATH` or configured via `--fpcalc` / `SONIK_FPCALC_PATH`

Install `ffmpeg` and `fpcalc` for your platform:

| Platform | Package Manager / Source | Command |
| :--- | :--- | :--- |
| ![Debian](https://img.shields.io/badge/Debian%20%2F%20Ubuntu-A81D33?style=flat-square&logo=debian&logoColor=white) | `apt` | `sudo apt install ffmpeg libchromaprint-tools` |
| ![Arch](https://img.shields.io/badge/Arch_Linux-1793D1?style=flat-square&logo=archlinux&logoColor=white) | `pacman` | `sudo pacman -S ffmpeg chromaprint` |
| ![Fedora](https://img.shields.io/badge/Fedora%20%2F%20RHEL-51A2DA?style=flat-square&logo=fedora&logoColor=white) | `dnf` | `sudo dnf install ffmpeg chromaprint-tools` |
| ![Alpine](https://img.shields.io/badge/Alpine_Linux-0D597F?style=flat-square&logo=alpinelinux&logoColor=white) | `apk` | `apk add --no-cache ffmpeg chromaprint` |
| ![macOS](https://img.shields.io/badge/macOS-000000?style=flat-square&logo=apple&logoColor=white) | `brew` | `brew install ffmpeg chromaprint` |
| ![Android Termux](https://img.shields.io/badge/Android_Termux-3DDC84?style=flat-square&logo=android&logoColor=181825) | `pkg` | `pkg install ffmpeg chromaprint`  |
| ![Windows](https://img.shields.io/badge/Windows-0078D6?style=flat-square&logo=dotnet&logoColor=white) | `scoop` / `winget` | `scoop install ffmpeg chromaprint` or `winget install Gyan.FFmpeg` + `fpcalc` from https://acoustid.org/chromaprint |
| ![Container](https://img.shields.io/badge/No_sudo_Container-2496ED?style=flat-square&logo=docker&logoColor=white) | Static binaries | Place static `ffmpeg` and `fpcalc` in `./bin/` and pass `--ffmpeg ./bin/ffmpeg --fpcalc ./bin/fpcalc` |

Verify both are reachable:

```bash
ffmpeg -version
fpcalc -version
```

### Quick Install

Linux, macOS, and Android / Termux (on Termux, the TUR package in [Package Managers](#package-managers) is the recommended way):

```bash
curl -fsSL https://github.com/Irithell/sonik/releases/latest/download/install.sh | bash
```

The installer detects your OS and architecture, verifies the SHA-256 checksum, renames the binary to `sonik`, and installs it into `$PREFIX/bin`, `/usr/local/bin`, or `~/.local/bin`.

### Verify a Download

Release assets carry a build provenance attestation: a signed record that the file was built by this repository's release workflow from the tagged commit. Check a downloaded asset with the [GitHub CLI](https://cli.github.com/):

```bash
gh attestation verify sonik-linux-amd64 -R Irithell/sonik
```

Releases before `v0.4.0-rc2` have no attestation; their assets can be checked against `checksums.sha256` only.

> **Self-update:** `sonik update` replaces the binary only when the latest release is newer than the installed version. It never downgrades and never replaces a local build (`version: dev`); in those cases it returns `"updated": false` with a `reason` (`up_to_date`, `newer_than_latest`, `dev_build`, or `unrecognized_latest`). `sonik update --check` only reports `version`, `latest_version`, and `update_available` (plus `reason` when false), without downloading. The release check uses the unauthenticated GitHub API (60 requests per hour per IP); when the limit is spent, the error names the time it resets, with its time zone.

> **Package manager builds:** builds shipped by Homebrew, Scoop, winget, the TUR, or the AUR refuse `sonik update` with `ERR_UPDATE_MANAGED` and name the command of that package manager (for example `brew upgrade sonik`), so the package manager stays in charge of the binary. `sonik version` and `sonik doctor` report `update_mode` (`self` or `managed`) and, for managed builds, `package_manager`.

> **Self-update DNS & TLS on Android / Termux:** On systems where `/etc/resolv.conf` does not exist or is unreadable, `sonik update` falls back to `$PREFIX/etc/resolv.conf` or, if absent, to `1.1.1.1` and `8.8.8.8`. Set `SONIK_DNS` (comma-separated `host[:port]`) to select DNS servers when the fallback resolver is active (`SONIK_DNS` has no effect when `/etc/resolv.conf` is present and readable). Go's standard `SSL_CERT_FILE` and `SSL_CERT_DIR` environment variables are honored on the first TLS attempt; if system CA roots are not found at standard Linux paths, `sonik update` falls back once to `$PREFIX/etc/tls/cert.pem` or `/system/etc/security/cacerts` (or you can run `SSL_CERT_FILE=$PREFIX/etc/tls/cert.pem sonik update`).

### Build

Native build:

```bash
go build -o bin/sonik ./cmd/sonik
```

Build with embedded release metadata (`version`, `commit`, `builtAt`):

```bash
go build -ldflags "-s -w -X main.version=v0.2.0 -X main.commit=$(git rev-parse --short HEAD) -X main.builtAt=$(date -u +%Y-%m-%dT%H:%M:%SZ)" -o bin/sonik ./cmd/sonik
```

Android / Termux on-device build:

```bash
pkg install golang ffmpeg chromaprint
go build -o bin/sonik ./cmd/sonik
```

Static cross-compilation targets (including Android / Termux ARM64 via `linux/arm64` without NDK):

```bash
CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -o bin/sonik-linux-amd64 ./cmd/sonik
CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 go build -o bin/sonik-linux-arm64 ./cmd/sonik
CGO_ENABLED=0 GOOS=darwin  GOARCH=arm64 go build -o bin/sonik-darwin-arm64 ./cmd/sonik
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o bin/sonik-windows-amd64.exe ./cmd/sonik
```

---

## Usage

### Synopsis

```text
sonik register [flags] --label <name> [--pitch-shifts -2,0,2] [--id-pattern <pattern>] <file | ->
sonik analyze  [flags] <file | ->
sonik analyze  [flags] [--recursive] <file | dir>...
sonik list     [flags]
sonik remove   [flags] (--id <id> | --label <name>)
sonik export   [flags] --out <path> [--out-format auto|json|jsonl|sqlite] [--overwrite]
sonik import   [flags] --in <path> [--in-format auto|json|jsonl|sqlite] [--on-conflict fail|skip]
sonik compare   [flags] --a <path> --b <path> [--threshold 0.85] [--min-overlap <n>] [--min-coverage <0..1>]
sonik calibrate [flags] --positives <dir> --negatives <dir> [--recursive]
sonik worker   [flags]
sonik doctor   [flags]
sonik update   [--check]
sonik completions bash|zsh|fish
sonik version
sonik --version
sonik help
```

`sonik <command> -h` lists the flags of a command. Common flags can also go before the command: `sonik --pretty --store ./signatures.json list` is the same as `sonik list --pretty --store ./signatures.json`. Flags go before positional arguments (files, directories, `-`).

### Shell Completions

`sonik completions` prints a completion script for subcommands, flag names, and file paths. Flag names are read from `sonik <command> -h` while you type, so they always match the installed version.

The Homebrew tap installs the scripts for all three shells; with other installs, add the line for your shell:

```bash
# bash (~/.bashrc)
source <(sonik completions bash)
# zsh (~/.zshrc, after compinit)
source <(sonik completions zsh)
# fish
sonik completions fish > ~/.config/fish/completions/sonik.fish
```

### Configuration

Setting `--max-seconds`, `--max-bytes`, `--timeout-ms`, or `--lock-timeout-ms` to 0 disables the corresponding limit. The JSON store uses `<store>.lock` and auto-reload so concurrent `sonik` processes can share one store file safely.

| Flag | Environment Variable | Default | Description |
| :--- | :--- | :--- | :--- |
| `--store` | `SONIK_STORE_PATH` | `sonik-signatures.json` | Store path (`[alias=]path`); repeatable on CLI or separated by `os.PathListSeparator` in env (`analyze`/`list` accept multiple stores) |
| `--store-format` | `SONIK_STORE_FORMAT` | `auto` | Store backend format: `auto` (by extension), `json`, `jsonl`, or `sqlite` (must be `auto` with multiple stores) |
| `--ffmpeg` | `SONIK_FFMPEG_PATH` | `ffmpeg` | Path to the `ffmpeg` binary used to decode audio into 16 kHz mono PCM |
| `--fpcalc` | `SONIK_FPCALC_PATH` | `fpcalc` | Path to the `fpcalc` binary used to generate Chromaprint sub-fingerprints |
| `--concurrency` | `SONIK_MAX_CONCURRENCY` | CPU count | Max simultaneous `ffmpeg`/`fpcalc` subprocesses; limits CPU and RAM under burst traffic See [Benchmarks](docs/BENCHMARKS.md) for sizing. |
| `--max-seconds` | `SONIK_MAX_ANALYZE_SECONDS` | 60 | Max seconds decoded from the start of each input to bound processing time on long files |
| `--max-bytes` | `SONIK_MAX_INPUT_BYTES` | 26214400 | Max accepted input size in bytes to reject oversized payloads before decoding |
| `--timeout-ms` | `SONIK_PROCESS_TIMEOUT_MS` | 15000 | Max runtime per media subprocess before cancellation |
| `--lock-timeout-ms` | `SONIK_LOCK_TIMEOUT_MS` | 5000 | Max wait for `<store>.lock` during writes; 0 waits indefinitely |
| `--shutdown-timeout-ms` | `SONIK_SHUTDOWN_TIMEOUT_MS` | 10000 | Worker graceful shutdown timeout in ms after `SIGINT` or `SIGTERM`; 0 waits indefinitely |
| `--min-overlap` | `SONIK_MIN_OVERLAP_FRAMES` | 8 | Minimum aligned informative Chromaprint frames (frames that differ from the previous frame) required to score a pair; higher values reduce accidental matches on short clips |
| `--min-coverage` | `SONIK_MIN_COVERAGE` | 0 | Minimum `coverage` in `[0,1]` an alignment needs to be scored (see the match `coverage` field); 0 disables. Raising it discards alignments that overlap only a small part of the shorter fingerprint, at the cost of lower scores on time-stretched copies |
| `--silence-floor` | `SONIK_SILENCE_FLOOR_DB` | -50 | RMS threshold in dB below which 250 ms windows are ignored when computing `audible_max_jump_db` and `clipped_ratio` |
| `--top-k` | `SONIK_TOP_K` | 5 | Number of highest-scoring candidates returned in `matches`; useful for inspecting runner-ups, alternative variants, or ambiguous ties |
| `--id-pattern` | `SONIK_ID_PATTERN` | `{rand}` | Template used by `register` to generate signature `id` values |
| `--dup-threshold` | `SONIK_DUP_THRESHOLD` | 0.85 | Similarity threshold in `[0,1]` for `WARN_POSSIBLE_DUPLICATE` warnings on `register`; 0 disables |
| `--pretty` | `SONIK_PRETTY` | false | Pretty-print CLI JSON output with 2-space indentation; ignored in `worker` mode |
| `--pitch-shifts` | — | 0 | Comma-separated semitone offsets generated during `register` so pitch-altered copies match without runtime transposition |

### Register a Reference

```bash
./bin/sonik register --store ./signatures.json --label alert-sample --pitch-shifts -2,0,2 ./reference.ogg
cat ./reference.ogg | ./bin/sonik register --store ./signatures.json --label alert-sample -
```

```json
{
  "ok": true,
  "data": [
    {
      "id": "c1e9beac9ec5d6d83761413c94791bc5",
      "label": "alert-sample",
      "variant": "pitch:-2",
      "created_at": "2026-11-27T18:36:04Z",
      "duration_seconds": 5.07,
      "fingerprint": [2214379038, 3158442251]
    },
    {
      "id": "a0d299d50598a3e4cbbd92d02c769631",
      "label": "alert-sample",
      "variant": "original",
      "created_at": "2026-11-27T18:36:04Z",
      "duration_seconds": 5.07,
      "fingerprint": [3548943856, 4087068657]
    },
    {
      "id": "7f3b1e0c5a9d4e268b2c0d91e4f5a6b7",
      "label": "alert-sample",
      "variant": "pitch:+2",
      "created_at": "2026-11-27T18:36:04Z",
      "duration_seconds": 5.07,
      "fingerprint": [1962738411, 2870641305]
    }
  ]
}
```

`register` creates one signature per value in `--pitch-shifts`; the value `0` produces the `original` variant. The example above therefore returns three signatures that share one label. Fingerprint arrays are shortened to two values for readability.

`register` fails with `ERR_FINGERPRINT_TOO_SHORT` when the reference yields fewer informative frames than `--min-overlap`. Silence and steady sounds repeat the same frame, so a silent reference is rejected. See [Error Codes](docs/ERROR_CODES.md).

If the newly registered audio has similarity `>= --dup-threshold` (default `0.85`, `0` disables) against an existing signature in the target store (compared only against that store), registration still succeeds with `ok: true` and adds a top-level `warnings` array containing `WARN_POSSIBLE_DUPLICATE` (`signature_id`, `label`, `variant`, `similarity`).

If the reference is a steady sound (constant noise, a hum, a sustained tone), registration still succeeds and `warnings` contains `WARN_LOW_INFORMATION_REFERENCE` with `bit_bias`. Steady sounds give fingerprints whose bits barely change, so other unrelated steady sounds can score above the noise floor against them. `bit_bias` is 0 when every fingerprint bit is on half the time and 0.5 when every bit is fixed; the warning starts at 0.30 (real recordings in the maintainer corpus have a median of 0.18). Prefer a reference with more variation over time, or require a higher similarity for that label.

#### Custom ID Patterns (`--id-pattern`)

| Placeholder | Expands to |
| :--- | :--- |
| `{rand}` | 32 random lowercase hex characters (default) |
| `{rand:N}` | `N` random lowercase hex characters (`1 <= N <= 32`) |
| `{uuid}` | Random UUID v4, lowercase with hyphens |
| `{hash}` | First 16 hex characters of the fingerprint SHA-256 |
| `{hash:N}` | First `N` hex characters of the fingerprint SHA-256 (`1 <= N <= 64`) |
| `{label}` | Slugified label (`a-z0-9` with Latin-1 accent transliteration, `-` separator) |
| `{variant}` | Signed variant token (`:`→`-`; `+`/`-` after `:`→`p`/`m`; other `+`→`_`; other outside `A-Za-z0-9._`→`-`; e.g., `pitch:+2`→`pitch-p2`, `pitch:-2`→`pitch-m2`, `pitch:+2+tempo:1.15`→`pitch-p2_tempo-1.15`) |
| `{filename}` | Base filename without extension (`stdin` for stdin, `buffer` for `audio_base64`), with characters outside `A-Za-z0-9._` replaced by `-` |
| `{year}`, `{month}`, `{day}`, `{hour}`, `{minute}`, `{second}` | UTC date/time components (`YYYY`, `MM`, `DD`, `HH`, `MM`, `SS`) |
| `{date}`, `{time}`, `{datetime}` | `YYYYMMDD`, `HHMMSS`, `YYYYMMDDTHHMMSSZ` (UTC) |
| `{unix}`, `{unix_ms}` | Unix timestamp in seconds or milliseconds |

| Pattern | Possible `id` |
| :--- | :--- |
| `{rand}` (default) | `a0d299d50598a3e4cbbd92d02c769631` |
| `{label}-{variant}` | `alert-sample-pitch-m2`, `alert-sample-pitch-p2` |
| `{date}-{label}-{variant}-{rand:6}` | `20261128-alert-sample-original-3fa9c1` |
| `{label}-{hash:8}` | `alert-sample-9c41d7e2` |
| `{filename}_{unix}` | `reference_1796000000` |

### Analyze Audio

```bash
./bin/sonik analyze --store ./signatures.json ./input.ogg
cat ./input.ogg | ./bin/sonik analyze --store ./signatures.json -
```

```json
{
  "ok": true,
  "data": {
    "fingerprint_frames": 29,
    "has_sufficient_fingerprint": true,
    "top_match": {
      "store": "./signatures.json",
      "signature_id": "a0d299d50598a3e4cbbd92d02c769631",
      "label": "alert-sample",
      "variant": "original",
      "similarity": 0.9457,
      "offset_frames": 3,
      "overlap_frames": 19
    },
    "matches": [
      {
        "store": "./signatures.json",
        "signature_id": "a0d299d50598a3e4cbbd92d02c769631",
        "label": "alert-sample",
        "variant": "original",
        "similarity": 0.9457,
        "offset_frames": 3,
        "overlap_frames": 19
      },
      {
        "store": "./signatures.json",
        "signature_id": "5d8e0b7a3c1f49a2b6e4d0c8a7f12345",
        "label": "door-knock",
        "variant": "original",
        "similarity": 0.6506,
        "offset_frames": -2,
        "overlap_frames": 21
      },
      {
        "store": "./signatures.json",
        "signature_id": "7f3b1e0c5a9d4e268b2c0d91e4f5a6b7",
        "label": "alert-sample",
        "variant": "pitch:+2",
        "similarity": 0.6102,
        "offset_frames": 5,
        "overlap_frames": 17
      },
      {
        "store": "./signatures.json",
        "signature_id": "c1e9beac9ec5d6d83761413c94791bc5",
        "label": "alert-sample",
        "variant": "pitch:-2",
        "similarity": 0.5938,
        "offset_frames": -4,
        "overlap_frames": 18
      }
    ],
    "signals": {
      "overall_peak_db": 0,
      "overall_rms_db": -4.86,
      "crest_factor": 1.75,
      "audible_max_jump_db": 13.36,
      "audible_windows": 20,
      "total_windows": 25,
      "clipped_ratio": 0.35,
      "zero_crossing_rate": 0.1523,
      "max_similarity": 0.9457,
      "distinct_label_margin": 0.2951
    },
    "metadata": {
      "analyzed_duration_seconds": 6.22,
      "size_bytes": 38193,
      "sample_rate": 16000,
      "channels": 1,
      "truncated": false
    },
    "timings_ms": {
      "decode_and_acoustics": 93.78,
      "fingerprint": 35.51,
      "match": 0.02,
      "total": 129.34
    }
  }
}
```

In this example `distinct_label_margin` is 0.2951 because the best signature of a different label (`door-knock`, 0.6506) scores 0.2951 below the top match (0.9457). Other variants of `alert-sample` do not reduce the margin.

### Analyze in Batch

With more than one target, or a directory, `analyze` loads the store once, analyzes the files with `--concurrency` workers, and writes JSON Lines: one line per file, in input order. Directories are scanned for recognized audio extensions; `--recursive` includes subdirectories. Flags go before the targets.

```bash
./bin/sonik analyze --store ./signatures.json --recursive ./inbox ./extra.ogg
```

```text
{"ok":true,"file":"inbox/a.ogg","data":{...}}
{"ok":false,"file":"inbox/broken.mp3","error":{"code":"ERR_EXTRACTION_FAILED","message":"..."}}
```

`data` is the same object a single-file `analyze` returns. A failed file gets an `error` line and the batch continues; the exit code is 1 if any file failed. `-` (stdin) cannot be mixed with other targets, and a single file keeps the single-object output.

```bash
./bin/sonik analyze --store ./signatures.json ./inbox | jq -r 'select(.ok and .data.top_match.similarity >= 0.85) | .file'
```

### List and Remove Signatures

```bash
./bin/sonik list --store ./signatures.json
./bin/sonik remove --store ./signatures.json --id c1e9beac9ec5d6d83761413c94791bc5
./bin/sonik remove --store ./signatures.json --label alert-sample
```

`list` prints every registered signature. `remove` accepts either `--id <id>` (deletes one signature and returns `{"removed_id":"..."}`) or `--label <name>` (atomically deletes every signature with that label and returns `{"removed":["..."]}`). Passing both or neither returns `ERR_INVALID_CONFIG`.

### Export and Import Stores

```bash
./bin/sonik export --store ./signatures.json --out ./backup.db [--out-format auto|json|jsonl|sqlite] [--overwrite]
./bin/sonik import --store ./signatures.db --in ./backup.jsonl [--in-format auto|json|jsonl|sqlite] [--on-conflict fail|skip]
```

Supported extensions under `--store-format auto` are `.jsonl` (`jsonl`), `.db`/`.sqlite`/`.sqlite3` (`sqlite`), and `.json` or any other extension (`json`). `export` writes atomically to `--out` (`ERR_INVALID_INPUT` if `--out` matches `--store` or already exists without `--overwrite`). `import` loads signatures from `--in` into `--store` using `--on-conflict fail` (atomic `ERR_ID_CONFLICT` rollback) or `skip` (`{"imported":N,"skipped":M}`). `export`, `import`, `register`, and `remove` require a single `--store`.

> **Note:** Do not copy a live `.db` store file with `cp` while `sonik` is running in WAL mode, because recent writes may still live in `-wal`/`-shm` sidecars; always use `sonik export` for consistent backups.
>
> **Upgrade / Rollback Note (`v0.1.1` ↔ `v0.2.0`):** Always back up existing store files before upgrading. `v0.2.0` reads v1 JSON stores seamlessly and upgrades the JSON header from `"version": 1` (with `updated_at`) to `"version": 2` on the first write. If you later run `v0.1.1` against a v2 JSON store, `v0.1.1` reads `list` without error, and on writes (`register` or `remove`) silently rewrites the file back to `"version": 1` with `updated_at`; `jsonl` and `sqlite` stores introduced in `v0.2.0` are only supported by `v0.2.0+`.

### Compare Stores

```bash
./bin/sonik compare --a ./primary.json --b ./secondary.db [--threshold 0.85] [--min-overlap 8]
```

`compare` is read-only and CLI-only (no worker op). It directionally compares each signature in `--a` against its best match in `--b` above `--threshold` (`[0.0, 1.0]`, default `0.85`), returning `compared` counts and sorted `pairs` (`a`, `b`, `similarity`, `offset_frames`, `overlap_frames`, `coverage`). Passing the same path for `--a` and `--b` skips self-pairs (`a.signature_id == b.signature_id`) to detect internal duplicates.

### Calibrate Thresholds

```bash
./bin/sonik calibrate --store ./signatures.json --positives ./samples/pos --negatives ./samples/neg [--recursive]
```

`calibrate` is read-only and CLI-only (no worker op). It analyzes recognized audio files (`.ogg`, `.opus`, `.mp3`, `.wav`, `.flac`, `.m4a`, `.aac`, `.wma`) in `--positives` and `--negatives` against one or more `--store` paths using `--concurrency` workers, reports percentile statistics (`min`, `p05`, `p50`, `p95`, `max`, and `insufficient_fingerprint`), and selects `suggested_threshold` by sweeping candidates `0.00` to `1.00` in steps of `0.01` (`similarity >= threshold` predicts positive) to maximize balanced accuracy (`(positive_recall + negative_recall) / 2`), breaking ties in favor of the highest threshold. If either set yields zero valid scores, `suggested_threshold` is `null`. Failed files are reported under `errors` without aborting the run.

### Persistent Worker Mode

```bash
./bin/sonik worker --store ./signatures.json --concurrency 4
```

```json
{"id":"req-1","op":"analyze","file_path":"./input.ogg","top_k":5}
```

The worker reads one JSON request per line from `stdin` and writes one JSON response per line to `stdout`. When `--max-bytes` is greater than 0, lines longer than `--max-bytes * 4/3 + 4096` bytes receive an `ERR_INVALID_INPUT` response and the worker keeps reading. Supported operations are `analyze`, `register`, `list`, `remove`, `version`, and `ping`. For `analyze` and `register`, `audio_base64` must use standard Base64 encoding with padding (`=` when needed); unpadded or URL-safe Base64 returns `ERR_INVALID_INPUT`. Requests are dispatched concurrently and are not guaranteed to run in arrival order, even with `--concurrency 1`. A request that depends on an earlier one (for example `analyze` after `register`) must be sent after the earlier response arrives. Send a unique `id` with every request and match responses by `id`.

On `stdin` EOF the worker stops reading, finishes all already-read requests without applying `--shutdown-timeout-ms`, flushes `stdout`, and exits 0. On the first `SIGINT` or `SIGTERM` it stops reading immediately, lets running requests finish up to `--shutdown-timeout-ms`, returns `ERR_SHUTTING_DOWN` for queued or timed-out requests, flushes `stdout`, and exits 1 if any request received `ERR_SHUTTING_DOWN` or 0 otherwise. A second `SIGINT` or `SIGTERM` cancels the remaining timeout immediately and forces hard shutdown.

See [Architecture and Protocol](docs/ARCHITECTURE.md#worker-protocol-sonik-worker) for every operation, its fields, and more examples.

### Environment Check (`doctor`)

```bash
./bin/sonik doctor --store ./signatures.json
```

`doctor` inspects external dependencies (`ffmpeg`, `fpcalc`) and every configured `--store` without creating missing store files, directories, or lock sidecars. Each entry in `data.stores[]` reports:

| Field | Meaning |
| :--- | :--- |
| `format` | Resolved backend format (`json`, `jsonl`, or `sqlite`) |
| `exists` | `true` if the store file exists on disk, `false` otherwise |
| `readable` | `true` when the existing file opens and parses cleanly (including an empty JSON file); `false` when `exists` is `false`, the path is a directory, or validation fails |
| `writable` | `true` when the store's parent directory exists and a temporary probe file can be written and removed; `false` otherwise |
| `schema_version` | Schema integer (`1` or `2` for non-empty `json`, `2` for `sqlite`); omitted when missing, empty JSON, or `jsonl` |
| `signatures` | Count of decoded signatures (`0` when missing, empty, or unreadable) |

The top level of `data` also reports `update_mode` (`self`, or `managed` for package manager builds) and `package_manager` (omitted when empty).

A missing store file (`exists: false`, `readable: false`, `signatures: 0`) does **not** return an error as long as `ffmpeg`, `fpcalc`, and its parent directory (`writable: true`) are healthy.

### Error Output

```json
{
  "ok": false,
  "error": {
    "code": "ERR_INVALID_INPUT",
    "message": "ERR_INVALID_INPUT: input audio file is empty"
  }
}
```

The `message` always starts with the error code. In CLI mode an error makes the process exit with a non-zero status. In worker mode the failing request receives a response with `ok: false` and the same `error` object, together with its `id`. See [Error Codes](docs/ERROR_CODES.md) for every code and what to check.

---

## Reading the Results

Check the fields of an `analyze` response in this order:

1. `has_sufficient_fingerprint`: if `false`, the audio was too short or too silent to compare. Treat the result as inconclusive.
2. `top_match`: if `null` while `has_sufficient_fingerprint` is `true`, the store has no signatures to compare against.
3. `top_match.similarity`:

| Similarity | Interpretation |
| :--- | :--- |
| Below 0.68 | Noise floor. Treat as no match. |
| 0.68 – 0.85 | Weak or ambiguous. The thresholds in this document do not classify this range; inspect `matches` and `overlap_frames` before deciding. |
| 0.85 or higher | Strong match. |

4. `signals.distinct_label_margin`: 0.15 or higher means the top label is clearly separated from every other label. Below 0.15 means a different label scored close to the top match; inspect `matches`. `null` means no signature of a different label scored, so the margin cannot confirm the separation: decide by `top_match.similarity` alone, and register references of other labels if you need a margin.
5. `top_match.overlap_frames`: more overlapping frames give a more reliable score. A value close to `--min-overlap` is less reliable.
6. `top_match.coverage`: the share of the shorter fingerprint (reference or query) that the alignment covers. 1 means the whole reference was found in the query, or the whole query was found in the reference. A low value means the score comes from a small overlap, often at the edge of the reference, and is less reliable.
7. `reference_coverage` in `matches`: the share of each reference that its alignment covers. When two labels score within a few hundredths of each other, their references may share the same passage. A label whose reference the query covers in full is the likelier one, unless the query is only a fragment of a longer reference, so treat such results as ambiguous.

Example: the `analyze` response above has `has_sufficient_fingerprint: true`, similarity 0.9457, and `distinct_label_margin` 0.2951, which is a strong and unambiguous match for `alert-sample`.

---

## Output Reference

### Top-Level `analyze` Fields

| Field | Type | Description |
| :--- | :--- | :--- |
| `fingerprint_frames` | `int` | Number of 32-bit Chromaprint sub-fingerprints extracted from the input (~1 frame per 0.12 s after ~2 s warm-up) |
| `has_sufficient_fingerprint` | `bool` | `true` when the fingerprint has at least `--min-overlap` informative frames (frames that differ from the previous one); `false` on short or silent audio, where fingerprint matching is skipped |
| `top_match` | `object \| null` | Highest-scoring entry from `matches`, or `null` when `has_sufficient_fingerprint` is `false` or the store is empty |
| `matches` | `array` | Up to `top_k` registered signatures sorted by descending `similarity` |
| `signals` | `object` | Acoustic measurements combined with top similarity indicators |
| `metadata` | `object` | Decoded stream properties and truncation status |
| `timings_ms` | `object` | Per-stage execution durations in milliseconds |

### Match Entry (`top_match` and `matches[]`)

| Field | Type | Description |
| :--- | :--- | :--- |
| `store` | `string` | Alias (or raw path) of the store containing the matched signature |
| `signature_id` | `string` | Unique identifier of the matched signature in the store |
| `label` | `string` | User-assigned label provided during `register` |
| `variant` | `string` | Registered variant identifier: `original` or `pitch:<signed semitones>` (e.g., `pitch:+2`, `pitch:-2`) |
| `similarity` | `float` | Bit-level Hamming similarity in [0.0, 1.0]; 0.55 – 0.68 is noise floor, >= 0.85 is a strong match |
| `offset_frames` | `int` | Frame shift that produced the best alignment; positive means the query has leading audio before the matched segment, negative means the query starts after the reference start Example: 3 means the query has about 3 frames (about 0.36 s) of audio before the part that matches the start of the reference. |
| `overlap_frames` | `int` | Number of aligned frames compared at `offset_frames`; repeated query frames (silence, steady sounds) are not compared |
| `coverage` | `float` | `overlap_frames` divided by the informative frames of the shorter fingerprint (reference or query), in [0.0, 1.0]; 1 means the whole shorter side was aligned |
| `reference_coverage` | `float` | `overlap_frames` divided by the informative frames of the reference, in [0.0, 1.0]; 1 means the whole reference was aligned |

### `signals` Fields

| Field | Typical Range | Description |
| :--- | :--- | :--- |
| `overall_peak_db` | -90 to 0 dB | Maximum sample amplitude in dBFS across the decoded PCM stream; `null` on empty PCM |
| `overall_rms_db` | -25 to -10 dB (normal); >= -6 dB (loud) | Global root-mean-square loudness in dBFS; higher values indicate loud or heavily compressed audio |
| `crest_factor` | 1.3 – 3.5 (heavily limited or clipped); >= 4.0 (natural dynamics) | Peak-to-RMS amplitude ratio; low values indicate heavy limiting or clipping, higher values indicate natural dynamics |
| `audible_max_jump_db` | 0 to 40+ dB | Largest positive RMS jump between consecutive 250 ms windows above `--silence-floor` |
| `audible_windows` | `int` | Count of 250 ms windows with RMS >= `--silence-floor` |
| `total_windows` | `int` | Total 250 ms windows in the decoded PCM stream |
| `clipped_ratio` | 0.00 – 1.00 | Fraction of `audible_windows` with RMS >= -3 dBFS |
| `zero_crossing_rate` | 0.00 – 1.00 | Rate of waveform sign changes per sample; low on bass/tonal sounds, high on sibilance, screams, or white noise |
| `max_similarity` | 0.00 – 1.00 | `top_match.similarity`, or 0 when no match was evaluated |
| `distinct_label_margin` | 0.00 – 1.00, or `null` | Difference between `top_match.similarity` and the best score from a different `label`; >= 0.15 indicates unambiguous separation. `null` when no signature of a different label scored |

### `metadata` Fields

| Field | Type | Description |
| :--- | :--- | :--- |
| `analyzed_duration_seconds` | `float` | Duration in seconds of the PCM buffer actually decoded and analyzed |
| `size_bytes` | `int` | Input file or buffer size in bytes |
| `sample_rate` | `int` | Normalized decode sample rate in Hz (16000) |
| `channels` | `int` | Normalized channel count (1) |
| `truncated` | `bool` | `true` when input duration exceeded `--max-seconds` and decoding was capped |

### `timings_ms` Fields

| Field | Type | Description |
| :--- | :--- | :--- |
| `decode_and_acoustics` | `float` | Time spent running `ffmpeg` PCM decode and acoustic signal computation |
| `fingerprint` | `float` | Time spent running `fpcalc` over the PCM buffer |
| `match` | `float` | Time spent scoring and ranking `matches` against the in-memory store |
| `total` | `float` | Total wall-clock time for the request, including semaphore wait time under `--concurrency` |

### `register` Entry Fields

| Field | Type | Description |
| :--- | :--- | :--- |
| `id` | `string` | Generated hex identifier used by `remove` |
| `label` | `string` | Label assigned via `--label` |
| `variant` | `string` | `original` or `pitch:<signed semitones>` (e.g., `pitch:+2`, `pitch:-2`) |
| `created_at` | `string` | UTC RFC 3339 registration timestamp |
| `duration_seconds` | `float` | Analyzed duration of the reference audio |
| `fingerprint` | `uint32[]` | Stored Chromaprint sub-fingerprints |

---

## Documentation

| Document | Scope |
| :--- | :--- |
| [![Architecture and Protocol](https://img.shields.io/badge/Architecture_and_Protocol-1e1e2e?style=flat-square&logo=readthedocs&logoColor=89b4fa)](docs/ARCHITECTURE.md) | Package layout, processing pipeline, algorithm details, worker protocol |
| [![Error Codes](https://img.shields.io/badge/Error_Codes-1e1e2e?style=flat-square&logo=data:image/svg%2bxml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHdpZHRoPSIyNCIgaGVpZ2h0PSIyNCIgdmlld0JveD0iMCAwIDI0IDI0IiBmaWxsPSJub25lIiBzdHJva2U9IiNmMzhiYTgiIHN0cm9rZS13aWR0aD0iMiIgc3Ryb2tlLWxpbmVjYXA9InJvdW5kIiBzdHJva2UtbGluZWpvaW49InJvdW5kIj48cGF0aCBkPSJNMjIgMTdhMiAyIDAgMCAxLTIgMkg2LjgyOGEyIDIgMCAwIDAtMS40MTQuNTg2bC0yLjIwMiAyLjIwMkEuNzEuNzEgMCAwIDEgMiAyMS4yODZWNWEyIDIgMCAwIDEgMi0yaDE2YTIgMiAwIDAgMSAyIDJ6Ii8+PHBhdGggZD0iTTEyIDE1aC4wMSIvPjxwYXRoIGQ9Ik0xMiA3djQiLz48L3N2Zz4=)](docs/ERROR_CODES.md) | Every error code, its cause, and what to check |
| [![Benchmarks](https://img.shields.io/badge/Benchmarks-1e1e2e?style=flat-square&logo=speedtest&logoColor=a6e3a1)](docs/BENCHMARKS.md) | Throughput, latency, and memory measurements |
| [![Design: Local Matching](https://img.shields.io/badge/Design:_Local_Matching-1e1e2e?style=flat-square&logo=readthedocs&logoColor=cba6f7)](docs/DESIGN_LOCAL_MATCHING.md) | Design note: tempo variants versus local sub-window matching |
| [![Tempo Experiment](https://img.shields.io/badge/Tempo_Experiment-1e1e2e?style=flat-square&logo=readthedocs&logoColor=f9e2af)](docs/EXPERIMENT_TEMPO.md) | Measuring similarity under speed changes with scripts/tempo_experiment.sh |
| [![Changelog](https://img.shields.io/badge/Changelog-1e1e2e?style=flat-square&logo=readthedocs&logoColor=94e2d5)](CHANGELOG.md) | Release notes |

## Contributing

1. Run `gofmt -w .` and `go vet ./...`.
2. Run the tests with the race detector: `go test -race ./...`. The test suite uses a fake media extractor, so `ffmpeg` and `fpcalc` are not required.
3. Optional corpus check: set `SONIK_GOLDEN_DIR` to a directory with your own audio files and the expected-results files described in `internal/fingerprint/testdata/README.md`.
4. Benchmarks: `go test -run '^$' -bench . -benchmem ./internal/fingerprint ./internal/engine`. Results are in [Benchmarks](docs/BENCHMARKS.md).
5. Analysis and installer tests live in `scripts/`: `scripts/tempo_experiment.sh` measures similarity under speed changes (see [Tempo Experiment](docs/EXPERIMENT_TEMPO.md)), and `scripts/test_install.sh` tests `install.sh` offline against stubbed fixtures.
6. Open an issue or pull request describing the change and test coverage.

## License

MIT
