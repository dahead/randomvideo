package app

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"randomvideo/internal/cache"
	"randomvideo/internal/config"
	"randomvideo/internal/genqueue"
	"randomvideo/internal/hd"
	"randomvideo/internal/logger"
	"randomvideo/internal/scan"
	"randomvideo/internal/term"
)

func errStr(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// hexPreview formats up to limit bytes as a space-separated hex string.
// Used by the hd_detect log event so a "no thumbnails" report can be
// triaged from the NDJSON log without re-running the binary.
func hexPreview(b []byte, limit int) string {
	if len(b) > limit {
		b = b[:limit]
	}
	out := make([]byte, 0, len(b)*3)
	const hex = "0123456789abcdef"
	for i, c := range b {
		if i > 0 {
			out = append(out, ' ')
		}
		out = append(out, hex[c>>4], hex[c&0x0f])
	}
	return string(out)
}

// Run starts the TUI rooted at rootPath and blocks until the user quits.
//
// When rootPath is empty, the app boots into the path picker: history popup
// when prior directories exist, otherwise the path-input modal. Passing a
// rootPath skips straight to the filter prompt for that directory.
func Run(rootPath string, cfg config.AppConfig) error {
	t, err := term.Init(os.Stdin, os.Stdout)
	if err != nil {
		return err
	}
	defer t.Restore()

	// Restore terminal on signal so we don't leave the user with a broken TTY.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigs
		t.Restore()
		os.Exit(130)
	}()

	cols, rows, _ := t.Size()

	// Query the terminal cell pixel size before starting the input pump so
	// the response bytes don't get consumed by the parser. Fall back to a
	// conventional 8x16 cell when the terminal stays silent.
	pxW, pxH, ok := term.QueryCellPixelSize(t.In(), t)
	if !ok {
		pxW, pxH = 8, 16
	}
	logger.Event("term_cellsize",
		logger.F("px_w", pxW),
		logger.F("px_h", pxH),
		logger.F("detected", ok),
	)

	// Detect the terminal's inline-image protocol BEFORE starting the
	// input pump. We try the protocol-level kitty graphics query first
	// (works in any kitty-capable terminal regardless of env vars or
	// tmux/sudo passthrough). Only on negative response do we fall back
	// to rasterm's env-var detection — that catches iTerm2 and sixel
	// emulators which can't be probed the same way.
	detectVia := "none"
	queryOK, queryRaw := term.QueryKittyGraphics(t.In(), t)
	if queryOK {
		hdSt.protocol = hd.ProtoKitty
		hdSt.detectErr = nil
		hdSt.detected = true
		detectVia = "query"
	} else {
		proto, derr := hd.Detect()
		hdSt.protocol = proto
		hdSt.detectErr = derr
		hdSt.detected = true
		if derr == nil {
			detectVia = "env"
		}
	}
	logger.Event("hd_detect",
		logger.F("protocol", hdSt.protocol.String()),
		logger.F("via", detectVia),
		logger.F("query_ok", queryOK),
		logger.F("query_raw_hex", hexPreview(queryRaw, 96)),
		logger.F("query_raw_len", len(queryRaw)),
		logger.F("term_env", os.Getenv("TERM")),
		logger.F("term_program_env", os.Getenv("TERM_PROGRAM")),
		logger.F("kitty_window_id_set", os.Getenv("KITTY_WINDOW_ID") != ""),
		logger.F("error", errStr(hdSt.detectErr)),
	)

	a := &App{
		cfg:      cfg,
		rootPath: rootPath,
		t:        t,
		events:   make(chan term.Event, 128),
		redraw:   make(chan struct{}, 1),
		cols:     cols,
		rows:     rows,
		gridCols: defaultGridCols,
		gridRows: defaultGridRows,
		gridZoom: cfg.GridZoom,
		cellPxW:  pxW,
		cellPxH:  pxH,
		sortMode: sortNameAsc,
	}
	a.pool = genqueue.New(cfg, a.requestRedraw, a.imageReady)

	go term.Pump(t.In(), int(t.In().Fd()), a.events)

	if rootPath != "" {
		a.loadCachedFiles()
		a.mode = modeSearch
	} else if dirs := config.LoadLastDirs(); len(dirs) > 0 {
		a.historyDirs = dirs
		a.historyCursor = 0
		a.mode = modeHistory
		a.initialPicker = true
	} else {
		a.mode = modeDirInput
		a.initialPicker = true
	}
	a.render()

	return a.loop()
}

// loop is the main event dispatcher. It multiplexes terminal input with
// active scan results and background generator wake-ups, then paints at
// most once per renderInterval so a busy scan or burst of encoder
// completions never starves input handling on TTY backpressure.
//
// A heartbeat timer fires every 2 s and emits a structured snapshot of
// the loop's state to the NDJSON log: loading flag, files count, dirty
// flag, channel-still-open flags, pool counters. That gives an external
// "is anything happening?" trace when the user reports the UI is stuck.
func (a *App) loop() error {
	const renderInterval = 33 * time.Millisecond
	tick := time.NewTicker(renderInterval)
	defer tick.Stop()
	heartbeat := time.NewTicker(2 * time.Second)
	defer heartbeat.Stop()

	dirty := true // initial paint
	for {
		select {
		case ev := <-a.events:
			if quit := a.handleEvent(ev); quit {
				return nil
			}
			dirty = true
		case r, ok := <-a.scanResults:
			if !ok {
				logger.Event("scan_results_closed",
					logger.F("files", len(a.files)),
				)
				a.scanResults = nil
				dirty = true
				continue
			}
			a.handleScanResult(r)
			// Drain any further results that have already arrived; this
			// keeps a fast scan from queueing one render per file.
			drained := 0
		drain:
			for drained < 4096 {
				select {
				case r2, ok := <-a.scanResults:
					if !ok {
						logger.Event("scan_results_closed",
							logger.F("files", len(a.files)),
							logger.F("during_drain", true),
						)
						a.scanResults = nil
						break drain
					}
					a.handleScanResult(r2)
					drained++
				default:
					break drain
				}
			}
			dirty = true
		case _, ok := <-a.scanDone:
			// scan.FindConcurrent only ever close()s this channel — it
			// never sends a value — so ok is always false. The previous
			// `if ok` guard meant handleScanComplete never fired and
			// a.loading stayed true forever, which suppressed every
			// kitty image emit downstream. Always finalize on close.
			logger.Event("scan_done_received",
				logger.F("ok", ok),
				logger.F("files", len(a.files)),
			)
			a.scanDone = nil
			a.handleScanComplete()
			dirty = true
		case <-a.redraw:
			dirty = true
		case <-tick.C:
			// Active gif animations need a render when a frame's
			// per-frame hold has actually elapsed (see C42 in
			// BUGS.md — ghostty doesn't honour the kitty `a=a`
			// terminal-side animate command, so we cycle frames
			// client-side). The earlier version marked dirty on
			// EVERY tick whenever any animation was on screen,
			// which forced 30 fps of full grid renders even when
			// no cell actually had a frame to swap in — observable
			// as ~50% CPU on an otherwise idle grid. Now we only
			// dirty when a switch is genuinely due, so the render
			// rate tracks the aggregate switch rate (≈ N cells ×
			// 1 fps for our 1 s frame hold) instead of the tick rate.
			if !dirty && a.hasActiveAnimations() && a.animationFrameDue(time.Now()) {
				dirty = true
			}
			if dirty {
				t0 := time.Now()
				a.render()
				dirty = false
				if took := time.Since(t0); took > 100*time.Millisecond {
					logger.Warn("slow render",
						logger.F("took_ms", took.Milliseconds()),
						logger.F("mode", int(a.mode)),
						logger.F("files", len(a.files)),
					)
				}
			}
		case <-heartbeat.C:
			fields := []logger.Field{
				logger.F("loading", a.loading),
				logger.F("files", len(a.files)),
				logger.F("dirty", dirty),
				logger.F("scan_results_open", a.scanResults != nil),
				logger.F("scan_done_open", a.scanDone != nil),
				logger.F("mode", int(a.mode)),
			}
			if a.pool != nil {
				st := a.pool.Stats()
				fields = append(fields,
					logger.F("thumb_ff_inflight", st.ThumbFFInflight),
					logger.F("thumb_ff_done", st.ThumbFFDone),
					logger.F("gif_ff_inflight", st.GifFFInflight),
					logger.F("gif_ff_done", st.GifFFDone),
					logger.F("tile_enc_inflight", st.TileEncInflight),
					logger.F("tile_enc_done", st.TileEncDone),
					logger.F("anim_enc_inflight", st.AnimEncInflight),
					logger.F("anim_enc_done", st.AnimEncDone),
					logger.F("ff_failed", st.FFFailed),
					logger.F("enc_failed", st.EncFailed),
					logger.F("inflight_total", st.InflightTot),
				)
			}
			logger.Event("loop_heartbeat", fields...)
		}
	}
}

// requestRedraw signals the main loop to repaint. Safe for any goroutine to
// call. Coalesced via the buffered channel.
func (a *App) requestRedraw() {
	select {
	case a.redraw <- struct{}{}:
	default:
	}
}

// imageReady is the encoder-pool callback: a freshly encoded kitty tile or
// animation just landed in the cache. Bump the seq so the renderer's
// per-cell loop picks the new escape string up on the next frame.
func (a *App) imageReady() {
	a.imgReadySeq.Add(1)
	a.requestRedraw()
}

// handleEvent routes a single term.Event; returns true when the app should quit.
func (a *App) handleEvent(ev term.Event) bool {
	switch e := ev.(type) {
	case term.ResizeEvent:
		// Resize is a strong signal that something outside the app
		// changed the terminal geometry — useful when a hotkey turns
		// out to also be a terminal-level binding (kitty/ghostty's
		// Ctrl+Plus zooms the font, which fires SIGWINCH at the same
		// time as the '=' byte reaches our parser). Logging it makes
		// that interaction visible from the NDJSON log.
		logger.Event("resize_event",
			logger.F("cols", e.Cols),
			logger.F("rows", e.Rows),
			logger.F("prev_cols", a.cols),
			logger.F("prev_rows", a.rows),
		)
		a.cols = e.Cols
		a.rows = e.Rows
		a.adjustListOffset()
	case term.EOFEvent:
		return true
	case term.KeyEvent:
		// Per-key debug breadcrumb. Cheap, only one event per
		// keystroke, and indispensable for diagnosing live keymap
		// surprises ("did the key even reach the app?", "does
		// terminal-level zoom fire SIGWINCH AND deliver the byte?").
		if a.mode == modeList || a.mode == modeGrid {
			logger.Event("browse_key", logger.F("key", e.Key))
		}
		return a.handleKey(e)
	case term.MouseEvent:
		a.handleMouse(e)
	}
	return false
}

// invalidateGrid notifies the renderer that a.files (or its order) has
// changed so that any cached kitty image layout is rebuilt on the next frame.
func (a *App) invalidateGrid() {
	a.filesVersion++
}

// loadCachedFiles populates a.files from the on-disk scan cache for rootPath.
func (a *App) loadCachedFiles() {
	c, err := cache.Load(a.rootPath)
	if err != nil {
		logger.Logf("loadCachedFiles: no cache for %s: %v", a.rootPath, err)
		return
	}
	a.files = a.files[:0]
	for _, p := range c.Files {
		mt := c.ModTimes[p]
		a.files = append(a.files, Item{
			Path:    p,
			Title:   filepath.Base(p),
			ModTime: mt,
		})
	}
	a.applySort()
	a.allFiles = append([]Item(nil), a.files...)
	a.masterFromScan = false // disk cache may be stale — first Enter rescans
	a.filterText = ""
	a.invalidateGrid()
	logger.Logf("loadCachedFiles: %d items", len(a.files))
}

// startScan kicks off a fresh, UNFILTERED scan of the current rootPath;
// termText becomes the filter applied in memory once the scan lands.
// The disk walk always collects everything so later filter changes are
// instant view swaps over the master list instead of re-scans.
// Cancels any running scan first.
func (a *App) startScan(termText string) {
	a.cancelScan()
	a.cancelBackgroundCache()
	a.files = a.files[:0]
	a.allFiles = nil
	a.masterFromScan = false
	a.filterText = termText
	a.cursor = 0
	a.listOffset = 0
	a.loading = true
	a.errorMessage = ""
	a.totalVideos = 0
	if a.pool != nil {
		// Per-source LED counters are bound to the previous scan's
		// directory; a fresh scan needs a clean slate.
		a.pool.ResetSrcCounters()
	}

	results, done, cancel := scan.Start(a.rootPath, "", a.cfg)
	a.scanResults = results
	a.scanDone = done
	a.scanCancel = cancel
	a.scanStartedAt = time.Now()

	config.AddLastDir(a.rootPath)
	logger.Event("scan_start",
		logger.F("root", a.rootPath),
		logger.F("filter", termText),
		logger.F("max_cpu_percent", a.cfg.MaxCPUPercent),
	)
}

// cancelScan stops any running scan goroutine, if one is active.
func (a *App) cancelScan() {
	if a.scanCancel != nil {
		a.scanCancel()
		a.scanCancel = nil
	}
}

// cancelBackgroundCache stops the directory-wide cache pre-warm
// goroutine if it's still running. Idempotent.
func (a *App) cancelBackgroundCache() {
	if a.bgCacheCancel != nil {
		a.bgCacheCancel()
		a.bgCacheCancel = nil
	}
}

// handleScanResult absorbs one scan.Result. The grid is intentionally NOT
// invalidated per-result — the visible cell layout is stable while files
// stream in at the end of the slice; handleScanComplete flips the version
// once at the end (after sort) to trigger the final repaint.
func (a *App) handleScanResult(r scan.Result) {
	a.files = append(a.files, Item{
		Path:    r.Path,
		Title:   r.Title,
		ModTime: r.ModTime,
	})
}

// handleScanComplete finalizes a scan: persist to cache and stop the spinner.
// Also computes a.totalVideos (drives the GIF LED's "all done" check) and
// kicks off the directory-wide cache pre-warm so the LEDs eventually flip
// green for the whole folder, not just the visible window.
func (a *App) handleScanComplete() {
	a.loading = false

	// The scan streamed the ENTIRE directory into a.files; snapshot it
	// as the master list, then narrow the visible view by the filter the
	// user typed. Directory totals (counters, LEDs, background cache)
	// always come from the master list, not the filtered view.
	a.allFiles = append([]Item(nil), a.files...)
	a.masterFromScan = true
	sortItems(a.allFiles, a.sortMode)
	a.persistCache()
	a.files = filterItems(a.allFiles, a.filterText)
	a.applySort()
	a.invalidateGrid()

	a.totalVideos = 0
	for _, f := range a.allFiles {
		if a.isVideo(f.Path) {
			a.totalVideos++
		}
	}

	dur := time.Duration(0)
	if !a.scanStartedAt.IsZero() {
		dur = time.Since(a.scanStartedAt)
	}
	logger.Event("scan_done",
		logger.F("count", len(a.files)),
		logger.F("video_count", a.totalVideos),
		logger.F("duration_ms", dur.Milliseconds()),
	)

	a.startBackgroundCache()
}

// startBackgroundCache spawns a goroutine that prepares the ENTIRE
// directory for instant browsing, in strictly cheaper-first order:
//
//	Phase 1:  sub-bucket (240px) thumbnail for every file
//	Phase 1b: display-quality thumbnail (current zoom bucket) for
//	          every file — page flips never wait on ffmpeg again
//	Phase 2:  lo gif for every video, then hi gif for every video
//	Phase 3:  kitty animation bundles (lo + hi) pre-encoded for every
//	          video at the live grid geometry, so moving the cursor
//	          onto a video never triggers an encode
//
// Everything goes to the look-ahead priority lane so the visible-window
// scheduler in renderGridHD always wins. Throttled with small sleeps
// between requests so the priority queue doesn't drop everything past
// its cap.
func (a *App) startBackgroundCache() {
	a.cancelBackgroundCache()
	if a.pool == nil || len(a.allFiles) == 0 {
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	a.bgCacheCancel = cancel
	files := append([]Item(nil), a.allFiles...) // snapshot: whole directory
	var videos []string
	for _, f := range files {
		if a.isVideo(f.Path) {
			videos = append(videos, f.Path)
		}
	}
	subW := a.cfg.FirstPreviewW
	gifEnabled := a.cfg.GifEnabled

	// Geometry fallback for the pre-first-paint window, computed here on
	// the UI goroutine (a.cols etc. are not goroutine-safe). The worker
	// prefers the live atomics published by renderGridHD.
	fbCellW := a.cols / max(a.gridCols, 1)
	if fbCellW < 6 {
		fbCellW = 6
	}
	fbBucket := config.PickThumbBucket((fbCellW - 1) * a.cellPxW)
	geometry := func() (bucket int, cc, cr uint32) {
		bucket = int(a.geomBucket.Load())
		cc = uint32(a.geomCC.Load())
		cr = uint32(a.geomCR.Load())
		if bucket <= 0 || cc == 0 || cr == 0 {
			bucket, cc, cr = fbBucket, uint32(fbCellW-1), 6
		}
		return
	}

	logger.Event("bgcache_start",
		logger.F("files", len(files)),
		logger.F("videos", len(videos)),
		logger.F("first_preview_w", subW),
		logger.F("gif_enabled", gifEnabled),
	)

	go func() {
		sleep := func(d time.Duration) bool {
			select {
			case <-ctx.Done():
				return false
			case <-time.After(d):
				return true
			}
		}
		// Phase 1: fast 240px thumbnail file for every file. Request
		// returns false on a warm-cache hit (thumb already on disk) —
		// no ffmpeg was scheduled, so skip the pacing sleep. On a fully
		// cached directory the sweep then finishes in milliseconds and
		// the progress strip can hide right after startup.
		for _, f := range files {
			if ctx.Err() != nil {
				return
			}
			if a.pool.Request(f.Path, genqueue.KindThumb, subW, 0, genqueue.PriAhead) && !sleep(5*time.Millisecond) {
				return
			}
		}
		// Phase 1b: display-quality thumbnail for every file at the
		// zoom bucket currently on screen. This is what lets a page
		// flip to a never-visited page draw instantly instead of
		// spiking ffmpeg.
		optBucket, _, _ := geometry()
		if optBucket != subW {
			for _, f := range files {
				if ctx.Err() != nil {
					return
				}
				if a.pool.Request(f.Path, genqueue.KindThumb, optBucket, 0, genqueue.PriAhead) && !sleep(5*time.Millisecond) {
					return
				}
			}
		}
		if !gifEnabled || len(videos) == 0 {
			logger.Event("bgcache_done", logger.F("phase", "thumbs_only"))
			return
		}
		// Phase 2: gif files for every video — lo first (fast movement
		// everywhere), then hi (the smooth upgrade the cursor cell
		// shows). Generated at the GRID bucket, because that's the only
		// size the renderer ever asks for — a gif at any other bucket
		// is dead weight on disk. Gated on the viewport's gif pipeline
		// being drained so the user's visible cells animate first.
		waitForViewportGifs(ctx, a.pool)
		gifBucket, _, _ := geometry()
		logger.Event("bgcache_phase2_start",
			logger.F("videos", len(videos)),
			logger.F("bucket", gifBucket),
		)
		for _, p := range videos {
			if ctx.Err() != nil {
				return
			}
			if a.pool.Request(p, genqueue.KindGif, gifBucket, a.cfg.GifMaxFrames, genqueue.PriAhead) && !sleep(20*time.Millisecond) {
				return
			}
		}
		if a.cfg.GifHiEnabled {
			for _, p := range videos {
				if ctx.Err() != nil {
					return
				}
				if a.pool.Request(p, genqueue.KindGif, gifBucket, a.cfg.GifMaxFramesHi, genqueue.PriAhead) && !sleep(20*time.Millisecond) {
					return
				}
			}
		}
		logger.Event("bgcache_done", logger.F("phase", "thumbs_and_gifs"))

		// Phase 3: pre-encode the kitty animation bundles at the live
		// grid geometry so browsing never triggers an encode. KittyAnim
		// is probe-and-schedule: a nil return means the encode is queued
		// (or the gif isn't on disk yet), so we poll in rounds until
		// every bundle is cached. Zoom changes are picked up naturally —
		// each round re-reads the geometry atomics.
		warm := videos
		const warmCap = 200 // bounded by the anim LRU; beyond it warming would just churn
		if len(warm) > warmCap {
			logger.Event("bgcache_anim_warm_truncated",
				logger.F("videos", len(videos)),
				logger.F("warmed", warmCap),
			)
			warm = warm[:warmCap]
		}
		// warmOne makes sure one (video, frames) pair is fully cached at
		// the current geometry: request the gif file if it's not on disk
		// yet (a zoom change means a new bucket), then probe KittyAnim,
		// which schedules the encode on a disk hit and returns the
		// bundle once cached.
		warmOne := func(p string, bucket, frames int, cc, cr uint32) bool {
			if _, err := os.Stat(cache.GifPath(p, bucket, frames)); err != nil {
				a.pool.Request(p, genqueue.KindGif, bucket, frames, genqueue.PriAhead)
				return false
			}
			return a.pool.KittyAnim(p, bucket, frames, cc, cr, genqueue.PriAhead) != nil
		}
		for round := 0; round < 60; round++ {
			bucket, cc, cr := geometry()
			allDone := true
			for _, p := range warm {
				if !warmOne(p, bucket, a.cfg.GifMaxFrames, cc, cr) {
					allDone = false
				}
				if a.cfg.GifHiEnabled && !warmOne(p, bucket, a.cfg.GifMaxFramesHi, cc, cr) {
					allDone = false
				}
				if !sleep(2 * time.Millisecond) {
					return
				}
			}
			if allDone {
				logger.Event("bgcache_anim_warm_done",
					logger.F("videos", len(warm)),
					logger.F("bucket", bucket),
					logger.F("rounds", round+1),
				)
				return
			}
			if !sleep(2 * time.Second) {
				return
			}
		}
		logger.Warn("bgcache_anim_warm_timeout", logger.F("videos", len(warm)))
	}()
}

// waitForViewportGifs blocks until the viewport's gif pipeline has
// drained — i.e. there are no PriVisible gif jobs (ffmpeg or anim
// encode) queued or running. When the viewport schedules no gif work
// at all within a short grace period (cursor sitting on an image, gifs
// disabled for the visible cells), there is nothing to yield to and
// the directory-wide pass starts immediately — previously this case
// silently stalled for the full 5-minute timeout. The hard timeout
// remains so a stuck viewport never indefinitely blocks the pass.
func waitForViewportGifs(ctx context.Context, p *genqueue.Pool) {
	deadline := time.Now().Add(5 * time.Minute)
	grace := time.Now().Add(3 * time.Second)
	logger.Event("bgcache_waiting_viewport")
	seenWork := false
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return
		default:
		}
		inflight := p.GifViewportInflight()
		if inflight > 0 {
			seenWork = true
		}
		if seenWork && inflight == 0 {
			logger.Event("bgcache_viewport_drained")
			return
		}
		if !seenWork && time.Now().After(grace) {
			logger.Event("bgcache_viewport_no_work")
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
	logger.Warn("bgcache_viewport_wait_timeout",
		logger.F("inflight", p.GifViewportInflight()),
	)
}

// persistCache writes the master (unfiltered) file list back to disk,
// so an active filter never poisons the directory cache. Thumbnail
// paths are no longer stored — they are derived from path+bucket at
// render time (see cache.ThumbnailPath / cache.GifPath).
func (a *App) persistCache() {
	paths := make([]string, len(a.allFiles))
	mtimes := make(map[string]time.Time)
	for i, f := range a.allFiles {
		paths[i] = f.Path
		if !f.ModTime.IsZero() {
			mtimes[f.Path] = f.ModTime
		}
	}
	c := &cache.Data{
		RootPath: a.rootPath,
		Files:    paths,
		ModTimes: mtimes,
		LastScan: time.Now(),
	}
	if err := cache.Save(c); err != nil {
		logger.Logf("cache save error: %v", err)
	}
}

// reportError surfaces a transient error message in the UI.
func (a *App) reportError(format string, args ...any) {
	a.errorMessage = fmt.Sprintf(format, args...)
}
