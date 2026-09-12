package scan

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"randomvideo/internal/config"
	"randomvideo/internal/logger"
)

const maxScanWorkers = 12

// FindConcurrent walks root recursively and sends matching items to
// results. The scan stops early if ctx is cancelled; results and done
// are closed when it finishes.
//
// cfg.MaxCPUPercent scales the number of concurrent directory readers.
// It used to ALSO insert a sleep after every directory, proportional to
// how long that directory took to read — at the default 50% that meant
// sleeping exactly as long as the walk itself, doubling the time before
// the user's files appeared. A directory walk is dominated by I/O
// latency, not CPU, so bounding the reader count is the honest way to
// keep the box responsive; the sleeps are gone.
func FindConcurrent(ctx context.Context, root, term string, results chan<- Result, done chan<- struct{}, cfg config.AppConfig) {
	exts := cfg.AllExtensions()
	termLower := strings.ToLower(term)

	pct := cfg.MaxCPUPercent
	if pct <= 0 || pct > 100 {
		pct = config.DefaultMaxCPUPercent
	}

	numCPU := runtime.NumCPU()
	workers := numCPU * pct / 100
	if workers < 2 {
		workers = 2
	}
	if workers > maxScanWorkers {
		workers = maxScanWorkers
	}

	logger.Event("scan_walk_start",
		logger.F("root", root),
		logger.F("filter", term),
		logger.F("workers", workers),
		logger.F("cpu_percent", pct),
	)

	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	startedAt := time.Now()

	var walk func(dir string)
	walk = func(dir string) {
		defer wg.Done()

		select {
		case <-ctx.Done():
			return
		default:
		}

		entries, err := os.ReadDir(dir)
		if err != nil {
			logger.Logf("scan ReadDir error %s: %v", dir, err)
			return
		}

		for _, e := range entries {
			fn := e.Name()
			if strings.HasPrefix(fn, ".") {
				continue
			}

			fullPath := filepath.Join(dir, fn)
			if e.IsDir() {
				wg.Add(1)
				go func(p string) {
					sem <- struct{}{}
					defer func() { <-sem }()
					walk(p)
				}(fullPath)
				continue
			}

			ext := strings.ToLower(filepath.Ext(fn))
			if !exts[ext] {
				continue
			}
			if termLower != "" && !strings.Contains(strings.ToLower(fn), termLower) {
				continue
			}

			var mtime time.Time
			if info, ierr := e.Info(); ierr == nil {
				mtime = info.ModTime()
			}
			select {
			case results <- Result{Title: fn, Path: fullPath, ModTime: mtime}:
			case <-ctx.Done():
				return
			}
		}
	}

	wg.Add(1)
	go walk(root)
	go func() {
		wg.Wait()
		close(results)
		close(done)
		logger.Event("scan_walk_done",
			logger.F("root", root),
			logger.F("duration_ms", time.Since(startedAt).Milliseconds()),
		)
	}()
}

// Start launches a scan goroutine and returns the result/done channels plus a
// cancel func. The caller must invoke cancel before starting another scan.
func Start(root, term string, cfg config.AppConfig) (<-chan Result, <-chan struct{}, context.CancelFunc) {
	results := make(chan Result, 500)
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	go FindConcurrent(ctx, root, term, results, done, cfg)
	return results, done, cancel
}
