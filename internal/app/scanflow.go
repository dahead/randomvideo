package app

import (
	"context"
	"path/filepath"
	"time"

	"randomvideo/internal/cache"
	"randomvideo/internal/config"
	"randomvideo/internal/genqueue"
	"randomvideo/internal/logger"
	"randomvideo/internal/scan"
)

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
		a.files = append(a.files, newItem(a.rootPath, p, filepath.Base(p),
			Item{ModTime: mt, Created: c.Created[p], Size: c.Sizes[p]}))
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
	// When something is already on screen (a previous scan or the disk
	// cache), keep showing it and accumulate the fresh walk in a side
	// buffer. Wiping the list first would black out a grid full of
	// perfectly good thumbnails for the duration of the walk.
	a.scanStreaming = len(a.files) == 0
	a.scanBuf = nil
	if a.scanStreaming {
		a.files = a.files[:0]
		a.allFiles = nil
		a.cursor = 0
		a.listOffset = 0
	}
	a.masterFromScan = false
	a.filterText = termText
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
	it := newItem(a.rootPath, r.Path, r.Title, Item{ModTime: r.ModTime, Created: r.Created, Size: r.Size})
	if a.scanStreaming {
		a.files = append(a.files, it)
		return
	}
	a.scanBuf = append(a.scanBuf, it)
}

// scanFound is how many files the running scan has seen so far —
// a.files while streaming into the view, the side buffer otherwise.
func (a *App) scanFound() int {
	if a.scanStreaming {
		return len(a.files)
	}
	return len(a.scanBuf)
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
	if a.scanStreaming {
		a.allFiles = append([]Item(nil), a.files...)
	} else {
		a.allFiles = a.scanBuf
		a.scanBuf = nil
	}
	a.masterFromScan = true
	sortItems(a.allFiles, a.sortMode, a.groupMode)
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
//
// Everything goes to the look-ahead priority lane, so the visible-window
// scheduler in renderGridHD always wins. Requests use RequestWait:
// the pass blocks when a queue is full instead of pacing itself with
// sleeps (the old version slept 5 ms per file, which on a 4000-file
// directory meant 20 seconds of doing nothing before the background
// sweep had even been issued).
//
// Kitty animation bundles are deliberately NOT pre-encoded here. Only
// the cursor cell animates, the encode takes a few tens of
// milliseconds once the gif is on disk, and a bundle holds every frame
// in memory — warming hundreds of them cost hundreds of megabytes to
// save a delay the user cannot perceive.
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
	fbCellW := a.cols/max(a.gridCols, 1) - 2
	if fbCellW < 6 {
		fbCellW = 6
	}
	fbBucket := config.PickThumbBucket(fbCellW * a.cellPxW)
	geometry := func() int {
		if bucket := int(a.geomBucket.Load()); bucket > 0 {
			return bucket
		}
		return fbBucket
	}

	logger.Event("bgcache_start",
		logger.F("files", len(files)),
		logger.F("videos", len(videos)),
		logger.F("first_preview_w", subW),
		logger.F("gif_enabled", gifEnabled),
	)

	go func() {
		// Phase 1: fast 240px thumbnail for every file.
		for _, f := range files {
			if ctx.Err() != nil {
				return
			}
			a.pool.RequestWait(ctx, f.Path, genqueue.KindThumb, subW, 0, genqueue.PriAhead)
		}
		// Phase 1b: display-quality thumbnail at the zoom bucket
		// currently on screen. This is what lets a page flip to a
		// never-visited page draw instantly instead of spiking ffmpeg.
		if optBucket := geometry(); optBucket != subW {
			for _, f := range files {
				if ctx.Err() != nil {
					return
				}
				a.pool.RequestWait(ctx, f.Path, genqueue.KindThumb, optBucket, 0, genqueue.PriAhead)
			}
		}
		if !gifEnabled || len(videos) == 0 {
			logger.Event("bgcache_done", logger.F("phase", "thumbs_only"))
			return
		}
		// Phase 2: gif files for every video — lo first (fast movement
		// everywhere), then hi (the smooth upgrade the cursor cell
		// shows). Generated at the grid bucket, the only size the
		// renderer ever asks for. Gated on the viewport's gif pipeline
		// being drained so the user's visible cells animate first.
		waitForViewportGifs(ctx, a.pool)
		gifBucket := geometry()
		logger.Event("bgcache_phase2_start",
			logger.F("videos", len(videos)),
			logger.F("bucket", gifBucket),
		)
		for _, p := range videos {
			if ctx.Err() != nil {
				return
			}
			a.pool.RequestWait(ctx, p, genqueue.KindGif, gifBucket, a.cfg.GifMaxFrames, genqueue.PriAhead)
		}
		if a.cfg.GifHiEnabled {
			for _, p := range videos {
				if ctx.Err() != nil {
					return
				}
				a.pool.RequestWait(ctx, p, genqueue.KindGif, gifBucket, a.cfg.GifMaxFramesHi, genqueue.PriAhead)
			}
		}
		logger.Event("bgcache_done", logger.F("phase", "thumbs_and_gifs"))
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
	created := make(map[string]time.Time)
	sizes := make(map[string]int64)
	for i, f := range a.allFiles {
		paths[i] = f.Path
		if !f.ModTime.IsZero() {
			mtimes[f.Path] = f.ModTime
		}
		if !f.Created.IsZero() {
			created[f.Path] = f.Created
		}
		if f.Size > 0 {
			sizes[f.Path] = f.Size
		}
	}
	c := &cache.Data{
		RootPath: a.rootPath,
		Files:    paths,
		ModTimes: mtimes,
		Created:  created,
		Sizes:    sizes,
		LastScan: time.Now(),
	}
	if err := cache.Save(c); err != nil {
		logger.Logf("cache save error: %v", err)
	}
}
