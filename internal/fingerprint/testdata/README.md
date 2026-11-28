# Matcher Golden Fixtures

## Unit Fixture (`golden_cases.json`)

Committed deterministic `[]uint32` query/signature pairs generated with fixed seed `20261128` covering:
- `identical`
- `query_prefix`
- `leading_extra_frames_positive_offset`
- `late_query_negative_offset`
- `unrelated_random` (similarity in `[0.5, 0.7]`)
- `overlap_below_min_overlap` (`expected_scored: false`)

## Optional Corpus Integration (`SONIK_GOLDEN_DIR`)

When `SONIK_GOLDEN_DIR` is set in the environment, `TestGoldenDirIntegration` (in `internal/engine`) loads the directory and checks every `.ogg`, `.mp3`, `.wav`, `.flac`, `.m4a`, and `.opus` file against two user-supplied files inside `SONIK_GOLDEN_DIR`:

1. `golden-store.json`: a standard `sonik` v2 store containing registered reference signatures.
2. `golden-expected.json`: expected top matches per audio file relative path:

```json
{
  "tolerance": 0.0001,
  "files": {
    "sample.ogg": {
      "top_label": "alert-sample",
      "similarity": 0.9457,
      "offset_frames": 3,
      "overlap_frames": 19
    }
  }
}
```

If `SONIK_GOLDEN_DIR` is unset, `TestGoldenDirIntegration` is skipped via `t.Skip`.
