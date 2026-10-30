// Package genqueue runs ffmpeg-driven thumbnail/GIF generation and the
// CPU-bound kitty image/animation encoding off the UI goroutine.
//
// The pool is split into two stages — an ffmpeg stage and an encoding
// stage — each with its own fixed worker pool. Within every stage,
// jobs flow through two priority channels: a visible queue (pri=0,
// what the user is looking at right now) and an ahead queue (pri=1,
// look-ahead into the not-yet-visible scroll range). Workers always
// drain the visible channel first via a non-blocking probe, only
// falling back to the ahead channel when the visible queue is empty.
// That guarantees the cells under the cursor finish before far-away
// thumbnails consume worker slots.
//
// Encoded escape strings live in bounded LRU caches owned by the pool;
// the renderer only ever reads through KittyTile / KittyAnim, which
// look up the cache and schedule a background encode on miss. The
// renderer never decodes or encodes images itself.
package genqueue

import (
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"randomvideo/internal/cache"
	"randomvideo/internal/config"
	"randomvideo/internal/logger"
)

// Kind is the ffmpeg job type the pool can run.
type Kind int

const (
	// KindThumb produces a still JPEG at the requested bucket width.
	KindThumb Kind = iota
	// KindGif produces a 3 s animated GIF preview for video files.
	KindGif
)

// Priority controls visibility tier. The pool maps (kind, pri) onto one
// of four internal queues per stage:
//
//	queue 0 = thumb-still / tile-encode for the visible window
//	queue 1 = thumb-still / tile-encode for the look-ahead window
//	queue 2 = gif / anim-encode for the visible window
//	queue 3 = gif / anim-encode for the look-ahead window
//
// Workers drain strictly top-down: every visible still finishes before
// any look-ahead still starts, every still finishes before any GIF
// starts. This matches the DoD: the user sees stills first; animation
// fades in as encoders catch up.
const (
	PriVisible = 0
	PriAhead   = 1
)

const (
	// Worker ceilings. ffmpeg jobs are a mix of seek, decode and
	// scale — partly I/O-bound, partly single-threaded CPU — so
	// oversubscribing the core count pays off on a cold directory,
	// which is the case the user waits on. The encode stage is pure
	// CPU (scale + deflate) and gets half the cores.
	ffmpegMaxWorkers = 16
	encodeMaxWorkers = 8

	// tileCacheCap bounds the LRU of encoded stills. Tiles are now
	// pre-scaled to the cell box before compression (~0.2-0.4 MB of
	// base64 each instead of the ~2.4 MB a full 640x960 thumbnail
	// used to cost), so 512 entries cap the cache at roughly 150 MB
	// while covering many pages worth of scrolling and zooming.
	tileCacheCap = 512

	// animCacheCap is deliberately small: one bundle holds every
	// frame of a GIF preview, so a 10-frame entry is ~1.5 MB. Only
	// the cursor cell ever animates, so a handful of recently
	// visited videos is all the cache needs to make a back-and-forth
	// instant.
	animCacheCap = 64

	// tileAnyCap bounds the "last encoding per source path" index
	// that backs the never-black fallback. Entries are pointers to
	// strings the LRU may already have evicted, so this is what keeps
	// a previously-drawn cell displayable after a zoom or a modal.
	tileAnyCap = 4096

	queueCap = 8192
)

// Tile quality ranks returned by BestTile, ordered so the renderer can
// compare them numerically and only ever upgrade a cell.
const (
	QNone  = 0 // nothing available
	QStale = 1 // an encoding from another geometry/bucket — correct picture, wrong size
	QSub   = 2 // fast first-paint bucket at the current geometry
	QOpt   = 3 // display-quality bucket at the current geometry
)

// Pool dedups + throttles asynchronous thumbnail/GIF generation and the
// kitty-encoding stage. A single pool is owned by App; the renderer calls
// the lookup methods every frame and dedup keeps the caller cheap.
type Pool struct {
	cfg config.AppConfig

	// Four-tier priority queues per stage. See the Priority constants for
	// the (kind, pri) → queue index mapping.
	ffQ  [4]chan ffJob
	encQ [4]chan encJob

	inflight      sync.Map // dedup key → *inflightVal
	inflightCount atomic.Int64

	// Monotonic generation counter. Bumped on every job push and on
	// every promotion so workers can detect stale queue entries from
	// before a promotion and silently drop them.
	generation atomic.Uint64

	onFFReady  func()
	onEncReady func()

	tileMu  sync.Mutex
	tileLRU *lruCache
	// tileAny remembers the most recent encoding per SOURCE path,
	// independent of bucket and cell box. It is the guarantee behind
	// "a computed thumbnail is never black again": after a zoom, a
	// page flip or a modal round-trip the renderer can always
	// re-transmit this and let the terminal scale it, while the
	// correctly-sized encode is still being produced.
	tileAny      map[string]*TileEnc
	tileAnyOrder []string

	animMu  sync.Mutex
	animLRU *lruCache

	// Terminal cell size in pixels, published by the app once the
	// terminal has been queried. Encoders turn a cell box into the
	// pixel box they scale to. Defaults to a conventional 8x16 cell
	// so a pool created before detection still produces sane tiles.
	cellPxW atomic.Int32
	cellPxH atomic.Int32

	// Live counters for the UI activity indicators. Split per-stage AND
	// per-kind so the LEDs can distinguish "all thumbnails done, gifs
	// still cooking" from a generic "encoder is idle".
	thumbFFInflight atomic.Int32 // KindThumb queued+running
	gifFFInflight   atomic.Int32 // KindGif   queued+running
	thumbFFDone     atomic.Int64
	gifFFDone       atomic.Int64
	tileEncInflight atomic.Int32 // tile encode queued+running
	animEncInflight atomic.Int32 // anim encode queued+running
	tileEncDone     atomic.Int64
	animEncDone     atomic.Int64
	ffmpegFailed    atomic.Int64
	encodeFailed    atomic.Int64

	// Per-priority inflight for the gif pipeline. Lets the
	// background-cache goroutine wait until the user's viewport
	// (PriVisible) is fully done before flooding the queue with
	// directory-wide gif generation.
	gifFFViewInflight   atomic.Int32 // KindGif + PriVisible
	animEncViewInflight atomic.Int32 // anim encode + PriVisible

	// Per-source completion sets. The thumb LED needs to answer "do
	// we have at least one cached thumbnail for every source file in
	// the current directory?" — that's a different question than
	// "how many ffmpeg jobs finished". Maps store source paths
	// already covered; the matching atomic counters give an O(1)
	// readout for the LEDs.
	thumbSrcSeen  sync.Map // source path → struct{}
	gifSrcSeen    sync.Map
	thumbSrcCount atomic.Int64
	gifSrcCount   atomic.Int64

	// Per-operation completion sets for the progress counters: unique
	// source paths covered by each concrete pipeline operation. The
	// optimal-thumb set is keyed per bucket because a zoom change is a
	// new operation with its own coverage. Guarded by srcMu — updates
	// happen once per finished ffmpeg job, reads once per frame.
	srcMu        sync.Mutex
	subSrcSeen   map[string]struct{}
	optSrcSeen   map[int]map[string]struct{}
	gifLoSrcSeen map[string]struct{}
	gifHiSrcSeen map[string]struct{}

	// Last job snapshot — what a worker started most recently. Read by
	// the renderer once per frame for the "creating thumbnail/gif/…"
	// activity strip.
	lastMu  sync.Mutex
	lastJob LastJob
}

// LastJob captures the most recently started worker job, used by the
// renderer to show "what is the pool doing right now" without polling
// individual workers.
type LastJob struct {
	Kind    string // "thumb", "gif", "tile", "anim"
	Path    string
	Started time.Time
}

// Stats is a renderer-friendly snapshot of pool counters split per
// stage AND per kind so the UI's three LEDs (Scan / Thumb / Gif) can
// tell "all thumbnails done, gifs still cooking" apart from a flat
// "encoder is idle".
type Stats struct {
	ThumbFFInflight int32 // KindThumb queued+running
	GifFFInflight   int32 // KindGif   queued+running
	ThumbFFDone     int64
	GifFFDone       int64
	TileEncInflight int32 // tile encode queued+running
	AnimEncInflight int32 // anim encode queued+running
	TileEncDone     int64
	AnimEncDone     int64
	FFFailed        int64
	EncFailed       int64
	InflightTot     int64
}

// Stats returns a snapshot of all live counters.
func (p *Pool) Stats() Stats {
	return Stats{
		ThumbFFInflight: p.thumbFFInflight.Load(),
		GifFFInflight:   p.gifFFInflight.Load(),
		ThumbFFDone:     p.thumbFFDone.Load(),
		GifFFDone:       p.gifFFDone.Load(),
		TileEncInflight: p.tileEncInflight.Load(),
		AnimEncInflight: p.animEncInflight.Load(),
		TileEncDone:     p.tileEncDone.Load(),
		AnimEncDone:     p.animEncDone.Load(),
		FFFailed:        p.ffmpegFailed.Load(),
		EncFailed:       p.encodeFailed.Load(),
		InflightTot:     p.inflightCount.Load(),
	}
}

// ThumbWorkInflight returns the combined "anything thumbnail-related is
// in flight" count: ffmpeg-thumb + tile-encode. Drives the LED.
func (p *Pool) ThumbWorkInflight() int32 {
	return p.thumbFFInflight.Load() + p.tileEncInflight.Load()
}

// GifWorkInflight returns the combined "anything gif-related is in
// flight" count: ffmpeg-gif + anim-encode. Drives the LED.
func (p *Pool) GifWorkInflight() int32 {
	return p.gifFFInflight.Load() + p.animEncInflight.Load()
}

// GifViewportInflight returns the number of PriVisible gif jobs (ffmpeg
// + anim-encode) currently queued or running. The background-cache
// goroutine polls this to decide when it's safe to flood the queue
// with directory-wide gif generation: it waits for the viewport's
// gif pipeline to drain before starting its own pass, so the user's
// visible cells get their animation first.
func (p *Pool) GifViewportInflight() int32 {
	return p.gifFFViewInflight.Load() + p.animEncViewInflight.Load()
}

// ThumbSrcDone / GifSrcDone return the number of unique source paths
// that have at least one cached thumbnail / gif. The LED in the top-
// right turns green only when these reach the directory totals
// reported by the app.
func (p *Pool) ThumbSrcDone() int64 { return p.thumbSrcCount.Load() }
func (p *Pool) GifSrcDone() int64   { return p.gifSrcCount.Load() }

// ResetSrcCounters clears the per-source completion sets, e.g. when
// the user starts a new scan. Counters drop to zero so the LED logic
// re-evaluates against the new directory totals.
func (p *Pool) ResetSrcCounters() {
	p.thumbSrcSeen.Range(func(k, _ any) bool { p.thumbSrcSeen.Delete(k); return true })
	p.gifSrcSeen.Range(func(k, _ any) bool { p.gifSrcSeen.Delete(k); return true })
	p.thumbSrcCount.Store(0)
	p.gifSrcCount.Store(0)
	p.srcMu.Lock()
	p.subSrcSeen = nil
	p.optSrcSeen = nil
	p.gifLoSrcSeen = nil
	p.gifHiSrcSeen = nil
	p.srcMu.Unlock()
}

// markSrcDone records one finished ffmpeg job in the per-operation
// coverage set it belongs to: sub-bucket thumb, optimal thumb (per
// bucket), lo gif or hi gif.
func (p *Pool) markSrcDone(j ffJob) {
	p.srcMu.Lock()
	defer p.srcMu.Unlock()
	switch {
	case j.kind == KindThumb && j.bucket == p.cfg.FirstPreviewW:
		if p.subSrcSeen == nil {
			p.subSrcSeen = make(map[string]struct{})
		}
		p.subSrcSeen[j.path] = struct{}{}
	case j.kind == KindThumb:
		if p.optSrcSeen == nil {
			p.optSrcSeen = make(map[int]map[string]struct{})
		}
		set := p.optSrcSeen[j.bucket]
		if set == nil {
			set = make(map[string]struct{})
			p.optSrcSeen[j.bucket] = set
		}
		set[j.path] = struct{}{}
	case j.frames == p.cfg.GifMaxFramesHi && p.cfg.GifMaxFramesHi != p.cfg.GifMaxFrames:
		if p.gifHiSrcSeen == nil {
			p.gifHiSrcSeen = make(map[string]struct{})
		}
		p.gifHiSrcSeen[j.path] = struct{}{}
	default:
		if p.gifLoSrcSeen == nil {
			p.gifLoSrcSeen = make(map[string]struct{})
		}
		p.gifLoSrcSeen[j.path] = struct{}{}
	}
}

// SrcProgress reports how many unique source files each pipeline
// operation has covered so far: sub-bucket thumbs, optimal thumbs for
// the given bucket, lo gifs and hi gifs. Drives the per-operation
// progress counters in the activity strip.
func (p *Pool) SrcProgress(optBucket int) (sub, opt, gifLo, gifHi int) {
	p.srcMu.Lock()
	defer p.srcMu.Unlock()
	return len(p.subSrcSeen), len(p.optSrcSeen[optBucket]), len(p.gifLoSrcSeen), len(p.gifHiSrcSeen)
}

// LastJob returns a copy of the most recent worker job description.
func (p *Pool) LastJob() LastJob {
	p.lastMu.Lock()
	defer p.lastMu.Unlock()
	return p.lastJob
}

func (p *Pool) markJob(kind, path string) {
	p.lastMu.Lock()
	p.lastJob = LastJob{Kind: kind, Path: path, Started: time.Now()}
	p.lastMu.Unlock()
}

// inflightVal is the value stored in Pool.inflight. Tracks the highest
// priority any caller has requested for a given dedup key plus the
// generation of the job currently considered "live" for that key. A
// promotion (lower-pri Request followed by higher-pri Request) bumps
// the generation and re-enqueues at the higher priority; the original
// queue entry is now stale and gets dropped at pop time. Both fields
// are atomic so promotion (writer) and worker pop (reader) don't race
// on contents — pointer identity in sync.Map handles the map-level
// race separately.
//
// running is set by the one worker that claims the entry (claimJob).
// Without it a job already running at the old priority and its
// promoted copy could both pass the generation check and run, which
// ran ffmpeg / the encoder twice and decremented inflightCount twice
// for a single increment.
type inflightVal struct {
	pri        atomic.Int32
	generation atomic.Uint64
	running    atomic.Bool
}

// New starts the worker goroutines and returns a ready-to-use Pool.
//
// onFFReady fires once per successful ffmpeg job, so the renderer can
// re-schedule the encode stage; onEncReady fires once per successful
// encode (KittyTile/KittyAnim), signalling that a brand-new escape string
// is sitting in the cache and the next render must actually emit images
// even if the layout key did not change.
func New(cfg config.AppConfig, onFFReady, onEncReady func()) *Pool {
	// Pool size follows the machine, not cfg.MaxCPUPercent: the
	// percentage now paces only the directory walk. Thumbnail
	// generation is the thing the user is actively waiting for, so it
	// gets the whole box.
	ncpu := runtime.NumCPU()
	ff := clamp(ncpu, 2, ffmpegMaxWorkers)
	en := clamp(ncpu/2, 2, encodeMaxWorkers)
	logger.Event("pool_init",
		logger.F("ffmpeg_workers", ff),
		logger.F("encode_workers", en),
		logger.F("num_cpu", ncpu),
		logger.F("queue_cap", queueCap),
		logger.F("tile_cache_cap", tileCacheCap),
		logger.F("anim_cache_cap", animCacheCap),
	)
	p := &Pool{
		cfg:        cfg,
		onFFReady:  onFFReady,
		onEncReady: onEncReady,
		tileLRU:    newLRU(tileCacheCap),
		animLRU:    newLRU(animCacheCap),
		tileAny:    make(map[string]*TileEnc, tileAnyCap),
	}
	p.cellPxW.Store(8)
	p.cellPxH.Store(16)
	for i := range p.ffQ {
		p.ffQ[i] = make(chan ffJob, queueCap)
	}
	for i := range p.encQ {
		p.encQ[i] = make(chan encJob, queueCap)
	}
	for i := 0; i < ff; i++ {
		go p.ffmpegWorker()
	}
	for i := 0; i < en; i++ {
		go p.encodeWorker()
	}
	// Background cache-eviction goroutine: every 30 seconds it walks
	// ~/.cache/rv/thumbs and trims oldest .jpg / .gif files past the
	// configured caps. Cheap when below the limit (single readdir + a
	// couple of stat-equivalents) and keeps disk usage bounded without
	// having to think about it on the hot path.
	go func() {
		cache.EnforceLimits(cfg.ThumbCacheGB, cfg.GifCacheGB)
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for range t.C {
			cache.EnforceLimits(cfg.ThumbCacheGB, cfg.GifCacheGB)
		}
	}()
	return p
}

// Inflight returns the number of jobs currently queued or executing.
// Useful for headless / benchmark callers that want to wait until the
// cache phase has drained.
func (p *Pool) Inflight() int64 { return p.inflightCount.Load() }

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
