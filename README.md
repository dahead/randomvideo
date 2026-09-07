# Random Video

A fast, terminal-based browser for huge image and video directories. Inline
HD previews via the kitty graphics protocol; progressive thumbnail
quality; animated GIF previews for video files; everything cached on
disk and warmed in the background so the UI never blocks.

Linux only.

## Installation

```bash
./scripts/deploy.sh                              # → ~/.local/bin/rv
DEST=/usr/local/bin sudo ./scripts/deploy.sh     # system-wide
```

`scripts/build-linux.sh` produces a stripped Linux/amd64 binary in
`dist/linux-amd64/rv`; `scripts/deploy.sh` builds and installs it.

`deploy.sh` also installs a desktop entry so `rv` is findable in the
desktop application search. Its location derives from `DEST`
(`~/.local/bin` → `~/.local/share/applications`, `/usr/local/bin` →
`/usr/local/share/applications`); override with `DESKTOP_DIR`. The entry
uses `Terminal=true`, so it starts in your default terminal — that
terminal needs kitty graphics support for inline previews.

`ffmpeg` and `ffprobe` must be on PATH for thumbnail and GIF
generation.

## Terminal Support

Inline images use the kitty graphics protocol. Confirmed:

- kitty / ghostty (full grid + animation)
- wezterm
- foot
- Konsole 25.04+ (untested but documented as kitty-capable)
- iTerm2 (iTerm inline images, static only)

Detection is **protocol-based**, not env-var based: the app sends a
1×1 query image and waits for the `OK` reply. Works through tmux
passthrough, sudo, and ssh as long as the receiving terminal answers.

Alacritty has no inline-image protocol; the app falls back to text-only
tiles in the grid view.

## Usage

```bash
rv /path/to/media
```

If no directory is given, the recent-directories popup opens (or the
path-input modal if the history is empty).

```text
rv [flags] <path>

Flags:
  --config <path>      use <path> instead of ~/.rv_cache/config.json
  --clear-history      delete the last-directory history and exit
  --headless           run without TUI: scan and exit (for self-tests)
  --replay --script <f>  drive the real UI loop with a virtual TTY
                       and a script of keystrokes (for repro/debug)
  --help               this banner
```

`--help` lists every flag, the config path, and the log path.

## Key Bindings

All shortcuts are F-keys, modifier+arrow combinations or
`Enter`/`Esc`/`Tab`/`Del`. No plain letters or symbols — leaves the
input fields free for typing the filter / path text.

| Key                  | Action                                            |
|----------------------|---------------------------------------------------|
| `Enter`              | Open selected file                                |
| `Esc`                | Back to filter / close modal                      |
| `Ctrl+C`             | Quit (always works, even if the UI is stuck)     |
| `/`                  | Open the filter prompt (same as F4)              |
| `Tab`                | Toggle list / grid                                |
| Arrows               | Navigate (page-flip at the page edge in grid)    |
| `PgUp` / `PgDn`      | One full page                                    |
| `Home` / `End`       | First / last page                                |
| `Del`                | Move file to trash (with confirm)                |
| `Shift+Del`          | Delete file permanently (with confirm)           |
| `F1`                 | Toggle keyboard-shortcut overlay                 |
| `F2`                 | Grid zoom OUT (smaller cells)                    |
| `F3`                 | Open a different directory                       |
| `F4`                 | Re-enter the filter prompt                       |
| `F5`                 | Rescan current directory                         |
| `F6`                 | Toggle GIF generation on / off                   |
| `F7`                 | Recent directories                               |
| `F8`                 | HD preview of selection                          |
| `F9`                 | Open a random file                               |
| `F10`                | Shuffle file list                                |
| `F11`                | Cycle sort: name asc / desc, modified asc / desc |
| `F12`                | Grid zoom IN (bigger cells)                      |
| `Shift+Left/Right`   | Grid columns -1 / +1                             |
| `Shift+Up/Down`      | Grid rows -1 / +1                                |

In the recent-directories popup (`F7` / app start):

| Key | Action                                             |
|-----|----------------------------------------------------|
| `x` | Remove the highlighted entry                       |
| `X` | Clear the whole history (asks for `y/N` confirm)   |

## Top-right LEDs

Three coloured dots in the top-right corner show pipeline state for
the **whole current directory**, not just the visible cells:

- **Scan** — red = no scan run, yellow = scan in progress, green = done
- **Thumb** — at least one cached thumbnail per file in the directory
- **GIF** — at least one cached gif per video in the directory

`yellow` either means work is queued/running OR coverage is still
partial (some files have no cached representation yet). `green` only
appears when nothing is queued AND every source file is covered.

## Progress counters

While the pipeline works, a strip of `done/total` counters sits just
above the footer, in fixed order:

1. 240 px fast thumbnails (per file)
2. display-quality thumbnails at the current zoom (per file)
3. lo GIF previews (per video)
4. hi GIF previews (per video)

Only stages the current config actually runs get a counter: counter 2
is absent when the zoom bucket equals the 240 px bucket, 3 and 4 are
absent without videos or with `gif_enabled` off, and 4 additionally
requires `gif_hi_enabled` with `gif_max_frames_hi` different from
`gif_max_frames` (equal values collapse the two GIF stages into one).
Each counter counts unique source files covered against the directory
total, coloured red (not started) or yellow (in progress), and
disappears as soon as its stage completes; with nothing left to do the
strip is gone entirely. Cache files already on disk count as covered,
so restarting on a fully cached directory shows no strip at all.
During a scan the strip shows `indexing <path> N found` instead.

## Pipeline Behaviour

1. **Scan** the directory recursively (4 walkers, throttled to
   `max_cpu_percent`). The scan always collects the whole directory;
   the filter is applied in memory afterwards, so changing or clearing
   the filter later is instant and never re-walks the disk.
2. **Sub-bucket thumbnails** (240 px) for every visible cell at
   highest priority — the screen fills with low-quality stills within
   a second.
3. **Optimal-bucket thumbnails** (auto from cell pixel size) for the
   visible window upgrade once wave 1 drains. Same kitty image-id, so
   the swap is in-place — no flicker.
4. **Background-cache pass** (after `scan_done`):
   - Phase 1: sub-bucket thumb for every file in the directory.
   - Phase 1b: display-quality thumb (current zoom bucket) for every
     file — page flips to never-visited pages never wait on ffmpeg.
   - Phase 2: lo then hi GIF for every video at the grid bucket, if
     `gif_enabled`.
   - Phase 3: kitty animation bundles (lo + hi) pre-encoded for every
     video at the live grid geometry — moving the cursor onto a video
     never triggers encode work.
   All at the look-ahead priority lane so the visible window always
   wins.
5. **Animation upgrade** when the gif lands in cache, again sharing
   the kitty image-id with the still — no black gap.

## Transmit-once rendering

Every tile's pixels are uploaded to the terminal exactly once (kitty
`a=t`); drawing a cell afterwards is a ~30-byte placement command
(`a=p`) served from the terminal's own image storage. Page flips,
filter changes and modal round-trips only delete placements (`d=a`) and
re-place — nothing is re-transmitted, nothing is re-decoded, and the
grid appears at once instead of thumbnail-by-thumbnail. Re-entering the
filter and confirming an unchanged filter redraws nothing at all. The
terminal keeps at most ~512 images resident; the oldest are freed
(`d=I`) as new ones are transmitted.

## Configuration

`~/.rv_cache/config.json` is created on first run with sensible
defaults and forward-migrated when the binary upgrades.

| Field                | Default | Meaning                                        |
|----------------------|---------|------------------------------------------------|
| `video_extensions`   | mp4 mkv avi mov wmv flv webm | which extensions count as video |
| `image_extensions`   | jpg jpeg png bmp webp gif tiff | which extensions count as image |
| `max_cpu_percent`    | 50      | caps scan + ffmpeg + encoder workers           |
| `grid_zoom`          | 6       | (legacy; cell height now driven by `gridRows`) |
| `max_last_dirs`      | 10      | recent-directories history length              |
| `first_preview_w`    | 240     | width of the fast first-paint thumbnail        |
| `gif_enabled`        | true    | toggles GIF preview generation entirely        |
| `gif_max_frames`     | 5       | frames in the lo gif (fast first paint)        |
| `gif_hi_enabled`     | true    | also generate a smoother hi gif as upgrade     |
| `gif_max_frames_hi`  | 10      | frames in the hi gif (in-place upgrade)        |
| `thumb_cache_gb`     | 2       | total .jpg cache cap (oldest mtime evicted)    |
| `gif_cache_gb`       | 5       | total .gif cache cap                           |

`F6` toggles `gif_enabled` at runtime (in-memory only; persist via
`config.json` for permanence).

## Cache

All generated thumbnails and GIFs live in `~/.rv_cache/thumbs/`. Names
are hashes of (filepath, bucket-width) so multiple zoom levels coexist
without collision. A background goroutine in the pool runs
`cache.EnforceLimits` every 30 s and trims the oldest files past the
configured caps. Safe to delete the directory at any time; missing
files are regenerated on demand.

## Logs

NDJSON to `/tmp/randomvideo.log` (override via env `RV_LOG`). Inspect
a session with:

```bash
jq -c . /tmp/randomvideo.log
grep -E "scan_done|hd_detect|loop_heartbeat" /tmp/randomvideo.log
```

Lifecycle events: `app_start`, `hd_detect`, `scan_walk_start`,
`scan_walk_done`, `scan_done`, `scan_done_received`, `bgcache_start`,
`bgcache_done`, `gif_generated`, `anim_encoded`, `loop_heartbeat`,
`browse_key`, `resize_event`, `layout_change`, `app_exit_normal`,
`app_exit_crash`.

## Replay

```bash
rv --replay --script myscript.txt /path/to/dir
```

Runs the real UI loop with a virtual TTY and a scriptable keystream:

```text
wait 500ms
text alexis
key enter
wait 5s
key f4
key esc
quit
```

Every keystroke + every layout change is logged, so live UI bugs can
be reproduced and pinned down off the user's machine.

## Dependencies

- `ffmpeg` + `ffprobe` for thumbnail and GIF generation.
- `go` 1.25+ for building.

## License

MIT
