<h1 align="center">Error Codes</h1>

<p align="center">
  <a href="../README.md"><img src="https://img.shields.io/badge/README-1e1e2e?style=flat-square&logo=github&logoColor=cdd6f4" alt="README" /></a>
  <a href="ARCHITECTURE.md"><img src="https://img.shields.io/badge/Architecture-1e1e2e?style=flat-square&logo=readthedocs&logoColor=89b4fa" alt="Architecture" /></a>
 <a href="ERROR_CODES.md"><img src="https://img.shields.io/badge/Error_Codes-f38ba8?style=flat-square&logo=data:image/svg%2bxml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHdpZHRoPSIyNCIgaGVpZ2h0PSIyNCIgdmlld0JveD0iMCAwIDI0IDI0IiBmaWxsPSJub25lIiBzdHJva2U9IiMxODE4MjUiIHN0cm9rZS13aWR0aD0iMiIgc3Ryb2tlLWxpbmVjYXA9InJvdW5kIiBzdHJva2UtbGluZWpvaW49InJvdW5kIj48cGF0aCBkPSJNMjIgMTdhMiAyIDAgMCAxLTIgMkg2LjgyOGEyIDIgMCAwIDAtMS40MTQuNTg2bC0yLjIwMiAyLjIwMkEuNzEuNzEgMCAwIDEgMiAyMS4yODZWNWEyIDIgMCAwIDEgMi0yaDE2YTIgMiAwIDAgMSAyIDJ6Ii8+PHBhdGggZD0iTTEyIDE1aC4wMSIvPjxwYXRoIGQ9Ik0xMiA3djQiLz48L3N2Zz4=" alt="Error Codes" /></a>
  <a href="BENCHMARKS.md"><img src="https://img.shields.io/badge/Benchmarks-1e1e2e?style=flat-square&logo=speedtest&logoColor=a6e3a1" alt="Benchmarks" /></a>
</p>

---

Every failure is reported as a JSON object with `ok: false` and an `error` object that has a `code` and a `message`. The `message` always starts with the code, followed by details.

```json
{
  "ok": false,
  "error": {
    "code": "ERR_INVALID_INPUT",
    "message": "ERR_INVALID_INPUT: input audio file is empty"
  }
}
```

In CLI mode an error makes the process exit with a non-zero status. In worker mode the failing request receives a response with `ok: false`, the same `error` object, and its `id`. See [Worker Protocol](ARCHITECTURE.md#worker-protocol-sonik-worker).

---

## Table of Contents

<div align="center">

[![Error Code Reference](https://img.shields.io/badge/Error_Code_Reference-1e1e2e?style=for-the-badge&labelColor=f38ba8&color=181825)](#error-code-reference)
[![Notes on Short Audio](https://img.shields.io/badge/Notes_on_Short_Audio-1e1e2e?style=for-the-badge&labelColor=89b4fa&color=181825)](#notes-on-short-audio)

</div>

---

## Error Code Reference

| Code | Category | Cause | What to Check |
| :--- | :--- | :--- | :--- |
| `ERR_INVALID_CONFIG` | Configuration | Configuration validation failed | Compare the values passed through flags and `SONIK_*` environment variables with the Configuration table in the [README](../README.md#configuration). |
| `ERR_INVALID_INPUT` | Input | Missing, empty, unreadable, or oversized input | Confirm the file exists, is readable, is not empty, and is not larger than `--max-bytes` (default 26214400 bytes). |
| `ERR_INVALID_REQUEST` | Input | Malformed JSON or unknown subcommand or `op` | CLI: check the subcommand name. Worker: check that each line is valid JSON and that `op` is `analyze`, `register`, `list`, `remove`, `version`, or `ping`. |
| `ERR_NO_AUDIO_STREAM` | Input | Input contains no decodable audio stream | Confirm the file contains an audio track. |
| `ERR_EXTRACTION_FAILED` | Processing | `ffmpeg` exited with a non-zero status | Run `ffmpeg` on the same file to read its error output. |
| `ERR_FINGERPRINT_FAILED` | Processing | `fpcalc` failed for a reason other than a short input | Run `fpcalc` on the same audio to read its error output. A short input that produces `Empty fingerprint` is not an error (see [Notes on Short Audio](#notes-on-short-audio)). |
| `ERR_FINGERPRINT_TOO_SHORT` | Processing | During `register`, the extracted informative frames (frames that differ from the previous one) are fewer than `--min-overlap`; a silent reference has only one | Use a longer reference with audible sound, or lower `--min-overlap` (lower values increase accidental matches on short clips). |
| `ERR_PROCESS_TIMEOUT` | Processing | A subprocess exceeded `--timeout-ms` | Raise `--timeout-ms` (0 disables the limit) or lower `--max-seconds`. |
| `ERR_UPDATE_MANAGED` | Environment | `sonik update` was run on a build shipped by a package manager (`update_mode: managed` in `sonik version`) | Update with the command in the message, for example `brew upgrade sonik`, `scoop update sonik`, `winget upgrade Irithell.Sonik`, `pkg upgrade sonik`, or `yay -Syu sonik`. |
| `ERR_SHUTTING_DOWN` | Processing | The worker received `SIGINT` or `SIGTERM` before the request started or before it finished within `--shutdown-timeout-ms` | Resend the request to a running worker. |
| `ERR_DEPENDENCY_MISSING` | Environment | The `ffmpeg` or `fpcalc` binary was not found, or a configured store directory does not exist or is not writable (during `doctor`) | Install the missing tool (or set `--ffmpeg`/`--fpcalc`) and verify each `--store` parent directory exists and is writable. See [Install](../README.md#install). |
| `ERR_STORE_IO` | Storage | Store file read, marshal, atomic rename, or `doctor` readability/format check failed | Check that the `--store` directory is writable, has free space, and that existing store files match their expected `--store-format` without corruption. |
| `ERR_STORE_LOCKED` | Storage | The store lock was not acquired within `--lock-timeout-ms` | Check for another `sonik` process holding the store; raise `--lock-timeout-ms`. |
| `ERR_SIGNATURE_NOT_FOUND` | Storage | Signature ID is not present in the store | Get valid ids with `sonik list`. `remove` takes a signature `id`, not a label. |
| `ERR_ID_CONFLICT` | Storage | Expanded signature ID already exists in the store, collides across variants in one `register` call, or conflicts during `import --on-conflict fail` | Add `{variant}` or `{rand}` to `--id-pattern`, use `--on-conflict skip` for `import`, or remove the conflicting signature first. |

## Notes on Short Audio

- `analyze` does not raise `ERR_FINGERPRINT_TOO_SHORT`. When `fpcalc` returns `Empty fingerprint` or the informative frames are fewer than `--min-overlap` (for example, silent audio), the response is successful with `has_sufficient_fingerprint: false` and `top_match: null`.
- `register` does raise `ERR_FINGERPRINT_TOO_SHORT` for the same condition, because a reference that is too short cannot be matched later.

## Notes on `doctor` Precedence and Store Fields

`sonik doctor` does not create missing store files or parent directories. A non-existent store file (`exists: false`, `readable: false`, `signatures: 0`) does **not** raise an error when dependencies and directory writability pass. Each `stores[]` entry reports `format` (`json`, `jsonl`, or `sqlite`), `exists`, `readable` (`false` when missing, a directory, or invalid), `writable` (parent directory exists and accepts a temporary probe file), `signatures`, and `schema_version` (when applicable for `json` and `sqlite`).

When multiple checks fail, `doctor` reports the first applicable code in this order:

1. `ERR_DEPENDENCY_MISSING` when `ffmpeg` or `fpcalc` is missing from `PATH` / configured paths.
2. `ERR_DEPENDENCY_MISSING` when any store directory does not exist or is not writable.
3. `ERR_STORE_IO` when an existing store file is unreadable, corrupted, or does not match the configured format.
