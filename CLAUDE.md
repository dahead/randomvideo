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
  central `App` state (modes: filter/browse/grid/modals), `keys.go` /
  `mouse.go` translate input, `render.go` (the largest file) draws list and
  grid views, `actions.go` performs file operations, `hd.go` the F8 HD
  preview.
- **`internal/genqueue`** — the heart of the pipeline. A two-stage worker
  pool (ffmpeg stage → kitty-encode stage), each stage with four strict
  priority queues: visible stills > look-ahead stills > visible GIFs >
  look-ahead GIFs. Encoded kitty escape strings live in bounded LRU caches
  owned by the pool; the renderer only reads through `KittyTile`/`KittyAnim`
  (cache lookup + background encode on miss) and never encodes itself.
- **`internal/hd`** — kitty / iTerm2 / sixel inline-image encoding, including
  kitty animation frames. Terminal capability detection is protocol-based
  (send a 1×1 query image, wait for the reply), not env-var based.
- **`internal/thumb`** — shells out to ffmpeg/ffprobe to produce JPEG stills
  and GIF previews.
- **`internal/cache`** — disk cache in `~/.rv_cache/thumbs/`; file names are
  hashes of (filepath, bucket-width). `EnforceLimits` trims to the configured
  GB caps by oldest mtime. Safe to delete at any time.
- **`internal/scan`** — recursive directory walk (4 walkers, throttled to
  `max_cpu_percent`).
- **`internal/term`** — raw mode, alt screen, escape-sequence input parsing,
  cell-size measurement. `Restore()` must run before exit.
- **`internal/config`** — `~/.rv_cache/config.json`, created with defaults
  and forward-migrated on upgrade; also the recent-directories history.

Progressive rendering contract (why the priority queues exist): visible
cells first get a fast 240 px still, then an in-place upgrade to the
optimal bucket, then (for videos) an in-place GIF animation upgrade — all
three share the same kitty image id so swaps never flicker or go black.

## Conventions

- Key bindings are F-keys, modifier+arrows, and Enter/Esc/Tab/Del only —
  plain letters/symbols are reserved for the filter and path input fields.
- README.md documents flags, config fields, key bindings, and log events;
  update it when changing any of those.
