// Package genqueue runs ffmpeg-driven thumbnail and GIF generation off the
// UI goroutine. Workers are bounded by a semaphore sized to the configured
// CPU budget so the host stays responsive while the cache fills.
package genqueue

import (
	"fmt"
	"runtime"
	"sync"

	"randomvideo/internal/config"
	"randomvideo/internal/logger"
	"randomvideo/internal/thumb"
)

// Kind is the job type the pool can run.
type Kind int

const (
	// KindThumb produces a still JPEG at the requested bucket width.
	KindThumb Kind = iota
	// KindGif produces a 3s animated GIF preview for video files.
	KindGif
)

// Pool dedups + throttles asynchronous thumbnail/GIF generation. A single
// pool is owned by App; the renderer calls Request for every visible-or-
// near-visible cell each frame, dedup keeps the caller cheap.
type Pool struct {
	cfg      config.AppConfig
	sem      chan struct{}
	inflight sync.Map
	onReady  func()
}

// New starts a pool sized to runtime.NumCPU() × cfg.MaxCPUPercent / 100,
// clamped to [1, 8]. onReady is called once per successful job and is
// expected to wake the renderer so the freshly cached file can be drawn.
func New(cfg config.AppConfig, onReady func()) *Pool {
	workers := runtime.NumCPU() * cfg.MaxCPUPercent / 100
	if workers < 1 {
		workers = 1
	}
	if workers > 8 {
		workers = 8
	}
	logger.Logf("genqueue: %d workers", workers)
	return &Pool{
		cfg:     cfg,
		sem:     make(chan struct{}, workers),
		onReady: onReady,
	}
}

func keyOf(path string, kind Kind, bucket int) string {
	return fmt.Sprintf("%d|w%d|%s", kind, bucket, path)
}

// Request enqueues a generation job if one is not already in flight for
// the same (path, kind, bucket). Returns immediately; actual work runs in
// a worker goroutine that blocks on the pool semaphore.
func (p *Pool) Request(path string, kind Kind, bucket int) {
	if path == "" || bucket <= 0 {
		return
	}
	key := keyOf(path, kind, bucket)
	if _, busy := p.inflight.LoadOrStore(key, true); busy {
		return
	}
	go func() {
		defer p.inflight.Delete(key)
		p.sem <- struct{}{}
		defer func() { <-p.sem }()

		var err error
		switch kind {
		case KindThumb:
			_, err = thumb.Generate(path, p.cfg, bucket)
		case KindGif:
			_, err = thumb.GenerateGif(path, p.cfg, bucket)
		}
		if err != nil {
			logger.Logf("genqueue %d %s w%d: %v", kind, path, bucket, err)
			return
		}
		if p.onReady != nil {
			p.onReady()
		}
	}()
}
