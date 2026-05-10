package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"randomvideo/internal/config"
	"randomvideo/internal/genqueue"
	"randomvideo/internal/logger"
	"randomvideo/internal/scan"
)

// RunHeadless drives a scan (and optionally a cache-warm pass) without
// touching the terminal. Used as a self-test harness for big directories
// where interactive testing would require a human to operate the TUI.
//
// Lifecycle events are emitted to the NDJSON log so the run can be
// inspected post-mortem with: jq -c . /tmp/randomvideo.log
//
// Exit codes:
//
//	0 — clean run (scan + optional cache phase finished within timeout)
//	2 — bad input (no root, root missing) or hard timeout
func RunHeadless(rootPath, filter string, waitCache bool, visibleN int, timeout time.Duration, cfg config.AppConfig) int {
	if rootPath == "" {
		logger.Error("headless: root path required", nil)
		return 2
	}
	if abs, err := filepath.Abs(rootPath); err == nil {
		rootPath = abs
	}
	if st, err := os.Stat(rootPath); err != nil || !st.IsDir() {
		logger.Error("headless: root not a directory", err, logger.F("root", rootPath))
		return 2
	}

	logger.Event("dir_load_start",
		logger.F("root", rootPath),
		logger.F("filter", filter),
		logger.F("wait_cache", waitCache),
		logger.F("timeout_sec", int(timeout.Seconds())),
	)

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	pool := genqueue.New(cfg, func() {}, func() {})

	results := make(chan scan.Result, 500)
	done := make(chan struct{})

	logger.Event("scan_start",
		logger.F("root", rootPath),
		logger.F("filter", filter),
		logger.F("max_cpu_percent", cfg.MaxCPUPercent),
	)
	scanStart := time.Now()
	go scan.FindConcurrent(ctx, rootPath, filter, results, done, cfg)

	var paths []string
	progressTick := time.NewTicker(time.Second)
	defer progressTick.Stop()
	lastProgress := 0

collect:
	for {
		select {
		case r, ok := <-results:
			if !ok {
				results = nil
				continue
			}
			paths = append(paths, r.Path)
		case <-done:
			break collect
		case <-progressTick.C:
			if len(paths) != lastProgress {
				logger.Event("scan_progress",
					logger.F("count", len(paths)),
					logger.F("elapsed_ms", time.Since(scanStart).Milliseconds()),
				)
				lastProgress = len(paths)
			}
		case <-ctx.Done():
			logger.Error("headless: timeout during scan", ctx.Err(),
				logger.F("count", len(paths)),
				logger.F("elapsed_ms", time.Since(scanStart).Milliseconds()),
			)
			return 2
		}
	}

	scanDur := time.Since(scanStart)
	logger.Event("scan_done",
		logger.F("count", len(paths)),
		logger.F("duration_ms", scanDur.Milliseconds()),
	)
	logger.Event("dir_load_done",
		logger.F("root", rootPath),
		logger.F("files_found", len(paths)),
	)

	if !waitCache {
		return 0
	}

	cachePhase(ctx, pool, paths, visibleN, cfg)
	return 0
}

// cachePhase schedules ffmpeg + encode jobs for the first `visibleN`
// paths and polls Pool.Inflight() until it drops to zero or the parent
// context expires. Mirrors what the renderer's scheduleVisibleAndAhead
// would queue when the cursor is at the start of a fresh directory.
func cachePhase(ctx context.Context, pool *genqueue.Pool, paths []string, visibleN int, cfg config.AppConfig) {
	bucket := config.PickThumbBucket(640)
	cellCols, cellRows := uint32(40), uint32(6)
	if visibleN <= 0 {
		visibleN = 80
	}
	n := visibleN
	if n > len(paths) {
		n = len(paths)
	}

	videoExts := cfg.VideoExtensionSet()
	logger.Event("cache_phase_start",
		logger.F("scheduled", n),
		logger.F("bucket", bucket),
		logger.F("cell_cols", cellCols),
		logger.F("cell_rows", cellRows),
	)
	cacheStart := time.Now()

	for i := 0; i < n; i++ {
		p := paths[i]
		pool.Request(p, genqueue.KindThumb, bucket, 0, genqueue.PriVisible)
		_ = pool.KittyTile(p, bucket, cellCols, cellRows, genqueue.PriVisible)
		if videoExts[strings.ToLower(filepath.Ext(p))] {
			pool.Request(p, genqueue.KindGif, bucket, cfg.GifMaxFrames, genqueue.PriVisible)
			_ = pool.KittyAnim(p, bucket, cfg.GifMaxFrames, cellCols, cellRows, genqueue.PriVisible)
		}
	}

	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	lastInflight := int64(-1)
	stableSince := time.Time{}

	for {
		select {
		case <-ctx.Done():
			logger.Error("headless: timeout during cache phase", ctx.Err(),
				logger.F("inflight", pool.Inflight()),
				logger.F("elapsed_ms", time.Since(cacheStart).Milliseconds()),
			)
			return
		case <-tick.C:
			cur := pool.Inflight()
			logger.Event("cache_phase_progress",
				logger.F("inflight", cur),
				logger.F("elapsed_ms", time.Since(cacheStart).Milliseconds()),
			)
			if cur == 0 {
				// Re-poll once to catch the last encode that might be
				// scheduled by an ffmpeg completion that came in late.
				if lastInflight == 0 && !stableSince.IsZero() && time.Since(stableSince) >= 2*time.Second {
					logger.Event("cache_phase_done",
						logger.F("scheduled", n),
						logger.F("duration_ms", time.Since(cacheStart).Milliseconds()),
					)
					return
				}
				if stableSince.IsZero() {
					stableSince = time.Now()
				}
			} else {
				stableSince = time.Time{}
			}
			lastInflight = cur
		}
	}
}
