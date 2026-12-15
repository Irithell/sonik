# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.4.0] - 2026-12-14

### Added

- `sonik analyze` accepts several files and directories (`--recursive` for subdirectories). It loads the store once, analyzes with `--concurrency` workers, and writes JSON Lines, one line per file with its `file` path. A failed file gets an error line without stopping the batch, and the exit code is 1 if any file failed. A single file and `-` (stdin) keep the current output.
- `sonik update --check` reports `version`, `latest_version`, and `update_available` (plus `reason` when false) without downloading. Package manager builds still refuse it with `ERR_UPDATE_MANAGED`, without any network request.
- Common flags can go before the subcommand: `sonik --pretty --store ./signatures.json list` is the same as `sonik list --pretty --store ./signatures.json`.
- Release assets (binaries, `install.sh`, and `checksums.sha256`) carry a build provenance attestation. Verify a download with `gh attestation verify <file> -R Irithell/sonik`.

### Changed

- When the unauthenticated GitHub API limit is spent, `sonik update` says so and names the time it resets, with its time zone, instead of `release API returned status 403`.

## [0.3.3] - 2026-12-07

### Added

- Every match has a `reference_coverage` field: the share of the reference that the alignment covers. It helps judge near ties between labels whose references share the same passage. Ranking and stored signatures are unchanged.

## [0.3.2] - 2026-12-05

### Added

- `sonik completions bash|zsh|fish` prints a shell completion script for subcommands, flag names, and file paths. Flag names come from `sonik <command> -h`, so the scripts follow the installed version.

### Changed

- `sonik <command> -h` prints the flags of the command and exits with status 0. It used to print an `ERR_INVALID_REQUEST` JSON error.

### Fixed

- `sonik update` parsed no arguments, so `sonik update -h` or a mistyped flag ran the update. It now accepts `--pretty`, prints its flags on `-h`, and rejects unknown flags and arguments before any network request.

## [0.3.1] - 2026-12-05

### Fixed

- `sonik update` on Android/Termux timed out on mobile networks that never answer IPv6 (AAAA) queries sent to public DNS servers: each lookup waited about 20 s before using the IPv4 address. When sonik uses its own DNS fallback (no `/etc/resolv.conf`), it now connects over IPv4 first and tries IPv6 only if IPv4 fails.
- When the first `sonik update` request fails on certificates and the retry with the Termux CA bundle fails for another reason (for example a GitHub API rate limit), the error now shows that reason instead of the certificate error and the `SSL_CERT_FILE` hint.

## [0.3.0] - 2026-12-04

### Added

- Every match (`top_match`, `matches[]`, and `compare` pairs) has a `coverage` field: the share of the shorter fingerprint, reference or query, that the alignment covers. A low value means the score comes from a small overlap.
- `--min-coverage` (`SONIK_MIN_COVERAGE`, default 0, disabled) skips alignments whose coverage is below the given value.
- Package manager builds: with `-X main.updateMode=managed` (and optionally `-X main.packageManager=<name>`), `sonik update` makes no network request and fails with the new `ERR_UPDATE_MANAGED`, naming the package manager command. `sonik version` and `sonik doctor` report `update_mode` and `package_manager`. Releases also ship `sonik-linux-amd64-managed`, `sonik-linux-arm64-managed`, and `sonik-windows-amd64-managed.exe` for package managers that use prebuilt binaries; the existing assets are unchanged.
- sonik is available in the Termux User Repository (TUR): `pkg install tur-repo`, then `pkg install sonik`.
- `register` warns with `WARN_LOW_INFORMATION_REFERENCE` (and `bit_bias`) when the reference is a steady sound, such as constant noise or a sustained tone. Unrelated steady sounds can score above the noise floor against such a reference. Registration still succeeds.

### Changed

- Tags that contain `-` (for example `v0.3.0-rc.1`) are published as pre-releases, so they never become the latest release used by `install.sh`, `sonik update`, and the TUR auto-update.
- The Homebrew tap, the Scoop bucket, and the winget manifest are updated by CI after each stable release.
- distinct_label_margin is null when no signature of a different label scored. It used to repeat top_match.similarity, which made a weak match with a single registered label look clearly separated. Consumers that read the field as a number must handle null.
- `sonik update` no longer replaces the binary with an older release (for example from a pre-release, or after a release is deleted) and no longer replaces local `dev` builds. When it does not update, the response has `latest_version` and a `reason`: `up_to_date`, `newer_than_latest`, `dev_build`, or `unrecognized_latest`.

### Fixed

- `sonik update` on Windows: the running `sonik.exe` is renamed to `sonik.exe.old` before the new one takes its place, because Windows does not allow overwriting a running executable. The `.old` file is removed on the next `sonik update`.
- `sonik update` caps downloads (64 KiB for `checksums.sha256`, 128 MiB for the binary), so an oversized response fails before it can exhaust memory.

## [0.2.4] - 2026-11-30

### Fixed

- Silent audio no longer matches with similarity 1.0. Chromaprint repeats the same frame for silence, so a silent query scored 1.0 against a silent reference and about 0.9 against a reference that starts with silence. Matching now skips query frames equal to the previous frame, and `--min-overlap` counts only the frames that differ. `analyze` returns `has_sufficient_fingerprint: false` and `top_match: null` for silent audio, and `register` rejects a silent reference with `ERR_FINGERPRINT_TOO_SHORT`.

## [0.2.3] - 2026-11-29

### Fixed

- sonik update on Android/Termux now finds CA certificates ($PREFIX/etc/tls/cert.pem or /system/etc/security/cacerts) when the system roots are not at the usual Linux paths. Together with the DNS fallback of 0.2.2, this makes the update command work there.

## [0.2.2] - 2026-11-29

### Changed

- install.sh keeps pipefail where the shell supports it, and the installer tests cover missing and empty checksums on Linux and macOS.

### Fixed

- sonik update now works on Android/Termux, where /etc/resolv.conf does not exist: DNS falls back to Termux's resolv.conf or public resolvers (1.1.1.1, 8.8.8.8); set SONIK_DNS to choose a server.

## [0.2.1] - 2026-11-28

### Fixed

- install.sh no longer ends with an "unbound variable" error and a non-zero exit status after a successful install.

## [0.2.0] - 2026-11-28

### Added

- Store formats `jsonl` and `sqlite` (pure Go, no CGO) next to `json`, chosen by file extension or `--store-format` (`SONIK_STORE_FORMAT`). `sonik export` and `sonik import` convert between formats; `import --on-conflict fail|skip` controls duplicate ids.
- Multiple stores: `--store` can be repeated (`[alias=]path`, or `SONIK_STORE_PATH` separated by the OS path-list separator). `analyze` and `list` use the union of all stores. In the worker, `analyze` and `list` accept `stores`, and `register` and `remove` accept `store`.
- `sonik compare --a <path> --b <path>`: read-only, directional comparison of two stores that reports signature pairs above `--threshold`. Pass the same path twice to find duplicates inside one store.
- `sonik calibrate --positives <dir> --negatives <dir>`: read-only; reports similarity percentiles and suggests a threshold using balanced accuracy.
- Custom signature ids with `--id-pattern` (`SONIK_ID_PATTERN`) and the worker field `id_pattern`. Placeholders cover random values, a content hash, label, variant, file name, and UTC date and time. An id conflict fails with `ERR_ID_CONFLICT` and nothing is written.
- `remove --label` and the worker `remove` field `label` delete every signature that has a label in one step.
- `register` warns about possible duplicates (`--dup-threshold`, `SONIK_DUP_THRESHOLD`, default `0.85`) through a top-level `warnings` entry; the registration still succeeds.
- `register` reads from `stdin` (`-`), and the worker `register` accepts `audio_base64`.
- A store can be shared between processes: writes take `<store>.lock` (`--lock-timeout-ms`, `SONIK_LOCK_TIMEOUT_MS`), and a running worker reloads the store when another process changes it.
- Worker: graceful shutdown on end of input, `SIGINT`, and `SIGTERM` (`--shutdown-timeout-ms`, `SONIK_SHUTDOWN_TIMEOUT_MS`), plus the `version` and `ping` operations.
- New error codes: `ERR_ID_CONFLICT`, `ERR_STORE_LOCKED`, `ERR_SHUTTING_DOWN`.
- `--pretty` (`SONIK_PRETTY`) prints indented JSON in the CLI; the worker always prints one line per response.
- `sonik version` also reports `commit`, `built_at`, and `go_version`.
- `scripts/tempo_experiment.sh` and `docs/EXPERIMENT_TEMPO.md` to measure how speed changes affect similarity, and `docs/DESIGN_LOCAL_MATCHING.md` with the design options.
- Matcher scaling benchmarks in `docs/BENCHMARKS.md`.

### Changed

- The JSON store uses schema version 2 (`{"version":2,"signatures":[...]}`). Version 1 files are read and upgraded on the next write. **Back up stores before upgrading:** `v0.1.1` can still read a v2 JSON store, but it rewrites it as v1 on `register` or `remove`, and it cannot open `jsonl` or `sqlite` stores.
- `top_match`, `matches[]`, and `list` entries include a `store` field. It is not written to store files or to `register` output.
- `register` uses one `created_at` for every variant created by the same call.
- `doctor` inspects every configured store (format, schema version, signature count) and reports unreadable or mismatched store files with `ERR_STORE_IO`.
- The worker enforces a maximum request line length derived from `--max-bytes` and answers longer lines with `ERR_INVALID_INPUT`.
- Documentation: the worker starts requests concurrently and does not guarantee arrival order, even with `--concurrency 1`; wait for a response before sending a dependent request.
- Release binaries are built with `-trimpath` and stripped, and CI also runs on Windows and macOS.

### Fixed

- `--timeout-ms` now overrides `SONIK_PROCESS_TIMEOUT_MS`.
- `doctor` no longer creates missing store directories; it reports `writable: false` instead.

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

[Unreleased]: https://github.com/Irithell/sonik/compare/v0.4.0...HEAD
[0.4.0]: https://github.com/Irithell/sonik/compare/v0.3.3...v0.4.0
[0.3.3]: https://github.com/Irithell/sonik/compare/v0.3.2...v0.3.3
[0.3.2]: https://github.com/Irithell/sonik/compare/v0.3.1...v0.3.2
[0.3.1]: https://github.com/Irithell/sonik/compare/v0.3.0...v0.3.1
[0.3.0]: https://github.com/Irithell/sonik/compare/v0.2.4...v0.3.0
[0.2.4]: https://github.com/Irithell/sonik/compare/v0.2.3...v0.2.4
[0.2.3]: https://github.com/Irithell/sonik/compare/v0.2.2...v0.2.3
[0.2.2]: https://github.com/Irithell/sonik/compare/v0.2.1...v0.2.2
[0.2.1]: https://github.com/Irithell/sonik/compare/v0.2.0...v0.2.1
[0.2.0]: https://github.com/Irithell/sonik/compare/v0.1.1...v0.2.0
[0.1.1]: https://github.com/Irithell/sonik/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/Irithell/sonik/releases/tag/v0.1.0
