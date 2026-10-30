# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

`rv` (randomvideo) — a Linux-only terminal browser for large image/video
directories with inline HD previews via the kitty graphics protocol,
progressive thumbnail quality, and animated GIF previews for videos.
Plain Go, no TUI framework; the terminal layer is hand-rolled.
`ffmpeg` and `ffprobe` must be on PATH at runtime.

## Commands

```bash
go build .                                   # plain build
./scripts/build-linux.sh                     # stripped release binary → dist/linux-amd64/rv
./scripts/deploy.sh                          # build + install to ~/.local/bin/rv
./scripts/bench-first-tile.sh [dir] [runs]   # first_tile cold / warm median → docs/benchmarks.md
go test ./...                                # all tests (currently internal/hd, internal/term)
go test ./internal/term -run TestName -v     # single test
go vet ./...
```

## Verifying changes without a real terminal

The TUI cannot be driven interactively from here. Use the built-in harnesses:

```bash
rv --headless [--filter s] [--wait-cache] <dir>   # scan (+ optionally drain the encoder pool), exit
rv --replay --script s.txt <dir>                  # real UI loop on a virtual TTY, scripted keystrokes
```

Replay scripts use `wait 500ms` / `text abc` / `key enter` / `quit` lines —
this is the tool for reproducing live UI bugs.

Everything logs NDJSON to `/tmp/randomvideo.log` (override with env `RV_LOG`).
Reading that log is the primary debugging method: lifecycle events like
`app_start`, `hd_detect`, `scan_done`, `bgcache_done`, `gif_generated`,
`loop_heartbeat`, `browse_key`, `layout_change` are stable names — grep for
them. Keep field names stable when touching logging.

## Architecture

Single binary; `main.go` parses flags and dispatches to one of three entry
points in `internal/app`: `Run` (TUI), `RunHeadless`, `RunReplay`.

- **`internal/app`** — UI state machine and event loop. `state.go` holds the
  central `App` state (modes: filter/browse/grid/modals); `keymap.go` is
  the single key → action table, `keys.go` dispatches it, `nav.go` moves
  the cursor, `mouse.go` handles the wheel. Drawing: `render.go` (frame,
  styles, status), `render_grid.go`, `render_list.go`, `render_modals.go`,
  `overlay.go` (help), `layout.go` (grid slots / list lines incl. folder
  separators), `schedule.go` (visible / look-ahead encode requests).
  `app.go` runs the loop, `scanflow.go` scan + disk cache + background
  pass, `actions.go` file operations, `random.go`, `marks.go`,
  `prefs.go` (persisted view state), `hd.go` the fullscreen preview.
- **`internal/genqueue`** — the heart of the pipeline (`genqueue.go` pool
  and counters, `ffstage.go` ffmpeg stage, `encstage.go` kitty encode
  stage, `lru.go`). A two-stage worker
  pool (ffmpeg stage → kitty-encode stage), each stage with four strict
  priority queues: visible stills > look-ahead stills > visible GIFs >
  look-ahead GIFs. Encoded kitty escape strings live in bounded LRU caches
  owned by the pool; the renderer only reads through `BestTile`/`KittyAnim`
  (cache lookup + background encode on miss) and never encodes itself.
  `BestTile` is the never-black contract: it falls back to the most
  recent encoding of the same file from any zoom level when the current
  cell box has none yet.
- **`internal/hd`** — kitty / iTerm2 / sixel inline-image encoding, including
  kitty animation frames. Terminal capability detection is protocol-based
  (send a 1×1 query image, wait for the reply), not env-var based.
- **`internal/thumb`** — shells out to ffmpeg/ffprobe to produce JPEG stills
  and GIF previews. A missing bucket is derived by rescaling a larger
  existing thumbnail (`derive.go`) instead of re-decoding the video, and
  durations are probed once per (path, size, mtime) rather than once per
  bucket and gif stage.
- **`internal/cache`** — disk cache in `~/.cache/rv/thumbs/`; file names are
  hashes of (filepath, bucket-width). `EnforceLimits` trims to the configured
  GB caps by oldest mtime. Safe to delete at any time.
- **`internal/scan`** — recursive directory walk (4 walkers, throttled to
  `max_cpu_percent`).
- **`internal/term`** — raw mode, alt screen, escape-sequence input parsing,
  cell-size measurement. `Restore()` must run before exit.
- **`internal/theme`** — built-in colour themes and user themes from
  `~/.config/rv/themes/*.json`; `internal/app/theme.go` applies them to
  the renderer's colour variables and runs the `v` popup.
- **`internal/config`** — `~/.config/rv/config.json`, created with defaults
  and forward-migrated on upgrade; also the recent-directories history.

Progressive rendering contract (why the priority queues exist): visible
cells first get a fast 240 px still, then an in-place upgrade to the
optimal bucket, then (for videos) an in-place GIF animation upgrade — all
three share the same kitty image id so swaps never flicker or go black.

Tiles are pre-scaled to the cell box before compression and sent as RGB
(`f=24`, zlib BestSpeed): a full-resolution payload costs ~2.4 MB, the
same still scaled to its cell box ~0.3 MB. Data is transmitted (`a=t`)
and placed (`a=p`) separately, and cells are re-transmitted on every
layout change — never assume the terminal keeps unplaced image data,
ghostty frees it. `first_tile` in the log measures start → first
thumbnail on screen.

## Conventions

- Key bindings follow the scheme in `docs/roadmap.md` (user decision,
  2026-10-30): a dedicated key whose meaning matches the action wins
  (Enter, Del, Space, Esc, arrows, Home/End, PgUp/PgDn, F1, F5, F11);
  letters only where no such key exists, lower case = action, upper
  case = variant of the same action. No Ctrl/Alt except `Ctrl+c` and
  `Shift+Del`. One key per action; aliases only via the alias table in
  code. Plain letters are safe in browse mode because every text field
  (filter, path) is a modal input with its own key handler.
- README.md documents flags, config fields, key bindings, and log events;
  update it when changing any of those.

## Product goals (stated by the user, 2026-09-12)

rv exists to show a directory's thumbnails **as fast as possible**; the
technical means are irrelevant. Opening a new directory must have the
smallest delay achievable.

- The user must never see black tiles, and **under no circumstance** for a
  file whose thumbnail has already been computed. Whatever resolution exists
  is displayed immediately and upgraded in place: small still → detailed
  still → GIF.
- Grid presentation (panel, grid, custom elements) and the visual treatment
  of the selection are the implementer's choice. Requirements: a clean,
  scalable, zoomable TUI and an unmistakable selection marker.
- Standing authority to change whatever is necessary — rendering pipeline,
  threading, parallelism, new workers — and to audit the code for maximum
  performance.
- Key bindings: superseded on 2026-10-30 by the scheme under Conventions.
