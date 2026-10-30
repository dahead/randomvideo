# Benchmarks

## first_tile

`first_tile` is the delay from app start to the first thumbnail written
to the terminal — the number rv exists to minimise.

Script: `scripts/bench-first-tile.sh [dir] [runs]`. Each run opens the
directory through the replay harness with its own `HOME`: the first
open is the cold cache (no thumbnails on disk), the second open of the
same `HOME` is the warm cache. The median over `runs` is reported.

Limits of the method:

- Replay writes the terminal stream to `/dev/null`, so the terminal's
  decode and paint time is not included.
- The generated set is 120 copies of one 5 s 640×360 test video; real
  directories with large or slow-to-seek files cost more on a cold
  cache.
- The `from_cache` field of `first_tile` is `quality >= QSub`, not
  "came from the disk cache": a cold run reports `from_cache: true`
  with `quality: 2` (freshly generated first-paint tile), a warm run
  `quality: 3` (optimal bucket read from the cache).

### 2026-10-30, commit 60c06fb

AMD Ryzen 7 5800X3D (16 threads), generated set (120 videos), 5 runs.

| Cache | Runs (ms)            | Median |
|-------|----------------------|--------|
| cold  | 207 205 213 202 269  | 207 ms |
| warm  | 17 77 18 52 76       | 52 ms  |
