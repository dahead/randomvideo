package scan

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"randomvideo/internal/config"
	"randomvideo/internal/logger"
)

const maxScanWorkers = 4

// FindConcurrent walks root recursively, sends matching items to results,
// and throttles CPU via per-directory sleeps based on cfg.MaxCPUPercent.
// The scan stops early if ctx is cancelled. results and done are closed when done.
func FindConcurrent(ctx context.Context, root, term string, results chan<- Result, done chan<- struct{}, cfg config.AppConfig) {
	exts := cfg.AllExtensions()
	termLower := strings.ToLower(term)

	pct := cfg.MaxCPUPercent
	if pct <= 0 || pct > 100 {
		pct = config.DefaultMaxCPUPercent
	}
	yieldRatio := float64(100-pct) / float64(pct)

	numCPU := runtime.NumCPU()
	workers := int(float64(numCPU) * float64(pct) / 100.0)
	if workers < 1 {
		workers = 1
	}
	if workers > maxScanWorkers {
		workers = maxScanWorkers
	}

	logger.Logf("scan start: root=%s term=%q workers=%d cpu=%d%%", root, term, workers, pct)

	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup

	var walk func(dir string)
	walk = func(dir string) {
		defer wg.Done()

		select {
		case <-ctx.Done():
			return
		default:
		}

		t0 := time.Now()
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

		// Throttle: sleep proportional to work time, with a 2ms minimum floor
		if yieldRatio > 0 {
			elapsed := time.Since(t0)
			sleep := time.Duration(float64(elapsed)*yieldRatio) + 2*time.Millisecond
			time.Sleep(sleep)
		}
	}

	wg.Add(1)
	go walk(root)
	go func() {
		wg.Wait()
		close(results)
		close(done)
		logger.Logf("scan complete")
	}()
}

// Start launches a scan goroutine and returns the first pump Cmd plus the raw
// channels so the caller can keep draining them across subsequent FileFoundMsgs.
// The returned cancel func must be invoked before starting another scan.
func Start(root, term string, cfg config.AppConfig) (tea.Cmd, <-chan Result, <-chan struct{}, context.CancelFunc) {
	results := make(chan Result, 500)
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	go FindConcurrent(ctx, root, term, results, done, cfg)
	return NextCmd(results, done), results, done, cancel
}

// NextCmd reads exactly one message from the active scan channels.
// Called once per FileFoundMsg to keep results flowing without re-launching the scan.
func NextCmd(results <-chan Result, done <-chan struct{}) tea.Cmd {
	return func() tea.Msg {
		select {
		case f, ok := <-results:
			if ok {
				return FileFoundMsg(f)
			}
			return DoneMsg{}
		case <-done:
			return DoneMsg{}
		}
	}
}
