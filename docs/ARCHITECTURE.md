<h1 align="center">Architecture and Protocol</h1>

<p align="center">
  <a href="../README.md"><img src="https://img.shields.io/badge/README-1e1e2e?style=flat-square&logo=github&logoColor=cdd6f4" alt="README" /></a>
  <a href="ARCHITECTURE.md"><img src="https://img.shields.io/badge/Architecture-89b4fa?style=flat-square&logo=readthedocs&logoColor=181825" alt="Architecture" /></a>
 <a href="ERROR_CODES.md"><img src="https://img.shields.io/badge/Error_Codes-1e1e2e?style=flat-square&logo=data:image/svg%2bxml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHdpZHRoPSIyNCIgaGVpZ2h0PSIyNCIgdmlld0JveD0iMCAwIDI0IDI0IiBmaWxsPSJub25lIiBzdHJva2U9IiNmMzhiYTgiIHN0cm9rZS13aWR0aD0iMiIgc3Ryb2tlLWxpbmVjYXA9InJvdW5kIiBzdHJva2UtbGluZWpvaW49InJvdW5kIj48cGF0aCBkPSJNMjIgMTdhMiAyIDAgMCAxLTIgMkg2LjgyOGEyIDIgMCAwIDAtMS40MTQuNTg2bC0yLjIwMiAyLjIwMkEuNzEuNzEgMCAwIDEgMiAyMS4yODZWNWEyIDIgMCAwIDEgMi0yaDE2YTIgMiAwIDAgMSAyIDJ6Ii8+PHBhdGggZD0iTTEyIDE1aC4wMSIvPjxwYXRoIGQ9Ik0xMiA3djQiLz48L3N2Zz4=" alt="Error Codes" /></a>
  <a href="BENCHMARKS.md"><img src="https://img.shields.io/badge/Benchmarks-1e1e2e?style=flat-square&logo=speedtest&logoColor=a6e3a1" alt="Benchmarks" /></a>
</p>

---

## Table of Contents

<div align="center">

[![Package Layout](https://img.shields.io/badge/Package_Layout-1e1e2e?style=for-the-badge&labelColor=89b4fa&color=181825)](#package-layout)
[![Analyze Pipeline](https://img.shields.io/badge/Analyze_Pipeline-1e1e2e?style=for-the-badge&labelColor=b4befe&color=181825)](#processing-pipeline-analyze)
[![Register Pipeline](https://img.shields.io/badge/Register_Pipeline-1e1e2e?style=for-the-badge&labelColor=cba6f7&color=181825)](#processing-pipeline-register)
[![Algorithmic Details](https://img.shields.io/badge/Algorithmic_Details-1e1e2e?style=for-the-badge&labelColor=a6e3a1&color=181825)](#algorithmic-details)
[![Store File](https://img.shields.io/badge/Store_File-1e1e2e?style=for-the-badge&labelColor=f9e2af&color=181825)](#store-file)
[![Worker Protocol](https://img.shields.io/badge/Worker_Protocol-1e1e2e?style=for-the-badge&labelColor=fab387&color=181825)](#worker-protocol-sonik-worker)

</div>

---

Terms such as signature, label, variant, frame, and query are defined in [Concepts](../README.md#concepts).

## Package Layout

```text
cmd/sonik/main.go            CLI subcommand dispatch and concurrent stdio worker loop
internal/config/config.go    Flag/environment loading and limit validation
internal/errors/errors.go    Typed error catalog
internal/audio/extractor.go  Single-pass ffmpeg PCM decode and fpcalc stdin pipe
internal/audio/acoustics.go  Linear PCM s16le acoustic signal computation
internal/audiofiles/         Audio extension filtering and directory expansion
internal/fingerprint/        Sliding-window Hamming similarity matcher
internal/store/backend.go        Store Backend interface
internal/store/format.go         Format selection (auto, json, jsonl, sqlite)
internal/store/file_backend.go   Shared file lock, fresh read, atomic rename, os.Stat Changed
internal/store/json_backend.go   JSON codec (schema v2)
internal/store/jsonl_backend.go  JSONL line codec (bufio.Reader, no 64 KB cap)
internal/store/sqlite_backend.go Pure-Go SQLite backend (modernc.org/sqlite, WAL, data_version)
internal/store/lock_unix.go      Unix flock implementation (//go:build unix)
internal/store/lock_windows.go   Windows LockFileEx implementation (//go:build windows)
internal/store/store.go        sync.RWMutex in-memory cache with auto-reload delegating to Backend
internal/engine/analyzer.go  Register, Analyze, List, Remove, Export, and Import orchestration
internal/engine/calibrate.go Read-only threshold optimization (`sonik calibrate`)
internal/engine/compare.go   Read-only directional multi-goroutine store comparison (`sonik compare`)
```

## Processing Pipeline (`analyze`)

```text
[File or stdin]
        │
        ▼  size validation (--max-bytes) + semaphore (--concurrency)
[ffmpeg -t <--max-seconds + 0.05 s> -vn -ar 16000 -ac 1 -f s16le pipe:1]
        │
        ├──► [ComputeAcousticsFromPCM16]  -> RMS, Peak, Crest, Jump, Clipped, ZCR
        │
        └──► [fpcalc -raw -json -rate 16000 -channels 1 -format s16le -]
                    │
                    ▼  []uint32 sub-fingerprints (~0.12s/frame after ~2s warm-up)
             [RankMatches]
                    │  bit-level Hamming (bits.OnesCount32) across sliding offsets
                    ▼
             [AnalysisResult JSON]
```

The `-t` option is omitted when `--max-seconds` is 0.

Batch mode (several targets or a directory) reuses one `Analyzer`, so the store is loaded once. A pool of `--concurrency` goroutines calls `AnalyzeFile`; results are written as JSON Lines in input order, each line as soon as it and all earlier lines are ready.

## Processing Pipeline (`register`)

`register` creates one signature for each value in the pitch shift list (`--pitch-shifts` on the CLI, `pitch_shifts` in the worker). The value `0` creates the `original` variant; non-zero shifts produce `pitch:<signed semitones>` (for example `pitch:+2`, `pitch:-2`). Registration fails with `ERR_FINGERPRINT_TOO_SHORT` when the extracted informative frames are fewer than `--min-overlap`. When the reference fingerprint has a bit bias of 0.30 or more (bits that are almost always on or off, typical of steady noise or tones), registration succeeds with a `WARN_LOW_INFORMATION_REFERENCE` warning. The new signatures are written to the store with the atomic persistence described in [Algorithmic Details](#algorithmic-details), item 5.

For each non-zero shift in semitones, `ffmpeg` decodes the input with the audio filter `asetrate=48000*factor,aresample=48000,atempo=1/factor` (where `factor = 2^(semitones/12)`), transposing pitch while preserving duration, and pipes the resulting 16 kHz mono `s16le` PCM to `fpcalc`.

## Algorithmic Details

1. **Single-pass decoding:** `ffmpeg` decodes the input container once into 16 kHz, 1-channel, 16-bit signed little-endian linear PCM. The same buffer feeds both acoustic computation in memory and `fpcalc` over `stdin`, eliminating double decoding and temporary files.
2. **Configurable truncation:** when `--max-seconds` is greater than 0, `ffmpeg` decodes `--max-seconds` + 0.05 s. If the resulting buffer exceeds `--max-seconds`, it is sliced to the exact limit and `metadata.truncated` is set to `true`.
3. **Silence floor (`--silence-floor`):** 250 ms windows (4000 samples) below `--silence-floor` are excluded before computing `audible_max_jump_db` and `clipped_ratio`, preventing false jump spikes from leading digital silence.
4. **Sliding window and distinct-label margin:** for each registered signature, all alignments with overlap >= `--min-overlap` are scored via `XOR` + `bits.OnesCount32`. Only informative query frames count: Chromaprint emits the same sub-fingerprint for every frame of silence or a steady sound, so a query frame equal to the previous one is skipped, and the overlap counts only the frames that were compared. Without this, silent audio scored 1.0 against any reference containing silence. Each alignment also has a coverage: compared frames divided by the informative frames of the shorter fingerprint (query or reference). With `--min-coverage` above 0, alignments below it are skipped; the default 0 keeps every alignment allowed by `--min-overlap`. `distinct_label_margin` measures the gap between `top_match.similarity` and the highest similarity of a different `label`, preventing multiple variants of the same label from artificially shrinking the margin. When no signature of a different label scored, the margin is `null` instead of repeating the top similarity.
5. **Atomic persistence:** `Store` holds signatures in memory protected by `sync.RWMutex`. Writes serialize via `writeMu`, write to a temporary file in the target directory, and swap atomically via `os.Rename`.
6. **Similarity score:** for each signature, `similarity` is derived from the bit-level Hamming distance over the overlapping frames, and the reported value is the best alignment across all offsets. Keeping the best of many alignments raises the score of unrelated audio, which is why the documented noise floor is 0.55 – 0.68 and not 0.5.
7. **Concurrency limit:** `--concurrency` limits simultaneous `ffmpeg` and `fpcalc` subprocesses with a semaphore. `timings_ms.total` includes the time a request waits for a free slot.

## Store File

`sonik` supports three store backends selected via `--store-format` (`auto|json|jsonl|sqlite`): `.jsonl` selects `jsonl`, `.db`/`.sqlite`/`.sqlite3` select `sqlite`, and `.json` or any other extension selects `json`.

- **`json` (schema v2):** top-level object `{"version":2,"signatures":[...]}`; v1 stores auto-upgrade on first write, and `version > 2` fails with `ERR_STORE_IO`.
- **`jsonl`:** one JSON signature object per line with no header line, read via `bufio.Reader` without a 64 KB cap; blank lines are skipped and malformed lines return `ERR_STORE_IO` citing the 1-based line number.
- **`sqlite` (`modernc.org/sqlite`):** `signatures` and `meta` (`schema_version = 2`) tables with little-endian `uint32` `fingerprint` BLOBs, `PRAGMA journal_mode=WAL`, `PRAGMA busy_timeout` from `--lock-timeout-ms` (`60000` when 0), `db.SetMaxOpenConns(1)`, and `PRAGMA data_version` change detection. Opening a non-SQLite file as `sqlite` or a SQLite file as `json`/`jsonl` fails with `ERR_STORE_IO` without modifying the file.

For file-backed stores (`json`, `jsonl`), writes acquire an exclusive non-blocking lock on `<store>.lock` (`syscall.Flock` on Unix, `LockFileEx` on Windows), read freshly from disk, write a temp file, and atomically swap via `os.Rename`, while `Changed` checks `os.Stat` (`ModTime`, size, `os.SameFile`). For `sqlite`, writes use `BEGIN IMMEDIATE` transactions (mapping `SQLITE_BUSY` after `busy_timeout` to `ERR_STORE_LOCKED`) and `Changed` compares `PRAGMA data_version`.

## Worker Protocol (`sonik worker`)

Line-delimited JSON over `stdin` and `stdout` read via `bufio.Reader` with a line limit of `--max-bytes * 4/3 + 4096` bytes when `--max-bytes` is greater than 0 (unlimited when 0). Each incoming line on `stdin` is dispatched in a goroutine bounded by the `--concurrency` semaphore, with `stdout` writes serialized via a mutex and flushed before exit.

On `stdin` EOF, the worker drains every already-read request without applying `--shutdown-timeout-ms` and exits 0. On the first `SIGINT` or `SIGTERM`, `stopReading` stops new reads immediately while running requests continue up to `--shutdown-timeout-ms`; a second `SIGINT` or `SIGTERM` triggers `hardCancel` immediately. Queued requests and requests exceeding `--shutdown-timeout-ms` receive `ERR_SHUTTING_DOWN` and exit code 1. On Unix, subprocesses run in their own process group (`Setpgid: true`) so `hardCancel` terminates the entire process group; on Windows, only the direct child process (`ffmpeg` or `fpcalc`) is terminated on cancellation, not any grandchild processes.

### Supported Operations

| `op` | Required Fields | Optional Fields |
| :--- | :--- | :--- |
| `analyze` | `file_path` or `audio_base64` | `id`, `top_k`, `stores` (`[]string`) |
| `register` | `label` and one of `file_path` or `audio_base64` | `id`, `store`, `id_pattern`, `pitch_shifts` (`[]float64`) |
| `list` | — | `id`, `stores` (`[]string`) |
| `remove` | `signature_id` or `label` | `id`, `store` |
| `version` | — | `id` |
| `ping` | — | `id` |

`id` is optional. When present, it is copied unchanged into the response. Requests are dispatched concurrently and are not guaranteed to run in arrival order, even with `--concurrency 1`. A request that depends on an earlier one (for example `analyze` after `register`) must be sent after the earlier response arrives. Always send a unique `id` when more than one request can be in flight, otherwise responses cannot be matched.

Each response is one JSON object on one line. A malformed line or an unknown `op` produces an `ERR_INVALID_REQUEST` error response. See [Error Codes](ERROR_CODES.md).

`audio_base64` carries the raw bytes of an audio file encoded as standard Base64 with padding (`base64.StdEncoding`, `=` padding when needed), as an alternative to `file_path`. URL-safe or unpadded Base64 is rejected with `ERR_INVALID_INPUT`.

### Request and Response Examples

Response examples show a subset of the returned fields.

```json
{"id":"42","op":"analyze","file_path":"./audio.ogg","top_k":3}
{"id":"42","ok":true,"data":{"fingerprint_frames":29,"has_sufficient_fingerprint":true}}
```

```json
{"id":"43","op":"register","file_path":"./ref.ogg","label":"alert","pitch_shifts":[-2,0,2]}
{"id":"43","ok":true,"data":[{"id":"...","label":"alert","variant":"original"}]}
```

```json
{"id":"44","op":"remove","signature_id":"missing-id"}
{"id":"44","ok":false,"error":{"code":"ERR_SIGNATURE_NOT_FOUND","message":"ERR_SIGNATURE_NOT_FOUND: signature missing-id not found"}}
```

```json
{"id":"45","op":"list"}
{"id":"45","ok":true,"data":[{"id":"a0d299d50598a3e4cbbd92d02c769631","label":"alert-sample","variant":"original"}]}
```

```json
{"id":"46","op":"analyze","audio_base64":"<base64-encoded audio bytes>","top_k":3}
{"id":"46","ok":true,"data":{"fingerprint_frames":29,"has_sufficient_fingerprint":true}}
```
