<h1 align="center">Design Note: Local Sub-Window Matching vs `--tempo-shifts`</h1>

<p align="center">
  <a href="../README.md"><img src="https://img.shields.io/badge/README-1e1e2e?style=flat-square&logo=github&logoColor=cdd6f4" alt="README" /></a>
  <a href="ARCHITECTURE.md"><img src="https://img.shields.io/badge/Architecture-1e1e2e?style=flat-square&logo=readthedocs&logoColor=89b4fa" alt="Architecture" /></a>
  <a href="ERROR_CODES.md"><img src="https://img.shields.io/badge/Error_Codes-1e1e2e?style=flat-square&logo=data:image/svg%2bxml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHdpZHRoPSIyNCIgaGVpZ2h0PSIyNCIgdmlld0JveD0iMCAwIDI0IDI0IiBmaWxsPSJub25lIiBzdHJva2U9IiNmMzhiYTgiIHN0cm9rZS13aWR0aD0iMiIgc3Ryb2tlLWxpbmVjYXA9InJvdW5kIiBzdHJva2UtbGluZWpvaW49InJvdW5kIj48cGF0aCBkPSJNMjIgMTdhMiAyIDAgMCAxLTIgMkg2LjgyOGEyIDIgMCAwIDAtMS40MTQuNTg2bC0yLjIwMiAyLjIwMkEuNzEuNzEgMCAwIDEgMiAyMS4yODZWNWEyIDIgMCAwIDEgMi0yaDE2YTIgMiAwIDAgMSAyIDJ6Ii8+PHBhdGggZD0iTTEyIDE1aC4wMSIvPjxwYXRoIGQ9Ik0xMiA3djQiLz48L3N2Zz4=" alt="Error Codes" /></a>
  <a href="BENCHMARKS.md"><img src="https://img.shields.io/badge/Benchmarks-1e1e2e?style=flat-square&logo=speedtest&logoColor=a6e3a1" alt="Benchmarks" /></a>
</p>

Related: [Tempo Experiment](EXPERIMENT_TEMPO.md)

---

> **Status:** Design note. No matcher code changes are included in this document.

## 1. Problem

When a long clip is played back at a different tempo or speed (for example, `1.15x` over `30 s`), Chromaprint sub-fingerprints compress or expand in time (~`0.12 s/frame`). Global 1:1 sliding-window matching (`ScorePair`) tests rigid integer frame offsets without time warping, so alignment drifts across long windows and similarity drops quickly once drift exceeds half a frame.

## 2. Option A: Registration-Time Tempo Variants (`--tempo-shifts`, not implemented)

Option A pre-computes tempo-shifted fingerprints during `sonik register`, preserving the rigid global matcher (`ScorePair`) unchanged at analysis time.

- **Variant naming:**
  - `original` (`pitch = 0`, `tempo = 1.0`)
  - `pitch:<signed>` (e.g., `pitch:+2`, `pitch:-2`)
  - `tempo:<ratio>` (e.g., `tempo:1.15`, `tempo:0.9`)
  - `pitch:<signed>+tempo:<ratio>` (e.g., `pitch:+2+tempo:1.15`)
- **Measured storage cost per signature** (exported from a 24-signature real `.ogg` store via `sonik export`, matching schema v2):
  - **`json` store:** `48,180 bytes / 24 signatures` = **`2,007.5 B/signature`** (~`1.96 KiB`; consistent with `~2.07 KB/signature` observed on the 150-signature run in [BENCHMARKS.md](BENCHMARKS.md)).
  - **`sqlite` store:** `32,768 bytes / 24 signatures` = **`1,365.3 B/signature`** (~`1.33 KiB`).
- **Measured per-pair scan cost (the Match Scaling benchmarks):**
  - `realistic` profile (40-frame signature, 240-frame query): **`23,675 ns/op`** (`~0.0237 ms/pair`, `0 allocs/op`).
  - `heavy` profile (250-frame signature, 100-frame query): **`54,395 ns/op`** (`~0.0544 ms/pair`, `0 allocs/op`).
  - Because `register` stores `pitch × tempo` variants, total store size and linear scan cost scale multiplicatively with the number of registered variants.

## 3. Option B: Local Sub-Window Matching

Option B keeps only pitch (or base) signatures in the store and divides the query into overlapping local windows of `16` to `24` frames:

- **Intra-window drift bound:** at `1.15x` playback speed, a `2.4 s` (~20-frame) window shifts relative to the original timing by:
  $$\Delta t = 2.4\text{ s} \times |1 - 1/1.15| \approx 0.31\text{ s} \quad (\text{and } 2.4 \times 0.15 = 0.36\text{ s} \approx 3\text{ frames at } 0.12\text{ s/frame})$$
- Because drift over a 16–24 frame window stays within `~3` frames, scoring each local window across a small relative shift budget (for example `±4` frames) recovers local alignment without expanding stored variants. The trade-off is higher CPU work per query/signature pair (`windows × ±4 offsets`).

## 4. Experiment Plan

Evaluate Option A vs Option B on the maintainer's validation corpus augmented with time-stretched copies at `0.85x`, `0.9x`, `1.1x`, and `1.15x` (preserving pitch). Measure and compare on both options:
1. Top-match `similarity` on tempo-altered positive clips.
2. `distinct_label_margin` against negative corpus distractors.
3. End-to-end `timings_ms.match` latency at realistic corpus store sizes.

## 5. Decision Criteria

| Criterion | Option A (`--tempo-shifts`) | Option B (Local Sub-Window) |
| :--- | :--- | :--- |
| Similarity recall (`0.85x` – `1.15x`) | **TODO (maintainer):** measure | **TODO (maintainer):** measure |
| `distinct_label_margin` stability | **TODO (maintainer):** measure | **TODO (maintainer):** measure |
| Query `match` latency (`ms`) | **TODO (maintainer):** measure | **TODO (maintainer):** measure |
| Store growth vs index RAM | **TODO (maintainer):** measure | **TODO (maintainer):** measure |
| Combined pitch + tempo robustness | **TODO (maintainer):** measure | **TODO (maintainer):** measure |
