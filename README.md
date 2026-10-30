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

Opening a directory goes straight to the grid and starts scanning and
thumbnailing immediately — there is no prompt between the command and
the first picture. If no directory is given, the recent-directories
popup opens (or the path-input modal if the history is empty).

```text
rv [flags] <path>

Flags:
  --config <path>      use <path> instead of ~/.config/rv/config.json
  --theme <name>       use ~/.config/rv/themes/<name>.json and remember it
  --builtin-theme <name>  use the built-in theme <name> and remember it
  --clear-history      delete the last-directory history and exit
  --headless           run without TUI: scan and exit (for self-tests)
  --replay --script <f>  drive the real UI loop with a virtual TTY
                       and a script of keystrokes (for repro/debug)
  --help               this banner
```

`--help` lists every flag, the config path, and the log path.

## Key Bindings

One rule: when the keyboard has a dedicated key whose meaning matches
the action (Enter, Del, Space, Esc, arrows, Home/End, PgUp/PgDn, F1,
F5, F11), that key is used. Letters only where no such key exists —
lower case is the action, upper case a variant of the same action.
Every action has one key; the few aliases are listed in brackets.

| Key                | Action                                            |
|--------------------|---------------------------------------------------|
| arrows             | Move selection (page-flip at the page edge)       |
| `PgUp` / `PgDn`    | Previous / next page                              |
| `Home` / `End`     | First / last file                                 |
| `Enter`            | Open selected file                                |
| `F11` (`f`)        | Fullscreen HD preview                             |
| `Space`            | Open a random file and select it                  |
| `u`                | Start a new random round                          |
| `p`                | Recently drawn random files (popup)               |
| `P`                | Reopen the last random file                       |
| `Tab`              | Toggle grid / list view                           |
| `+` / `-` (`=`)    | Zoom in / out — bigger / smaller cells            |
| `[` / `]`          | Fewer / more columns                              |
| `{` / `}`          | Fewer / more rows                                 |
| `a`                | Toggle animated GIF previews                      |
| `i`                | Show / hide the key hint line (hidden at start)   |
| `v`                | Choose a colour theme (popup)                     |
| `/`                | Filter the file list                              |
| `o`                | Open another directory (path input)               |
| `O`                | Recent directories                                |
| `F5` (`r`)         | Rescan current directory                          |
| `n` / `N`          | Sort by name, ascending / descending              |
| `m` / `M`          | Sort by modification time, asc / desc             |
| `c` / `C`          | Sort by creation time, asc / desc                 |
| `s` / `S`          | Sort by size, asc / desc                          |
| `d` / `D`          | Root files first / subdirectory files first; the same key again turns grouping off |
| `z`                | Shuffle the list                                  |
| `Insert` (`t`)     | Mark / unmark the selected file, then move on     |
| `Del`              | Move marked files (or the selected one) to trash, with confirm |
| `Shift+Del`        | Delete marked files (or the selected one) permanently, with confirm |
| `F1`               | Toggle the shortcut overlay                       |
| `Esc`              | Clear marks, then an active filter / close a modal |
| `q`, `Ctrl+C`      | Quit (`Ctrl+C` works even if the UI is stuck)     |

Random open draws from the current (filtered) view, by default videos
only (`random_pool`). Within a directory no file is drawn twice until
every eligible file has been drawn; then a new round starts on its own,
or earlier with `u`. The last `random_history_len` draws are kept for
the session: `p` lists them (arrows select, `Enter` opens), `P`
reopens the newest.

Folder grouping (`d` / `D`) puts files of the scanned directory before or
after its subdirectories; each subdirectory forms its own block, blocks
are ordered by path, and the active sort applies inside every block.
With `folder_separators` on (the default), every block starts on a new
grid row with the folder name in the row's top border line, and the
list shows a header line before each block.

Creation time is the file system's birth time (statx); where the file
system does not record one, the modification time is used. In the grid, files from a
subdirectory get a frame in that folder's colour (stable per path);
files in the scanned directory itself have none. The text-only grid
(terminals without kitty graphics) shows the file name in that colour
instead.

The filter matches file names. Prefixed with `//` it matches the
subdirectory path instead: `//holiday` keeps every file below a folder
whose relative path contains `holiday`.

Marked files show a `●` in the theme's `done` colour before their name and are counted in the
header; marks are dropped when another directory is opened.

`Esc` never quits — it only clears marks, a filter, or closes a modal.

In the delete confirmation, `Enter`/`y` confirms and `Esc`/`n` cancels.
In the fullscreen preview, `Esc`/`F11` closes and `←`/`→` step through
the list.

The shortcut overlay (`F1`) scrolls with the arrow keys, `PgUp`/`PgDn`
and `Home`/`End` when it is taller than the terminal; any other key
closes it.

In the theme popup (`v`), the arrows select a theme and preview it
live, `Enter` keeps and saves it, `Esc` restores the previous one.

In the recent-directories popup (`O` / app start):

| Key         | Action                                             |
|-------------|----------------------------------------------------|
| `Del`       | Remove the highlighted entry                       |
| `Shift+Del` | Clear the whole history (asks for `y/N` confirm)   |
| `o`         | Enter a path instead                               |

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

The rule the pipeline is built around: **a file whose thumbnail has
been computed is never drawn as a black cell again.** Every visible
cell asks the pool for the best encoding it currently has and draws it
at once; better encodings replace it in place under the same kitty
image id.

1. **Scan** the directory recursively. `max_cpu_percent` scales the
   number of concurrent directory readers (there are no throttling
   sleeps — a walk is I/O-bound). The scan always collects the whole
   directory; the filter is applied in memory afterwards, so changing
   or clearing it later is instant and never re-walks the disk. A
   previous file list (disk cache or earlier scan) stays on screen with
   its thumbnails while the fresh walk runs.
2. **Sub-bucket thumbnails** (240 px) for every visible cell at the
   highest priority — the screen fills within a few hundred
   milliseconds even on a cold cache.
3. **Optimal-bucket thumbnails** (picked from the cell's pixel size)
   upgrade the visible window once wave 1 drains.
4. **Bucket derivation.** A thumbnail bucket that does not exist yet is
   produced by rescaling a *larger* existing thumbnail of the same file
   (one JPEG decode plus an area-average downscale) instead of seeking
   and decoding the video again. A zoom change therefore costs tens of
   milliseconds per file rather than hundreds, and never touches ffmpeg.
   Logged as `thumb_derived`.
5. **Background-cache pass** (after `scan_done`):
   - Phase 1: sub-bucket thumb for every file in the directory.
   - Phase 1b: display-quality thumb at the current zoom bucket for
     every file — page flips to never-visited pages never wait on
     ffmpeg.
   - Phase 2: lo then hi GIF for every video at the grid bucket, if
     `gif_enabled`.
   All in the look-ahead priority lane, so the visible window always
   wins. The pass uses back-pressure rather than pacing sleeps.
6. **Animation upgrade** when the gif lands in cache, again sharing the
   kitty image id with the still — no black gap. Only the cell under
   the cursor animates.

Kitty animation bundles are not pre-encoded: only the cursor cell
animates, the encode takes tens of milliseconds once the gif is on
disk, and a bundle holds every frame in memory.

## Rendering

Tiles are **pre-scaled to the cell box they will occupy** before being
compressed, and transmitted without an alpha channel (kitty `f=24`,
zlib at BestSpeed). That is the single biggest lever in the whole
pipeline: a 640x960 cache thumbnail costs ~2.4 MB as a kitty payload,
the same still scaled to the cell box it actually fills costs ~0.3 MB.
Pixels are also no longer scaled by the terminal, so thumbnails keep
their aspect ratio instead of being stretched to the cell.

Pixel data is transmitted (`a=t`) and displayed by a separate placement
(`a=p`), and a cell is re-transmitted whenever the layout changes
(zoom, page flip, modal round-trip). rv deliberately does **not**
assume the terminal keeps image data that has no placement left —
ghostty frees it, which used to turn the whole grid black after closing
a modal or changing the grid size, with only the cursor cell (whose
animation re-transmits every frame) surviving. A pre-scaled tile is
small enough that re-sending it is cheaper than the bookkeeping needed
to avoid it.

When an encoding for the current cell box does not exist yet, the pool
returns the most recent encoding of the same file from any zoom level
and the renderer fits it into the new box. That is what makes a zoom
change free of black cells: the picture is right immediately, just
softer, until the correctly sized encode lands.

## Configuration

`~/.config/rv/config.json` (`$XDG_CONFIG_HOME/rv` when set) is created
on first run with sensible defaults and forward-migrated when the binary
upgrades. The recent-directories history (`last_dirs.json`) and user
themes (`themes/`) live in the same directory.

| Field                | Default | Meaning                                        |
|----------------------|---------|------------------------------------------------|
| `video_extensions`   | mp4 mkv avi mov wmv flv webm | which extensions count as video |
| `image_extensions`   | jpg jpeg png bmp webp gif tiff | which extensions count as image |
| `max_cpu_percent`    | 50      | scales the number of scan walkers (ffmpeg / encoder pools are sized from the core count) |
| `grid_zoom`          | 6       | (legacy; cell height now driven by `gridRows`) |
| `max_last_dirs`      | 10      | recent-directories history length              |
| `first_preview_w`    | 240     | width of the fast first-paint thumbnail — worth keeping small: on a cold cache the first tile appeared after 234 ms with this wave and 765 ms without it, because ffmpeg's scale filter dominates |
| `gif_enabled`        | true    | toggles GIF preview generation entirely        |
| `gif_max_frames`     | 5       | frames in the lo gif (fast first paint)        |
| `gif_hi_enabled`     | true    | also generate a smoother hi gif as upgrade     |
| `gif_max_frames_hi`  | 10      | frames in the hi gif (in-place upgrade)        |
| `color_subdir_names` | false   | tint list-view names with their subdirectory's colour |
| `random_pool`        | videos  | what `Space` draws from: `videos`, `images` or `all` |
| `random_history_len` | 20      | random draws kept for `p` / `P` (session only) |
| `folder_separators`  | true    | folder name separators between blocks while grouping (`d`/`D`) is on |
| `startup_dir`        | picker  | start without a directory argument: `picker` (recent-directories list), `last` (most recent directory) or an absolute path |
| `sort_mode`, `group_mode`, `view`, `grid_cols`, `grid_rows`, `show_footer` | – | view state, written by rv whenever a sort key, `d`/`D`, `Tab`, `+ - [ ] { }` or `i` change it |
| `theme`, `theme_builtin` | default, true | colour theme: the built-in theme of that name, or `themes/<name>.json` when `theme_builtin` is false; written by `v`, `--theme` and `--builtin-theme` |
| `thumb_cache_gb`     | 2       | total .jpg cache cap (oldest mtime evicted)    |
| `gif_cache_gb`       | 5       | total .gif cache cap                           |

`a` toggles `gif_enabled` and saves it, like the other view keys: the
next start shows the same sort, grouping, view, grid size, key hint
line and GIF setting. `rv <dir>` always opens `<dir>`, whatever
`startup_dir` says.

## Themes

A theme sets six role colours and the subdirectory palette. Built in
(never stored as files): `default`, `catppuccin-mocha`, `gruvbox-dark`,
`nord`, `solarized-dark`. A user theme is a JSON file in
`~/.config/rv/themes/<name>.json`:

```json
{
  "accent":    "#ffff00",
  "secondary": "#00ffff",
  "muted":     "#8a8a8a",
  "error":     "#ff00ff",
  "done":      "#00ff00",
  "pending":   "#ff0000",
  "folders":   ["#00afff", "#00ff00", "#ff8700", "#af87ff",
                "#00ffff", "#d78700", "#87ff87", "#87d7ff"]
}
```

| Field       | Used for                                   |
|-------------|--------------------------------------------|
| `accent`    | frames, selection, highlights              |
| `secondary` | section headings, footer                   |
| `muted`     | hints, paths                               |
| `error`     | errors, delete confirm                     |
| `done`      | marks, status LED finished                 |
| `pending`   | status LED not started                     |
| `folders`   | subdirectory frames and names, any number  |

Colours are `#rrggbb` and need a truecolor terminal. A missing or
invalid field keeps the `default` value and is logged as
`theme_field_invalid`; an unreadable theme falls back to `default`
entirely. A file may share its name with a built-in theme; the popup
lists both, the built-in one marked `(INT)`.

## Cache

All generated thumbnails and GIFs live in `~/.cache/rv/thumbs/`
(`$XDG_CACHE_HOME/rv` when set). Names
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
`scan_walk_done`, `scan_done`, `scan_done_received`, `first_tile`,
`bgcache_start`, `bgcache_done`, `thumb_derived`, `gif_generated`, `anim_encoded`,
`loop_heartbeat`, `browse_key`, `resize_event`, `layout_change`,
`random_round_reset`, `view_prefs_saved`, `theme_loaded`, `theme_field_invalid`,
`theme_selected`, `app_exit_normal`, `app_exit_crash`.

`first_tile` carries the metric this project exists to minimise: the
delay in milliseconds between app start and the first thumbnail
reaching the terminal.

```bash
grep first_tile /tmp/randomvideo.log
```

`scripts/bench-first-tile.sh [dir] [runs]` measures it on a cold and a
warm cache through the replay harness; results are kept in
`docs/benchmarks.md`.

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
key space
key esc
quit
```

Every keystroke + every layout change is logged, so live UI bugs can
be reproduced and pinned down off the user's machine.

Set `RV_REPLAY_OUT=<file>` to capture the rendered byte stream instead
of discarding it. That is the only way to check what the renderer
actually emitted without a terminal to look at — e.g. counting the
`a=t` transmissions after a modal closes to prove that every visible
cell really was re-sent:

```bash
RV_REPLAY_OUT=/tmp/rv.out rv --replay --script s.txt /path/to/dir
grep -c $'\x1b_Ga=t' /tmp/rv.out
```

## Dependencies

- `ffmpeg` + `ffprobe` for thumbnail and GIF generation.
- `go` 1.25+ for building.

## License

MIT
