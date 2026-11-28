<h1 align="center">Benchmarks</h1>

<p align="center">
  <a href="../README.md"><img src="https://img.shields.io/badge/README-1e1e2e?style=flat-square&logo=github&logoColor=cdd6f4" alt="README" /></a>
  <a href="ARCHITECTURE.md"><img src="https://img.shields.io/badge/Architecture-1e1e2e?style=flat-square&logo=readthedocs&logoColor=89b4fa" alt="Architecture" /></a>
 <a href="ERROR_CODES.md"><img src="https://img.shields.io/badge/Error_Codes-1e1e2e?style=flat-square&logo=data:image/svg%2bxml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHdpZHRoPSIyNCIgaGVpZ2h0PSIyNCIgdmlld0JveD0iMCAwIDI0IDI0IiBmaWxsPSJub25lIiBzdHJva2U9IiNmMzhiYTgiIHN0cm9rZS13aWR0aD0iMiIgc3Ryb2tlLWxpbmVjYXA9InJvdW5kIiBzdHJva2UtbGluZWpvaW49InJvdW5kIj48cGF0aCBkPSJNMjIgMTdhMiAyIDAgMCAxLTIgMkg2LjgyOGEyIDIgMCAwIDAtMS40MTQuNTg2bC0yLjIwMiAyLjIwMkEuNzEuNzEgMCAwIDEgMiAyMS4yODZWNWEyIDIgMCAwIDEgMi0yaDE2YTIgMiAwIDAgMSAyIDJ6Ii8+PHBhdGggZD0iTTEyIDE1aC4wMSIvPjxwYXRoIGQ9Ik0xMiA3djQiLz48L3N2Zz4=" alt="Error Codes" /></a>  <a href="BENCHMARKS.md"><img src="https://img.shields.io/badge/Benchmarks-a6e3a1?style=flat-square&logo=speedtest&logoColor=181825" alt="Benchmarks" /></a>
</p>

---

## Table of Contents

<div align="center">

[![Summary](https://img.shields.io/badge/Summary-1e1e2e?style=for-the-badge&labelColor=89b4fa&color=181825)](#summary)
[![Methodology](https://img.shields.io/badge/Methodology-1e1e2e?style=for-the-badge&labelColor=b4befe&color=181825)](#methodology-and-environment)
[![Corpus Profile](https://img.shields.io/badge/Corpus_Profile-1e1e2e?style=for-the-badge&labelColor=cba6f7&color=181825)](#test-corpus-profile)
[![Registration](https://img.shields.io/badge/Registration-1e1e2e?style=for-the-badge&labelColor=a6e3a1&color=181825)](#registration-and-store-benchmarks-50-files-of-40-kb-or-more---concurrency-4)
[![Full Corpus](https://img.shields.io/badge/Full_Corpus-1e1e2e?style=for-the-badge&labelColor=f9e2af&color=181825)](#full-corpus-analysis-benchmarks-2464-files-per-profile)
[![Limitations](https://img.shields.io/badge/Limitations-1e1e2e?style=for-the-badge&labelColor=fab387&color=181825)](#limitations)
[![Acceptance](https://img.shields.io/badge/Acceptance_Criteria-1e1e2e?style=for-the-badge&labelColor=f38ba8&color=181825)](#verified-acceptance-criteria)
[![Match Scaling](https://img.shields.io/badge/Match_Scaling-1e1e2e?style=for-the-badge&labelColor=74c7ec&color=181825)](#match-scaling)
[![Store Comparison](https://img.shields.io/badge/Store_Comparison-1e1e2e?style=for-the-badge&labelColor=94e2d5&color=181825)](#store-comparison)

</div>

---

All measurements were taken against the Go `sonik worker` binary. Memory figures report `VmHWM` (peak RSS) and post-run `VmRSS` of the `sonik worker` process, sampled from `/proc/<pid>/status`.

## Summary

- Highest throughput: 27.57 files/s with 8 workers and a 30 s cap, at 50.52 MB peak RSS.
- Going from 4 to 8 workers (both with a 30 s cap) raised throughput from 23.00 to 27.57 files/s (+19.9%) and peak RSS from 46.24 MB to 50.52 MB (+9.3%).
- 16 workers with no duration cap reached 26.36 files/s at 124.91 MB peak RSS. This run is not directly comparable with the 8-worker run because it analyzes the full duration (mean 14.41 s instead of 11.12 s).
- Single unqueued `analyze` latency is 125 – 150 ms.
- All profiles processed all 2,464 files with 0 errors.
- Registering 3 pitch variants per file costs 2.72× the wall time of 1 variant for 3× the signatures. The store grows about 2.07 KB per signature in both runs.

## Methodology and Environment

| Item | Value |
| :--- | :--- |
| CPU model and core count | Intel(R) Core(TM) i7-3770S CPU @ 3.10GHz (8 logical cores) |
| RAM | 11 GiB |
| Operating system and kernel | Arch Linux (Linux 6.19.11-arch1-1 x86_64) |
| Storage type | Btrfs on local SATA HDD (`/dev/sdc2`) |
| Go version | `go1.26.2-X:nodwarf5` `linux/amd64` |
| `ffmpeg` version | `n8.1` |
| `fpcalc` (Chromaprint) version | `1.6.0` |
| `sonik` version or commit | v0.1.0, built from the working tree before cmd/ was committed (the source was first committed in v0.1.1, 274c518) |
| Date of measurement | 2026-11-27 |
| Runs per profile (single run or average) | Single run per profile |
| Number of signatures in the store during analysis benchmarks | 5 |

All profiles were driven by piping one JSON `{"id":"<i>","op":"analyze","file_path":"<path>"}` line per file into `./bin/sonik worker --store <store> --concurrency <n> --max-seconds <s>` and sampling `/proc/<pid>/status` every 250 ms.

## Test Corpus Profile

| Metric | Value |
| :--- | ---: |
| Total `.ogg` files | 2,464 |
| Total disk size | 236.06 MB |
| File size min / median (p50) | 0.39 KB / 57.68 KB |
| File size p95 / max | 268.89 KB / 2,326.57 KB |
| Mean audio duration (`--max-seconds 0`) | 14.41 s |

The 2,464 `.ogg` files are a real-world messaging audio collection containing voice messages, music clips, sound effects, short clips, and duplicate or re-encoded variants.

## Registration and Store Benchmarks (50 files of 40 KB or more, --concurrency 4)

| Mode | Files / Signatures | Wall Time | Throughput (files/s) | Signatures/s | Peak RSS | End RSS | Store Size | Errors |
| :--- | :---: | ---: | ---: | ---: | ---: | ---: | ---: | :---: |
| Base (`pitch_shifts`: `[0]`) | 50 / 50 | 3.33 s | 15.00 | 15.00 | 15.74 MB | 14.65 MB | 103.50 KB | 0 |
| 3x Pitch (`pitch_shifts`: `[-2,0,2]`) | 50 / 150 | 9.06 s | 5.52 | 16.56 | 17.43 MB | 14.84 MB | 310.56 KB | 0 |

Files of 40 KB or more were selected to ensure each candidate had sufficient duration to exceed `--min-overlap` (8 frames) and avoid `ERR_FINGERPRINT_TOO_SHORT` during automated registration.

## Full-Corpus Analysis Benchmarks (2,464 files per profile)

> Note: p50/p95 queued latency reflects total elapsed time including semaphore wait when all 2,464 requests are submitted in a single burst. Single unqueued `analyze` latency is 125 – 150 ms. The profile used for this figure is not recorded.

### Throughput and Latency

| Profile | Workers (`--concurrency`) | Cap (`--max-seconds`) | Mean Analyzed Duration | Wall Time | Throughput (files/s) | Queued p50 | Queued p95 |
| :--- | :---: | :---: | ---: | ---: | ---: | ---: | ---: |
| Constrained | 2 | 15 s | 9.01 s | 185.28 s | 13.30 | 93.37 s | 176.20 s |
| Balanced | 4 | 30 s | 11.12 s | 107.11 s | 23.00 | 54.02 s | 101.83 s |
| High-spec | 8 | 30 s | 11.12 s | 89.39 s | 27.57 | 44.85 s | 84.98 s |
| Unlimited stress | 16 | 0 | 14.41 s | 93.47 s | 26.36 | 46.65 s | 88.34 s |

### Memory and Errors

| Profile | Workers (`--concurrency`) | Peak RSS | End RSS | Errors |
| :--- | :---: | ---: | ---: | :---: |
| Constrained | 2 | 44.40 MB | 17.99 MB | 0 |
| Balanced | 4 | 46.24 MB | 18.30 MB | 0 |
| High-spec | 8 | 50.52 MB | 22.84 MB | 0 |
| Unlimited stress | 16 | 124.91 MB | 45.45 MB | 0 |

A cap of 0 means no duration limit. The Constrained profile (15 s cap) and the other capped profiles (30 s cap) differ in both workers and cap, so compare profiles only when the cap is the same: Balanced vs High-spec.

## Limitations

- Memory figures come from the `sonik worker` process only. They do not include the `ffmpeg` and `fpcalc` child processes, which `--concurrency` limits and which use additional memory.
- The analysis benchmarks used a store with 5 signatures, so match time was negligible there; see Match Scaling for how it grows with store size.
- Queued `p50` and `p95` latencies depend on submitting all 2,464 requests in one burst. They measure queue wait and are not the latency of a single request.
- Profiles differ in more than one setting (workers and cap), so only profiles with the same cap can be compared directly.

## Verified Acceptance Criteria

1. `go test -race ./...` passes with zero data races.
2. Full 2,464-file corpus completes with `error_count == 0` across every tested profile.
3. Concurrent `register` operations with and without pitch variants complete with 0 errors and valid atomic JSON store persistence.
4. `sonik worker` peak RSS remains <= 51 MB up to 8 concurrent workers and <= 125 MB under 16-worker unlimited-duration burst stress. These figures cover the `sonik worker` process only (see Limitations).
5. Short audio returning `Empty fingerprint` from `fpcalc` yields `has_sufficient_fingerprint: false` without error.

## Match Scaling

Synthetic matcher microbenchmarks run with `go test -run='^$' -bench='Benchmark(RankMatches|ScorePair)' -benchmem ./internal/fingerprint` (fixed seed `42`, `--min-overlap 8`, `--top-k 5`):

- **Environment:** `goos: linux`, `goarch: amd64`, `cpu: Intel(R) Core(TM) i7-3770S CPU @ 3.10GHz`, `GOMAXPROCS: 8`, `Go: go1.26.2-X:nodwarf5 linux/amd64`.
- **Profiles:** `realistic` (40-frame signature, 240-frame query) and `heavy` (250-frame signature, 100-frame query).

### Per-Pair Cost (`BenchmarkScorePair`)

| Profile | ns/op | ms/op | B/op | allocs/op |
| :--- | ---: | ---: | ---: | ---: |
| `realistic` (40 vs 240 frames) | 23675 | 0.0237 | 0 | 0 |
| `heavy` (250 vs 100 frames) | 54395 | 0.0544 | 0 | 0 |

### Store-Size Scaling (`BenchmarkRankMatches`)

| Profile | Signatures | ns/op | ms/op | B/op | allocs/op |
| :--- | ---: | ---: | ---: | ---: | ---: |
| `realistic` | 10 | 249306 | 0.25 | 2728 | 6 |
| `realistic` | 100 | 2383908 | 2.38 | 22312 | 6 |
| `realistic` | 1000 | 25301523 | 25.30 | 213546 | 6 |
| `realistic` | 10000 | 252544464 | 252.54 | 2089516 | 6 |
| `heavy` | 10 | 548355 | 0.55 | 2728 | 6 |
| `heavy` | 100 | 5453611 | 5.45 | 22312 | 6 |
| `heavy` | 1000 | 58693702 | 58.69 | 213544 | 6 |
| `heavy` | 10000 | 610463874 | 610.46 | 2089512 | 6 |

Match time grows linearly with the number of signatures: about 25 µs per signature in the realistic profile (0.25 ms at 10 signatures, 25.30 ms at 1,000, 252.54 ms at 10,000). At the store sizes in use today this cost is negligible compared to decoding and fingerprinting (about 130 ms per file), so no index is planned. If stores grow beyond a few thousand signatures, a candidate pre-filter should be designed first.

See also: [Design: Local Matching](DESIGN_LOCAL_MATCHING.md).

## Store Comparison

Measured on the same environment as Match Scaling (`Intel(R) Core(TM) i7-3770S CPU @ 3.10GHz`, `8` logical cores, `go1.26.2-X:nodwarf5 linux/amd64`) using `go test -run '^$' -bench BenchmarkCompare -benchmem ./internal/engine` (`200 × 200` signatures of `250` frames):

| `--concurrency` | Wall Time (`ns/op` equiv.) | B/op | allocs/op | Speedup |
| :---: | ---: | ---: | ---: | ---: |
| `1` | 5.53 s | 3,064,216 | 4,461 | 1.00× |
| `4` | 1.79 s | 3,065,624 | 4,466 | 3.09× |
| `8` | 1.45 s | 3,068,024 | 4,473 | 3.82× |

Comparison cost grows with the product of the two store sizes.
