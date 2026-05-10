package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"randomvideo/internal/cache"
	"randomvideo/internal/config"
	"randomvideo/internal/genqueue"
	"randomvideo/internal/logger"
	"randomvideo/internal/scan"
)

// RunSelfTest exercises the full pipeline (scan → ffmpeg thumb → kitty
// encode) on the given root and reports a structured PASS/FAIL summary
// per pipeline step. The test does not need a TTY so it works from CI
// or from a non-graphical shell, and every step's outcome lands in
// /tmp/randomvideo.log under the event name selftest_step.
//
// The exit code is 0 when every required step PASSed, 2 otherwise. A
// final selftest_summary event captures the verdict in one line:
//
//	jq -c 'select(.event=="selftest_summary")' /tmp/randomvideo.log
//
// sample N files from the head of the scan list. encoder cells default
// to 40x6, which mimics a realistic kitty grid cell.
func RunSelfTest(rootPath string, sample int, timeout time.Duration, cfg config.AppConfig) int {
	t0 := time.Now()
	pass := true

	step := func(name string, ok bool, fields ...logger.Field) {
		base := []logger.Field{
			logger.F("step", name),
			logger.F("pass", ok),
		}
		logger.Event("selftest_step", append(base, fields...)...)
		if !ok {
			pass = false
		}
	}

	if rootPath == "" {
		step("root_required", false, logger.F("error", "rootPath empty"))
		return 2
	}
	abs, _ := filepath.Abs(rootPath)
	rootPath = abs
	if st, err := os.Stat(rootPath); err != nil || !st.IsDir() {
		step("root_accessible", false,
			logger.F("root", rootPath),
			logger.F("error", errStrSelf(err)),
		)
		return 2
	}
	step("root_accessible", true, logger.F("root", rootPath))

	// 1) Scan
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	results := make(chan scan.Result, 500)
	scanDone := make(chan struct{})
	scanStart := time.Now()
	go scan.FindConcurrent(ctx, rootPath, "", results, scanDone, cfg)

	var paths []string
collect:
	for {
		select {
		case r, ok := <-results:
			if !ok {
				results = nil
				continue
			}
			paths = append(paths, r.Path)
		case <-scanDone:
			break collect
		case <-ctx.Done():
			step("scan", false,
				logger.F("partial_files", len(paths)),
				logger.F("elapsed_ms", time.Since(scanStart).Milliseconds()),
				logger.F("error", "timeout"),
			)
			return 2
		}
	}
	step("scan", len(paths) > 0,
		logger.F("files", len(paths)),
		logger.F("elapsed_ms", time.Since(scanStart).Milliseconds()),
	)
	if len(paths) == 0 {
		step("summary", false,
			logger.F("reason", "no files scanned"),
			logger.F("elapsed_ms", time.Since(t0).Milliseconds()),
		)
		return 2
	}

	// 2) Cache phase: schedule ffmpeg + encode for sample files. Pool
	// callbacks count completion via atomics so we can wait without
	// racing on internal pool state.
	var encReady atomic.Int64
	pool := genqueue.New(cfg, func() {}, func() { encReady.Add(1) })

	if sample <= 0 || sample > len(paths) {
		sample = len(paths)
	}
	if sample > 30 {
		sample = 30
	}
	bucket := config.PickThumbBucket(640)
	cellCols, cellRows := uint32(40), uint32(6)
	videoExts := cfg.VideoExtensionSet()

	for i := 0; i < sample; i++ {
		p := paths[i]
		pool.Request(p, genqueue.KindThumb, bucket, 0, genqueue.PriVisible)
		_ = pool.KittyTile(p, bucket, cellCols, cellRows, genqueue.PriVisible)
		if videoExts[strings.ToLower(filepath.Ext(p))] {
			pool.Request(p, genqueue.KindGif, bucket, cfg.GifMaxFrames, genqueue.PriVisible)
			_ = pool.KittyAnim(p, bucket, cfg.GifMaxFrames, cellCols, cellRows, genqueue.PriVisible)
		}
	}

	// 3) Wait for the encoder to drain (or timeout). Re-request KittyTile
	// after every 250ms to pick up the now-cached thumbnails.
	deadline := time.Now().Add(timeout)
	cachePhaseStart := time.Now()
	for time.Now().Before(deadline) {
		if pool.Inflight() == 0 {
			// Give one more tick to land any tail callback.
			time.Sleep(250 * time.Millisecond)
			if pool.Inflight() == 0 {
				break
			}
		}
		// Re-trigger KittyTile so encode jobs get scheduled once thumbs
		// finish on disk.
		for i := 0; i < sample; i++ {
			p := paths[i]
			_ = pool.KittyTile(p, bucket, cellCols, cellRows, genqueue.PriVisible)
			if videoExts[strings.ToLower(filepath.Ext(p))] {
				_ = pool.KittyAnim(p, bucket, cfg.GifMaxFrames, cellCols, cellRows, genqueue.PriVisible)
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	step("cache_phase", pool.Inflight() == 0,
		logger.F("scheduled", sample),
		logger.F("inflight_left", pool.Inflight()),
		logger.F("elapsed_ms", time.Since(cachePhaseStart).Milliseconds()),
	)

	// 4) Verify: for each sampled file, the on-disk thumbnail must exist
	// and KittyTile must return a non-empty escape string. Count
	// successes and report.
	tilesOK := 0
	tilesMissing := 0
	tilesEmpty := 0
	for i := 0; i < sample; i++ {
		p := paths[i]
		thumbPath := cache.ThumbnailPath(p, bucket)
		if _, err := os.Stat(thumbPath); err != nil {
			tilesMissing++
			continue
		}
		seq := pool.KittyTile(p, bucket, cellCols, cellRows, genqueue.PriVisible)
		if seq == "" {
			tilesEmpty++
			continue
		}
		tilesOK++
	}
	step("kitty_tile_emit", tilesOK > 0,
		logger.F("sample", sample),
		logger.F("tiles_ok", tilesOK),
		logger.F("tiles_thumb_missing", tilesMissing),
		logger.F("tiles_cache_empty_after_wait", tilesEmpty),
	)

	// 5) For the first videofile in the sample, also test the GIF +
	// kitty animation pipeline.
	for i := 0; i < sample; i++ {
		p := paths[i]
		if !videoExts[strings.ToLower(filepath.Ext(p))] {
			continue
		}
		gifPath := cache.GifPath(p, bucket, cfg.GifMaxFrames)
		gifExists := false
		gifSize := int64(0)
		if st, err := os.Stat(gifPath); err == nil {
			gifExists = true
			gifSize = st.Size()
		}
		anim := pool.KittyAnim(p, bucket, cfg.GifMaxFrames, cellCols, cellRows, genqueue.PriVisible)
		nFrames := 0
		firstLen := 0
		if anim != nil {
			nFrames = len(anim.Frames)
			if nFrames > 0 {
				firstLen = len(anim.Frames[0])
			}
		}
		step("kitty_anim_emit", gifExists && anim != nil && nFrames > 0,
			logger.F("path", p),
			logger.F("gif_path", gifPath),
			logger.F("gif_exists", gifExists),
			logger.F("gif_size_b", gifSize),
			logger.F("anim_frames", nFrames),
			logger.F("first_frame_len", firstLen),
		)
		break
	}

	logger.Event("selftest_summary",
		logger.F("pass", pass),
		logger.F("root", rootPath),
		logger.F("files_scanned", len(paths)),
		logger.F("sample", sample),
		logger.F("tiles_ok", tilesOK),
		logger.F("encoder_callbacks", encReady.Load()),
		logger.F("elapsed_ms", time.Since(t0).Milliseconds()),
	)
	if pass {
		fmt.Println("selftest: PASS")
		return 0
	}
	fmt.Println("selftest: FAIL — see /tmp/randomvideo.log")
	return 2
}

func errStrSelf(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
