# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.2.0] - 2026-11-28

### Added
- `P3.5`: Read-only `sonik calibrate --positives <dir> --negatives <dir> [--recursive]` CLI command and `internal/audiofiles` helper package for distribution percentiles and optimal decision threshold search.
- `P3.4`: Design note `docs/DESIGN_LOCAL_MATCHING.md` comparing `--tempo-shifts` (`P3.3`) against local sub-window matching using measured `json`/`sqlite` signature sizes and `P3.1` per-pair scan costs.
- `P3.2`: Matcher golden regression fixtures in `internal/fingerprint/testdata/golden_cases.json` (plus multi-store out-of-`top_k` margin golden test and optional `SONIK_GOLDEN_DIR` corpus integration test).
- `P3.1`: `BenchmarkRankMatches` (`realistic` and `heavy` profiles, 10–10,000 signatures) and `BenchmarkScorePair` in `internal/fingerprint`, plus measured scaling results in `docs/BENCHMARKS.md`.
- `P2.4`: Read-only directional `sonik compare --a <path> --b <path> [--threshold 0.85]` CLI command using `fingerprint.ScorePair` and `--concurrency` workers.
- `P2.3`: Multiple `--store` (`[alias=]path`, or `SONIK_STORE_PATH` separated by `os.PathListSeparator`) for unified `analyze` and `list`, worker `stores`/`store` routing, and merged `distinct_label_margin` over all scores before `--top-k` truncation.
- `P2.2`: `jsonl` and pure-Go `sqlite` (`modernc.org/sqlite`) store backends, `--store-format` (`SONIK_STORE_FORMAT`), `Backend.AddSkipExisting`, and `sonik export` / `sonik import` commands with atomic export and `--on-conflict fail|skip`.
- `P2.6`: Duplicate similarity detection on `register` via `--dup-threshold` (`SONIK_DUP_THRESHOLD`, default `0.85`), emitting top-level `warnings` with `WARN_POSSIBLE_DUPLICATE` without failing registration.
- `P2.5`: Atomic `remove --label` CLI flag and worker `remove` `label` field via `Backend.RemoveByLabel`, returning `{"removed":[...]}`.
- `P2.1`: Custom ID templates via `--id-pattern` (`SONIK_ID_PATTERN`) and worker `id_pattern`, Latin-1 label slugification, `ERR_ID_CONFLICT` atomic collision detection, and random retry.
- `P1.5`: `--pretty` CLI flag (`SONIK_PRETTY`) for 2-space indented CLI JSON output across all commands and errors (ignored in `worker` mode).
- `P1.4`: `sonik register --label <name> -` stdin input and worker `register` `audio_base64` support, backed by unified `engine.AudioSource` and `Extractor.ExtractPitchShiftedFromBytes`.
- `P1.3`: Graceful worker shutdown on EOF, `SIGINT`, and `SIGTERM` with `--shutdown-timeout-ms` (`SONIK_SHUTDOWN_TIMEOUT_MS`), `ERR_SHUTTING_DOWN`, and `bufio.Reader` line-limit enforcement.
- `P1.2`: Cross-process `<store>.lock` locking (`flock` on Unix, `LockFileEx` on Windows), `--lock-timeout-ms` / `SONIK_LOCK_TIMEOUT_MS`, `ERR_STORE_LOCKED`, and automatic cache reload via `Backend.Changed`.
- `P1.1`: `store.Backend` interface and `jsonBackend` implementation in `internal/store`.
- `P0.2`: Build metadata (`commit`, `built_at`, `go_version`) in `sonik version` / `sonik --version` (evaluated before config/dependency checks) and worker `version` and `ping` operations.
- `P0.1`: Unit test suites under `-race` for `internal/config`, `internal/errors`, `internal/store`, `internal/engine`, and `cmd/sonik`, with an injectable media extractor interface and testable worker loop.

### Changed
- Documentation clarification: `worker` dispatches requests concurrently and does not guarantee FIFO execution order even with `--concurrency 1`; callers must wait for an earlier response before sending a dependent request.
- `P2.3`: `top_match`, `matches[]`, and `list` entries now always include `"store"` (via view structs, without storing it in signature files or `register` output); `register`, `remove`, `export`, and `import` require a single `--store`.
- `P2.1`: `{variant}` ID placeholder sanitization distinguishes signed variants (`:` → `-`, `+`/`-` immediately after `:` → `p`/`m`, combined separator `+` → `_`, e.g., `pitch:+2` → `pitch-p2`, `pitch:-2` → `pitch-m2`, `pitch:+2+tempo:1.15` → `pitch-p2_tempo-1.15`), while `{filename}` keeps replacing characters outside `A-Za-z0-9._` with `-`.
- `P2.1`: `created_at` on `register` is now sampled once per call and shared across all variants of that call.
- `P1.1`: JSON store schema upgraded to version 2 (`{"version":2,"signatures":[...]}`), dropping `updated_at`, auto-upgrading v1 stores on write, and rejecting versions greater than 2 with `ERR_STORE_IO`. Back up stores before upgrading: `v0.1.1` still reads v2 JSON stores via `list`, silently rewrites them back to v1 (`"version": 1` with `updated_at`) on `register` or `remove`, and does not support `jsonl` or `sqlite` stores.

### Fixed
- `doctor` no longer creates missing store parent directories via `os.MkdirAll` (`writable: false` when absent) and returns `ERR_STORE_IO` when an existing store is unreadable or mismatched (keeping `ERR_DEPENDENCY_MISSING` precedence for missing tools and non-writable directories).
- `P0.1`: `--timeout-ms` flag binding now updates `Config.ProcessTimeout` after flag parsing via `msDurationValue`.

## [0.1.1] - 2026-11-27

### Added

- Self-installing `install.sh` script for Linux, macOS, and Android/Termux, with SHA-256 verification.
- `help` command (`--help`, `-h`) with an ASCII banner, synopsis, flags, and usage examples.
- `version` command (`--version`, `-v`) that prints version, OS, and architecture as JSON.
- `update` command (`--update`) that checks GitHub Releases, verifies SHA-256, and replaces the binary atomically.
- `doctor` command that checks `ffmpeg`, `fpcalc`, and whether the signature store directory is writable.

## [0.1.0] - 2026-11-27

### Added

- CLI subcommands `register`, `analyze`, `list`, and `remove`, each printing structured JSON.
- `worker` mode: concurrent line-delimited JSON over `stdin` and `stdout`, with no network ports.
- Single-pass `ffmpeg` decode to 16 kHz mono `s16le` PCM, piped into `fpcalc` through `stdin`.
- Acoustic signal computation on linear PCM: RMS, peak, crest factor, clipped ratio, audible RMS jump, and zero-crossing rate.
- Sliding-window bit-level Hamming similarity matching with a distinct-label margin.
- Optional pitch-shift variants generated at registration time (`--pitch-shifts`).
- In-memory signature cache protected by `sync.RWMutex`, persisted with an atomic temporary-file rename.
- Configurable runtime limits (`--concurrency`, `--max-seconds`, `--max-bytes`, `--timeout-ms`, `--min-overlap`, `--silence-floor`, `--top-k`) and binary paths.
- Standardized error catalog (`ERR_*`) and documentation (`README.md`, `ARCHITECTURE.md`, `ERROR_CODES.md`, `BENCHMARKS.md`).

[Unreleased]: https://github.com/Irithell/sonik/compare/v0.2.0...HEAD
[0.2.0]: https://github.com/Irithell/sonik/compare/v0.1.1...v0.2.0
[0.1.1]: https://github.com/Irithell/sonik/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/Irithell/sonik/releases/tag/v0.1.0
