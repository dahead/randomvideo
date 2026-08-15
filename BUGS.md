# Bug log

Closed and currently-open bugs reported during the post-Stage-7
refactor. Newest first; `commit` column is the fix.

## Open

| # | Bug | Status / Workaround |
|---|-----|---------------------|
| O1 | **Idle re-encode at higher quality** is missing. After the user has scrolled past a cell once, its sub-bucket still stays on screen until the user revisits or scrolls — there's no idle background pass that walks the directory and pushes every cell up the quality ladder. | DoD-relevant; tracked in `TODO.md`. |
| O2 | **Konsole 25.04+ kitty-graphics path** never actually verified live. | The detect query reaches the terminal; no smoke test exists. |
| O3 | **Cyberpunk look on the grid cells** itself is missing — borders / selected-cell invert / double-line frame. | Visual polish only. |
| O4 | **`grid_zoom` config field** is no longer read by the renderer (cell height derives from `grid_rows`). Field still parsed for backwards compat. | Documented; cleanup planned. |
| O5 | **`openManager()`** is orphan code (F6 took its slot for GIF toggle). | No user-visible effect; cleanup or re-expose via overlay TBD. |
| O6 | **No unit tests** for pool dedup, pool priority order, cache eviction, emittedCells ladder. | APC parser has 4 regression tests; rest is replay-covered only. |
| O7 | **Viewport-switch leaves stale jobs in the queue.** When the user scrolls, the old viewport's `PriVisible` jobs are still queued ahead of the new viewport's jobs (FIFO inside Q0/Q1). The new viewport waits for ~80 stale jobs to drain before its own thumbs come on. | Workaround: the new sub-bucket thumbnails for the new viewport eventually land. Future fix would tag jobs with a viewport-version and drop stale entries when a worker pops them. |
| O8 | **Hi gif sits behind lo gif of NEW viewport after a scroll.** Hi (10-frame) is queued at PriVisible like lo (5-frame); a scroll enqueues new lo+hi for the new cells, but the previous viewport's hi jobs (still PriVisible, still in Q1 FIFO) drain first. Net effect: new viewport sees lo immediately, hi takes longer than it should after scroll. | Same root cause as O7. The DoD-correct fix is per-viewport job tagging in the pool, not a separate priority. |

## Closed

| # | Bug | Fix commit |
|---|-----|------------|
| C1 | Indicator off-by-one — third LED dot was off the screen edge | `5585462` |
| C2 | LEDs grün ohne Inhalt: `Done > 0` statt `Inflight == 0 && Done > 0` | (Pre-`5585462`) |
| C3 | Header shows `4x` statically; `Ctrl+=` had no effect | `91370a2` |
| C4 | Grid columns and rows could not be tuned independently | `91370a2` (Shift+L/R, Shift+U/D) |
| C5 | Initial flicker — auto-allocated kitty image IDs stacked placements | `5585462` (path-stable image IDs) |
| C6 | Grid zoom changing on its own (1x1 → 2x2 → 1x1, no keypress) — kitty graphics responses parsed as `=` keystrokes | `5d69cfe` (parser learns APC/OSC/DCS) |
| C7 | Thumb went black while GIF transcoded — tile + anim had different kitty IDs, kitty stacked them | `df85267` (shared image id from source path) |
| C8 | Hotkey conflicts with terminal font-zoom (`Ctrl++`, `Ctrl+-`) | `5d69cfe` (zoom moved to F2 / F12) |
| C9 | Overlay was painted under thumbnails — `KittyDeleteAll` only cleared placements, not image storage | `5e25ea5` (`d=A` modifier) |
| C10 | Indicator semantics vermischte Thumb + Anim into one `ENC` LED | `3ac5b1e` (per-kind counters) |
| C11 | GIF size was unbounded — `-fs` flag is ignored by the GIF encoder | `3ac5b1e` (per-file limit dropped, disk cache cap added) |
| C12 | Activity strip overdrew old text and used a yellow accent | `3ac5b1e` (`ESC[2K` clear + dim grey + spacer row) |
| C13 | Identity strip "<<NCPD>> // RANDOMVIDEO // [STATE]" was redundant with LEDs | `3ac5b1e` (removed) |
| C14 | Disk cache had no cap | `3ac5b1e` (cfg.ThumbCacheGB / GifCacheGB, 30 s eviction goroutine) |
| C15 | No quality progression — single fixed bucket from the start | `7f608df` (sub → optimal → animation ladder) |
| C16 | No `--help`, no `--config`, no `--clear-history` | `5e25ea5` |
| C17 | LED indicators tracked only the visible+ahead window, not the directory | `3cd9658` (per-source counters in pool, background cache pass schedules entire directory) |
| C18 | Grid navigation scrolled row-by-row → re-emit + flicker on every move | `3cd9658` (true paged navigation) |
| C19 | New config fields read as zero on upgrade (e.g. `gif_enabled` was `false` after schema bump) | `3cd9658` (forward-migration: re-decode raw JSON to detect missing keys) |
| C34 | Viewport gifs were drained AFTER look-ahead thumbs because the pool's queue order was kind-major (Thumb-Vis > Thumb-Ahead > Gif-Vis > Gif-Ahead). DoD requires viewport-major: viewport-thumbs > viewport-gifs > ahead-thumbs > ahead-gifs. | `93c3e98` (`ffQueueIdx`/`encQueueIdx` now key on pri first, kind second; `scheduleVisibleAndAhead` schedules viewport optimal+gif at PriVisible) |
| C35 | Recent-directories modal looked like a broken text-input when only one entry existed (no list affordance, subtle cursor highlight). Up/Down had no visible effect even with multiple entries. | `93c3e98` (numbered-list rendering with full-row reverse-video highlight on the selected entry; empty-history case routes straight to the path-input modal with a hint instead of opening an empty list) |
| C36 | Inner emit loop scheduled viewport-cell encodes at PriAhead, not PriVisible. They landed in Q2/Q3 of the encoder pool and waited behind every background encode — viewport gif animations effectively never appeared even after the LEDs turned green for the directory. | (next commit) (all cell probes in renderGridHD's emit loop now use PriVisible) |
| C37 | Filter and Path-Input modals re-rendered the underlying grid as a backdrop, leaving kitty thumbnails on the image layer above the modal card. Same root cause as the original overlay bug, fixed for History+Overlay before, missed here. | `fcef590` (renderSearch + renderDirInput now KittyDeleteAll + plain backdrop, like renderHistory / renderOverlay) |
| C38 | Kitty animation only played briefly after resize then froze on the first frame. Cause was the bogus `v=0` parameter on the `a=a` control — `v` is not a documented key for the animate command and made several kitty implementations silently drop the entire start command. The original `s=3` was correct (per kitty docs: 1=stopped, 2=one cycle, 3=loop forever) — my first attempted fix mistakenly switched to `s=0` which is undefined and made ghostty show the first frame and stop. Final form is `c=0,s=3`: explicit infinite loop count + state=loop. | `9e310a9` (initial — `s=0`, broke ghostty), `(this commit)` (correct: `c=0,s=3`, no `v=`); regression test asserts both the loop opcode AND the absence of `v=` |
| C39 | Viewport gif animations never appeared even though the LEDs went green and ~1700 anim encodes were happening. Background-cache phase 2 was scheduling `KittyAnim` for every video in the directory (3794 calls), each producing an encoded escape string (~100-300 KB) into the encoder LRU. The LRU cap was 256 — viewport encodes were evicted by later background encodes, the renderer's emit loop missed the cache, scheduled re-encode, evicted again. Pure thrashing. | `177d10d` Background pass no longer schedules encode jobs (drops `KittyTile` / `KittyAnim` probes); the on-disk gif/jpg cache is its only goal. Encodes only run on demand for the viewport + look-ahead range. LRU cap raised from 256 to 512 for headroom. |
| C40 | Viewport gifs still took minutes to appear even though their Q1 jobs had strict priority over Q3 background-gif jobs. Reason: phase-1 (4274 thumbs) and phase-2 (3794 gifs) of the bg-cache both flooded the queue immediately after `scan_done`. With ffmpeg gif gen at the viewport's optimal bucket taking 5-30 s each (gifs at bucket 960 are ~2 MB), 16 viewport jobs needed minutes to drain even at strict priority. | `(fixed)` Bg-cache phase 2 now waits until the viewport's gif pipeline has drained before queueing any background gif. Pool exposes per-priority counters (`gifFFViewInflight`, `animEncViewInflight`); `waitForViewportGifs` polls them every 500 ms and only releases phase 2 once viewport gif work has both started AND completed. 5-min hard timeout so a stuck viewport never blocks the dir-wide pass forever. |
| C42 | GIFs in the grid showed the first frame and froze. The root cause was the kitty graphics `a=a` (animate) control command — the protocol says `a=a,s=3` should loop the transmitted frames forever, but ghostty silently ignores `a=a` entirely. Confirmed with a standalone bash probe (`/tmp/ghostty-anim-test.sh`): solid red and solid blue images via `a=T` rendered fine, but neither `a=a,i=N,s=3` nor `a=a,i=N,c=0,s=3` cycled — the first frame stayed put. So the terminal-side animation engine was never going to drive the gif. | `70f7f09` Animation is now driven client-side: `EncodeKittyAnim` was replaced by `EncodeKittyAnimFrames`, which emits one independent `a=T` payload per frame, all sharing the same image id (so re-transmission replaces the displayed frame in place). The renderer keeps `animState[idx] = {bundle, frameIdx, nextSwitch}` and on every render tick checks whether the current frame's delay has elapsed; if so it emits the next frame's payload at the same cell position. The main loop's tick force-marks the frame dirty whenever `hasActiveAnimations()` is true, so animations keep cycling at 30 fps even when there's no input or pool activity. Tests assert each frame is `a=T` (not `a=f`), shares one image id, and contains no `a=a` opcode. |
| C43 | GIFs only ever played at 5 frames. With the client-side animation engine in C42 the per-frame TTY-bandwidth cost is no longer multiplied by the terminal's animation engine, so a 10-frame loop is affordable when the user is actually looking at a cell. But the encoder/cache key only had `(path, bucket, cellCols, cellRows)` so a single frame count was wired through the entire pipeline. | _(this commit)_ Two-stage gif ladder: lo (5 frames, `gif_max_frames`) is queued first at PriVisible for fast first paint, hi (10 frames, `gif_max_frames_hi`) follows in the same Q1. Cache keys now include the frame count: `cache.GifPath(path, bucket, frames)` produces `<hash>_w960_f5.gif` and `<hash>_w960_f10.gif` as distinct files, and the in-memory anim LRU keys off the path so they don't evict each other. The renderer's emit loop probes hi first and falls back to lo; when hi arrives the bundle pointer flips and `animState` resets to hi's frame 0 (in-place replace via shared image id). Background dir-wide cache pass only generates lo (hi is viewport-only — pre-warming hi for ~4000 videos the user may never see would burn ffmpeg budget). Verified via replay: 38 lo + 16 hi (= viewport size) generated, `anim_first_upgrade` event confirms the lo→hi swap. |
| C20 | `loading=true` forever — `scan_done` channel was only `close()`d (never `send`), the `if ok` guard never fired | `81920d7` |
| C21 | Encoder race with half-written GIF — 72 % EOF failure rate | `81920d7` (transient-EOF skip) |
| C22 | Pool flooded with 800 no-op jobs/s on warm cache — early-return still went through full schedule | `e47ab6b` (Pool.Request stat-skips before LoadOrStore) |
| C23 | `ClearScreen` + full kitty re-emit every render → flicker | `e47ab6b` (incremental render, per-cell emit tracking) |
| C24 | rasterm.IsKittyCapable env-var detection missed kitty under tmux / sudo / Konsole | `44d1fe5` (`term.QueryKittyGraphics` protocol probe) |
| C25 | `Ctrl+C` did nothing in raw mode — `term.MakeRaw` clears `ISIG` | `73539f9` (`enableSigInt` post-MakeRaw) |
| C26 | Hotkeys included plain letters / symbols (`q`, `r`, `s`, `o`, `h`, `/`, `?`) which collided with the filter input | `73539f9` (F-keys + Shift+arrow only) |
| C27 | F-key sort / random / shuffle / sort were missing from the documented set | `73539f9` |
| C28 | Pool pri was strictly FIFO — visible cells waited behind look-ahead | `73539f9` (per-stage priority queues, visible drains first) |
| C29 | UI loop blocked render every scan result → pump back-pressure froze input | `99d4183` (ticker-based render at 30 fps, scan results drained in batches) |
| C30 | Build was Windows-capable but app is Linux-only — broken `SIGWINCH` reference | `7bc40ad` (Windows files removed, ISIG path) |
| C31 | UI goroutine did GIF decoding + composition + zlib + base64 → seconds-long blocks | `7bc40ad` (encoder pool with separate semaphores; UI emits cached strings only) |
| C32 | First-render `カタカナ` status footer rendered as backslashes (no CJK glyph in user's font) | `56f971d` (ASCII `<<NCPD>>`; later removed entirely in `3ac5b1e`) |
| C33 | F1 had a separate `modeHelp` that duplicated the overlay | `56f971d` (F1 = overlay; modeHelp removed) |

## Test infrastructure shipped along the way

- `--selftest <root>` — full pipeline (scan + ffmpeg + encode) without TTY (`56f971d`; since removed — its drain-wait had a scheduling race and the anim step never passed on a cold cache).
- `--headless [--wait-cache]` — scan + optional cache phase, exit (`574e766`).
- `--replay --script <file>` — real `App.loop` with virtual TTY, scriptable keystrokes (`81920d7`).
- NDJSON logger with lifecycle + heartbeat + key/render diagnostic events (`574e766`, `56f971d`, `df85267`).

These three modes plus the per-stage NDJSON events are what made
post-mortem debugging possible without re-instrumenting the binary
between user runs.
