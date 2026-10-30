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
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"randomvideo/internal/cache"
	"randomvideo/internal/config"
	"randomvideo/internal/hd"
	"randomvideo/internal/logger"
	"randomvideo/internal/thumb"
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

// ffJob is one queued ffmpeg unit (thumb or gif).
//
// frames is the gif frame count (0 for KindThumb). For KindGif it
// distinguishes the lo (5-frame) and hi (10-frame) stages — both go
// through the same worker, only the on-disk path and the ffmpeg
// `fps=` denominator change. Frames is part of the inflight dedup key
// so a hi gif doesn't suppress a lo gif of the same video.
//
// generation is the inflight-value's generation at queue-push time. A
// later promotion (PriAhead → PriVisible for the same key) bumps the
// inflight value's generation and pushes a fresh job into the higher
// priority queue. The worker compares generations on pop and silently
// drops any entry that's no longer the current one — that's how a
// promoted job overtakes the stale one without us needing to pluck
// items out of FIFO channels.
type ffJob struct {
	path        string
	kind        Kind
	bucket      int
	frames      int // KindGif only; 0 for KindThumb
	pri         int // PriVisible | PriAhead | PriUpgrade
	generation  uint64
	inflightKey string
}

// encJob is one queued kitty-encoding unit (tile or animation).
//
// srcPath is the *source* media file (.mp4 / .jpg / …), not the
// generated cache file. It feeds the kitty image id so a tile and a
// later-arriving animation for the same source share one id and replace
// each other in place — without that the renderer stacked two
// independent kitty placements at the same cell, which produced the
// "thumbnail goes black while gif is still loading" flicker.
//
// generation behaves the same as ffJob.generation — a stale entry
// from a pre-promotion enqueue is discarded on pop.
type encJob struct {
	isAnim      bool
	srcPath     string
	fsPath      string // resolved thumbPath or gifPath on disk
	tileK       tileKey
	animK       animKey
	pri         int // PriVisible | PriAhead (for animEncViewInflight bookkeeping)
	generation  uint64
	inflightKey string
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
	// ~/.rv_cache/thumbs and trims oldest .jpg / .gif files past the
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

// ffQueueIdx and encQueueIdx map a (kind, pri) tuple onto the strictly
// ordered priority slots. The order matches the project DoD:
//
//	Q0 = viewport thumbs (sub + optimal)
//	Q1 = viewport gifs
//	Q2 = look-ahead / background thumbs
//	Q3 = look-ahead / background gifs
//
// Workers drain Q0 → Q3 strictly: every visible thumbnail finishes,
// then every visible gif, THEN look-ahead/background catches up.
// That's why the pri (visibility) is the major axis and the kind
// (thumb vs gif) is the minor axis — the user wants animation in
// the cells they are looking at NOW before background work for
// cells they may never see.
func ffQueueIdx(kind Kind, pri int) int {
	base := 0
	if pri == PriAhead {
		base = 2
	}
	if kind == KindGif {
		return base + 1
	}
	return base
}

func encQueueIdx(isAnim bool, pri int) int {
	base := 0
	if pri == PriAhead {
		base = 2
	}
	if isAnim {
		return base + 1
	}
	return base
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

// ffmpegWorker pulls one ffmpeg job at a time, draining the four
// priority queues strictly top-down via nested non-blocking probes.
// Only when every higher-priority queue is empty will the worker block
// on the next tier.
func (p *Pool) ffmpegWorker() {
	for {
		select {
		case j := <-p.ffQ[0]:
			p.runFF(j)
		default:
			select {
			case j := <-p.ffQ[0]:
				p.runFF(j)
			case j := <-p.ffQ[1]:
				p.runFF(j)
			default:
				select {
				case j := <-p.ffQ[0]:
					p.runFF(j)
				case j := <-p.ffQ[1]:
					p.runFF(j)
				case j := <-p.ffQ[2]:
					p.runFF(j)
				default:
					select {
					case j := <-p.ffQ[0]:
						p.runFF(j)
					case j := <-p.ffQ[1]:
						p.runFF(j)
					case j := <-p.ffQ[2]:
						p.runFF(j)
					case j := <-p.ffQ[3]:
						p.runFF(j)
					}
				}
			}
		}
	}
}

// claimJob returns the inflight entry for key when it still has the
// generation we were enqueued with and no other worker has claimed it;
// the caller then owns the job and its bookkeeping. A promoted job
// overwrites the entry's generation, so the original queue entry pops
// as stale; a copy that pops while the entry already runs is dropped
// too. Dropped jobs have no bookkeeping side effects.
func (p *Pool) claimJob(key string, gen uint64) *inflightVal {
	v, ok := p.inflight.Load(key)
	if !ok {
		return nil
	}
	val := v.(*inflightVal)
	if val.generation.Load() != gen || !val.running.CompareAndSwap(false, true) {
		return nil
	}
	return val
}

func (p *Pool) runFF(j ffJob) {
	// Stale-generation check: a higher-priority promotion has
	// overtaken us. Drop silently — bookkeeping for the original
	// low-pri push still matches the active (promoted) entry, so
	// we must NOT decrement counters here.
	val := p.claimJob(j.inflightKey, j.generation)
	if val == nil {
		return
	}
	defer func() {
		// j.pri reflects what the worker BELIEVED when it popped;
		// the promoted entry's effective pri may differ. Use the
		// CURRENT pri stored in inflight for view-inflight bookkeeping
		// because that's what the promotion path incremented. Read it
		// before the entry is deleted.
		effPri := int(val.pri.Load())
		p.inflight.CompareAndDelete(j.inflightKey, val)
		p.inflightCount.Add(-1)
		if j.kind == KindGif {
			p.gifFFInflight.Add(-1)
			if effPri == PriVisible {
				p.gifFFViewInflight.Add(-1)
			}
		} else {
			p.thumbFFInflight.Add(-1)
		}
	}()

	kindLabel := "thumb"
	if j.kind == KindGif {
		kindLabel = "gif"
	}
	p.markJob(kindLabel, j.path)

	var err error
	switch j.kind {
	case KindThumb:
		_, err = thumb.Generate(j.path, p.cfg, j.bucket)
	case KindGif:
		_, err = thumb.GenerateGif(j.path, p.cfg, j.bucket, j.frames)
	}
	if err != nil {
		p.ffmpegFailed.Add(1)
		logger.Error("ffmpeg job failed", err,
			logger.F("kind", int(j.kind)),
			logger.F("path", j.path),
			logger.F("bucket", j.bucket),
		)
		return
	}
	p.markSrcDone(j)
	if j.kind == KindGif {
		p.gifFFDone.Add(1)
		// First time we cache anything for this video → bump the
		// per-source counter that drives the gif LED.
		if _, loaded := p.gifSrcSeen.LoadOrStore(j.path, struct{}{}); !loaded {
			p.gifSrcCount.Add(1)
		}
	} else {
		p.thumbFFDone.Add(1)
		if _, loaded := p.thumbSrcSeen.LoadOrStore(j.path, struct{}{}); !loaded {
			p.thumbSrcCount.Add(1)
		}
	}
	if p.onFFReady != nil {
		p.onFFReady()
	}
}

// Request enqueues an ffmpeg job (KindThumb or KindGif) at the given
// priority. For KindGif, frames distinguishes the lo (5-frame fast
// first paint) vs hi (10-frame upgrade) stages — both have separate
// on-disk paths and separate inflight slots. Pass 0 for KindThumb.
//
// Returns immediately. The return value is false only on the warm-
// cache fast path (output already on disk, no work to do) — callers
// that pace themselves between requests can skip the pause on false.
// Re-requesting the same (path, kind, bucket, frames) while one is in
// flight is a no-op (dedup); when the queue is full at the requested
// priority the request is dropped silently — the next render
// iteration will re-issue it.
//
// Fast path: if the output file is already on disk we return without
// touching inflight or queue state. Skipping the worker-pool round-
// trip for cache hits is a major perf win — without this, every grid
// render re-issued thumb generation for every visible cell, the
// worker hit thumb.Generate's early-return, and ffmpegDone ticked up
// thousands of times per second on a warm cache. The hit still counts
// as coverage for SrcProgress, otherwise a restart on a fully cached
// directory would show the progress counters stuck at 0 forever.
func (p *Pool) Request(path string, kind Kind, bucket, frames, pri int) bool {
	return p.request(nil, path, kind, bucket, frames, pri)
}

// RequestWait behaves like Request but, instead of dropping the job
// when its priority queue is full, blocks until there is room (or ctx
// is cancelled). The directory-wide warm pass uses this: it wants every
// file in the directory covered exactly once, and used to pace itself
// with fixed sleeps to avoid the drop — 5 ms per file, i.e. 20 seconds
// of pure sleeping for a 4000-file directory before the first
// background thumbnail was even requested. Back-pressure does the same
// job without the wait.
func (p *Pool) RequestWait(ctx context.Context, path string, kind Kind, bucket, frames, pri int) bool {
	return p.request(ctx, path, kind, bucket, frames, pri)
}

// request is the shared implementation. A non-nil ctx switches the
// queue push from "drop when full" to "block until there is room".
func (p *Pool) request(ctx context.Context, path string, kind Kind, bucket, frames, pri int) bool {
	if path == "" || bucket <= 0 {
		return false
	}
	var outPath string
	switch kind {
	case KindThumb:
		outPath = cache.ThumbnailPath(path, bucket)
	case KindGif:
		outPath = cache.GifPath(path, bucket, frames)
	}
	if outPath != "" {
		if _, err := os.Stat(outPath); err == nil {
			p.markSrcDone(ffJob{path: path, kind: kind, bucket: bucket, frames: frames})
			return false
		}
	}
	key := fmt.Sprintf("ff|%d|w%d|f%d|%s", kind, bucket, frames, path)
	gen := p.generation.Add(1)
	val := &inflightVal{}
	val.pri.Store(int32(pri))
	val.generation.Store(gen)
	if existing, loaded := p.inflight.LoadOrStore(key, val); loaded {
		// Dedup: a job for this key is already inflight. If the new
		// request is at the same or lower priority (PriAhead while
		// existing is PriVisible), we have nothing to add. If it's a
		// PROMOTION (PriVisible while existing is PriAhead), bump the
		// generation, swap pri, and re-enqueue at the higher priority
		// so the new job can overtake the strict-drain backlog. The
		// stale low-pri queue entry will get dropped at pop time
		// because its generation no longer matches inflight's.
		ev := existing.(*inflightVal)
		oldPri := int(ev.pri.Load())
		if pri >= oldPri || ev.running.Load() {
			return true
		}
		oldGen := ev.generation.Load()
		ev.pri.Store(int32(pri))
		ev.generation.Store(gen)
		// Bookkeeping: the original low-pri push counted KindGif as
		// PriAhead (no view-inflight bump). The promoted high-pri
		// run will decrement view-inflight on completion, so we need
		// to balance that with a +1 here.
		if kind == KindGif && pri == PriVisible && oldPri != PriVisible {
			p.gifFFViewInflight.Add(1)
		}
		j := ffJob{path: path, kind: kind, bucket: bucket, frames: frames, pri: pri, generation: gen, inflightKey: key}
		if p.pushFF(ctx, ffQueueIdx(kind, pri), j) {
			logger.Event("ff_promoted",
				logger.F("kind", int(kind)),
				logger.F("path", path),
				logger.F("from_pri", oldPri),
				logger.F("to_pri", pri),
			)
		} else {
			// New high-pri queue is full; revert generation so the
			// stale low-pri job (which carries oldGen) is still
			// recognised as live and runs to completion. Pri stays
			// at the new high value so the worker's bookkeeping for
			// view-inflight matches what we incremented above.
			ev.generation.Store(oldGen)
			ev.pri.Store(int32(oldPri))
			if kind == KindGif && pri == PriVisible && oldPri != PriVisible {
				p.gifFFViewInflight.Add(-1)
			}
		}
		return true
	}
	p.inflightCount.Add(1)
	if kind == KindGif {
		p.gifFFInflight.Add(1)
		if pri == PriVisible {
			p.gifFFViewInflight.Add(1)
		}
	} else {
		p.thumbFFInflight.Add(1)
	}

	j := ffJob{path: path, kind: kind, bucket: bucket, frames: frames, pri: pri, generation: gen, inflightKey: key}
	if !p.pushFF(ctx, ffQueueIdx(kind, pri), j) {
		// Queue full (or ctx cancelled): drop the request. The renderer
		// re-issues visible cells on the next frame; the background
		// pass uses RequestWait and therefore never lands here.
		p.inflight.Delete(key)
		p.inflightCount.Add(-1)
		if kind == KindGif {
			p.gifFFInflight.Add(-1)
			if pri == PriVisible {
				p.gifFFViewInflight.Add(-1)
			}
		} else {
			p.thumbFFInflight.Add(-1)
		}
	}
	return true
}

// pushFF enqueues j into ffQ[idx]. With ctx == nil the push is
// non-blocking (drop when full); with a ctx it blocks until the queue
// has room or the context is cancelled.
func (p *Pool) pushFF(ctx context.Context, idx int, j ffJob) bool {
	if ctx == nil {
		select {
		case p.ffQ[idx] <- j:
			return true
		default:
			return false
		}
	}
	select {
	case p.ffQ[idx] <- j:
		return true
	case <-ctx.Done():
		return false
	}
}

// tileKey + animKey index the encoded-string LRUs. cellCols/cellRows are
// part of the key because the same source thumbnail at a different cell
// box produces a different escape sequence.
type tileKey struct {
	thumbPath string
	cellCols  uint32
	cellRows  uint32
}

type animKey struct {
	// gifPath already encodes (bucket, frames) via cache.GifPath, so
	// the lo and hi versions of one source land in distinct LRU slots
	// without needing an explicit frames field on the key.
	gifPath  string
	cellCols uint32
	cellRows uint32
}

// TileEnc is a fully encoded kitty tile: the a=t escape that uploads
// the pixels under ID, plus the pixel size the payload actually has
// after pre-scaling. The renderer emits Transmit and then a placement
// derived from PxW/PxH, so tiles keep their aspect ratio.
//
// Transmitting on every draw (rather than placing by id alone) is
// deliberate: terminals are free to drop image data that has no
// placement — ghostty does — and a cell that goes black because the
// terminal forgot our pixels is the one failure mode this project does
// not tolerate. A pre-scaled tile is small enough that re-sending it is
// cheaper than the bookkeeping needed to avoid it.
type TileEnc struct {
	ID       uint32
	Transmit string
	PxW      int
	PxH      int
}

// SetCellPixels publishes the terminal's character cell size so the
// encoders know how many pixels a cell box is worth.
func (p *Pool) SetCellPixels(w, h int) {
	if w > 0 {
		p.cellPxW.Store(int32(w))
	}
	if h > 0 {
		p.cellPxH.Store(int32(h))
	}
}

// pixelBox converts a cell box into the pixel box a tile is scaled to.
func (p *Pool) pixelBox(cellCols, cellRows uint32) (int, int) {
	return int(cellCols) * int(p.cellPxW.Load()), int(cellRows) * int(p.cellPxH.Load())
}

// BestTile is the renderer's single entry point for "what can I show
// for this file right now?". It returns the best available encoding
// plus its quality rank and schedules whatever is missing:
//
//	QOpt   — display-quality bucket, encoded for exactly this cell box
//	QSub   — fast first-paint bucket at this cell box
//	QStale — an older encoding of the same file (other bucket or cell
//	         box); the picture is right, the terminal scales it
//	QNone  — nothing has ever been encoded for this file
//
// The QStale rung is what makes a zoom or a modal round-trip free of
// black cells: the moment a file has been encoded once, something
// showable exists forever after.
func (p *Pool) BestTile(path string, bucket, subBucket int, cellCols, cellRows uint32, pri int) (*TileEnc, int) {
	if path == "" || cellCols == 0 || cellRows == 0 {
		return nil, QNone
	}
	if t := p.KittyTile(path, bucket, cellCols, cellRows, pri); t != nil {
		return t, QOpt
	}
	if subBucket > 0 && subBucket != bucket {
		if t := p.KittyTile(path, subBucket, cellCols, cellRows, pri); t != nil {
			return t, QSub
		}
	}
	p.tileMu.Lock()
	t := p.tileAny[path]
	p.tileMu.Unlock()
	if t != nil {
		return t, QStale
	}
	return nil, QNone
}

// KittyIDFor exposes the stable kitty image id the pool derives for a
// source path, so the renderer can issue placement commands for data
// the terminal already holds without needing a cache hit.
func KittyIDFor(path string) uint32 { return gifKittyID(path) }

// KittyTile returns the cached transmit-once encoding for the static
// thumbnail of path at the given bucket and cell box. On a miss it
// schedules a background encode at the given priority (if the source
// thumbnail file exists) and returns nil.
func (p *Pool) KittyTile(path string, bucket int, cellCols, cellRows uint32, pri int) *TileEnc {
	if path == "" || cellCols == 0 || cellRows == 0 {
		return nil
	}
	thumbPath := cache.ThumbnailPath(path, bucket)
	key := tileKey{thumbPath: thumbPath, cellCols: cellCols, cellRows: cellRows}

	p.tileMu.Lock()
	if v, ok := p.tileLRU.get(key); ok {
		p.tileMu.Unlock()
		if t, ok := v.(*TileEnc); ok {
			return t
		}
		return nil
	}
	p.tileMu.Unlock()

	if _, err := os.Stat(thumbPath); err != nil {
		return nil
	}
	p.scheduleTileEncode(path, thumbPath, key, pri)
	return nil
}

// noteTileAny records enc as the newest encoding for srcPath and trims
// the index when it outgrows its cap.
func (p *Pool) noteTileAny(srcPath string, enc *TileEnc) {
	if _, exists := p.tileAny[srcPath]; !exists {
		p.tileAnyOrder = append(p.tileAnyOrder, srcPath)
	}
	p.tileAny[srcPath] = enc
	if len(p.tileAnyOrder) <= tileAnyCap {
		return
	}
	// Drop the oldest eighth in one sweep so the compaction cost is
	// amortised across many inserts.
	drop := tileAnyCap / 8
	for _, old := range p.tileAnyOrder[:drop] {
		if p.tileAny[old] == nil {
			continue
		}
		delete(p.tileAny, old)
	}
	p.tileAnyOrder = append([]string(nil), p.tileAnyOrder[drop:]...)
}

func (p *Pool) scheduleTileEncode(srcPath, thumbPath string, key tileKey, pri int) {
	jkey := fmt.Sprintf("etile|%dx%d|%s", key.cellCols, key.cellRows, thumbPath)
	gen := p.generation.Add(1)
	val := &inflightVal{}
	val.pri.Store(int32(pri))
	val.generation.Store(gen)
	if existing, loaded := p.inflight.LoadOrStore(jkey, val); loaded {
		ev := existing.(*inflightVal)
		oldPri := int(ev.pri.Load())
		if pri >= oldPri || ev.running.Load() {
			return
		}
		oldGen := ev.generation.Load()
		ev.pri.Store(int32(pri))
		ev.generation.Store(gen)
		j := encJob{
			isAnim:      false,
			srcPath:     srcPath,
			fsPath:      thumbPath,
			tileK:       key,
			pri:         pri,
			generation:  gen,
			inflightKey: jkey,
		}
		select {
		case p.encQ[encQueueIdx(false, pri)] <- j:
		default:
			ev.generation.Store(oldGen)
			ev.pri.Store(int32(oldPri))
		}
		return
	}
	p.inflightCount.Add(1)
	p.tileEncInflight.Add(1)

	j := encJob{
		isAnim:      false,
		srcPath:     srcPath,
		fsPath:      thumbPath,
		tileK:       key,
		pri:         pri,
		generation:  gen,
		inflightKey: jkey,
	}
	select {
	case p.encQ[encQueueIdx(false, pri)] <- j:
	default:
		p.inflight.Delete(jkey)
		p.inflightCount.Add(-1)
		p.tileEncInflight.Add(-1)
	}
}

// KittyAnim returns the cached AnimFrames bundle for the GIF preview of
// path at the given bucket, frame count and cell box. frames selects
// between the lo (5-frame, viewport-fast) and hi (10-frame, smooth
// upgrade) variants — different on-disk gifs, different LRU slots.
//
// Behaviour mirrors KittyTile: cache hit → *AnimFrames, miss with
// on-disk GIF → schedule the encode and return nil, miss without
// on-disk GIF → nil (caller still needs to Request(KindGif, ...) to
// produce the source GIF).
//
// The renderer is responsible for advancing through Frames[] on its own
// tick — terminal-side animation (a=a) is not used because ghostty
// silently ignores it; see C42 in BUGS.md.
func (p *Pool) KittyAnim(path string, bucket, frames int, cellCols, cellRows uint32, pri int) *hd.AnimFrames {
	if path == "" || cellCols == 0 || cellRows == 0 {
		return nil
	}
	gifPath := cache.GifPath(path, bucket, frames)
	key := animKey{gifPath: gifPath, cellCols: cellCols, cellRows: cellRows}

	p.animMu.Lock()
	if v, ok := p.animLRU.get(key); ok {
		p.animMu.Unlock()
		if a, ok := v.(*hd.AnimFrames); ok {
			return a
		}
		return nil
	}
	p.animMu.Unlock()

	if _, err := os.Stat(gifPath); err != nil {
		return nil
	}
	p.scheduleAnimEncode(path, gifPath, key, pri)
	return nil
}

func (p *Pool) scheduleAnimEncode(srcPath, gifPath string, key animKey, pri int) {
	jkey := fmt.Sprintf("eanim|%dx%d|%s", key.cellCols, key.cellRows, gifPath)
	gen := p.generation.Add(1)
	val := &inflightVal{}
	val.pri.Store(int32(pri))
	val.generation.Store(gen)
	if existing, loaded := p.inflight.LoadOrStore(jkey, val); loaded {
		ev := existing.(*inflightVal)
		oldPri := int(ev.pri.Load())
		if pri >= oldPri || ev.running.Load() {
			return
		}
		oldGen := ev.generation.Load()
		ev.pri.Store(int32(pri))
		ev.generation.Store(gen)
		if pri == PriVisible && oldPri != PriVisible {
			p.animEncViewInflight.Add(1)
		}
		j := encJob{
			isAnim:      true,
			srcPath:     srcPath,
			fsPath:      gifPath,
			animK:       key,
			pri:         pri,
			generation:  gen,
			inflightKey: jkey,
		}
		select {
		case p.encQ[encQueueIdx(true, pri)] <- j:
		default:
			ev.generation.Store(oldGen)
			ev.pri.Store(int32(oldPri))
			if pri == PriVisible && oldPri != PriVisible {
				p.animEncViewInflight.Add(-1)
			}
		}
		return
	}
	p.inflightCount.Add(1)
	p.animEncInflight.Add(1)
	if pri == PriVisible {
		p.animEncViewInflight.Add(1)
	}

	j := encJob{
		isAnim:      true,
		srcPath:     srcPath,
		fsPath:      gifPath,
		animK:       key,
		pri:         pri,
		generation:  gen,
		inflightKey: jkey,
	}
	select {
	case p.encQ[encQueueIdx(true, pri)] <- j:
	default:
		p.inflight.Delete(jkey)
		p.inflightCount.Add(-1)
		p.animEncInflight.Add(-1)
		if pri == PriVisible {
			p.animEncViewInflight.Add(-1)
		}
	}
}

// encodeWorker mirrors ffmpegWorker: strict top-down drain of the four
// priority queues.
func (p *Pool) encodeWorker() {
	for {
		select {
		case j := <-p.encQ[0]:
			p.runEncode(j)
		default:
			select {
			case j := <-p.encQ[0]:
				p.runEncode(j)
			case j := <-p.encQ[1]:
				p.runEncode(j)
			default:
				select {
				case j := <-p.encQ[0]:
					p.runEncode(j)
				case j := <-p.encQ[1]:
					p.runEncode(j)
				case j := <-p.encQ[2]:
					p.runEncode(j)
				default:
					select {
					case j := <-p.encQ[0]:
						p.runEncode(j)
					case j := <-p.encQ[1]:
						p.runEncode(j)
					case j := <-p.encQ[2]:
						p.runEncode(j)
					case j := <-p.encQ[3]:
						p.runEncode(j)
					}
				}
			}
		}
	}
}

func (p *Pool) runEncode(j encJob) {
	val := p.claimJob(j.inflightKey, j.generation)
	if val == nil {
		return
	}
	defer func() {
		// Current pri, read before the entry is deleted — see runFF.
		effPri := int(val.pri.Load())
		p.inflight.CompareAndDelete(j.inflightKey, val)
		p.inflightCount.Add(-1)
		if j.isAnim {
			p.animEncInflight.Add(-1)
			if effPri == PriVisible {
				p.animEncViewInflight.Add(-1)
			}
		} else {
			p.tileEncInflight.Add(-1)
		}
	}()

	kindLabel := "tile"
	if j.isAnim {
		kindLabel = "anim"
	}
	p.markJob(kindLabel, j.fsPath)

	if j.isAnim {
		g, err := hd.LoadGIF(j.fsPath)
		if err != nil {
			// Common race: ffmpeg is still writing the GIF, os.Stat
			// already shows the file (because O_CREATE flipped the
			// inode), but the bytes aren't all there. The next render
			// re-issues the schedule and we'll succeed once ffmpeg
			// finishes. Don't count as a "failure" — it skews the LED
			// indicator and floods the log.
			if isTransientReadErr(err) {
				return
			}
			p.encodeFailed.Add(1)
			logger.Error("kitty anim load", err, logger.F("path", j.fsPath))
			return
		}
		frames, delays := hd.ComposeFrames(g)
		if len(frames) == 0 {
			// Same root cause as the EOF case above — sometimes the file
			// is large enough to parse a header but contains no frames
			// yet. Treat as transient.
			return
		}
		id := gifKittyID(j.srcPath)
		boxW, boxH := p.pixelBox(j.animK.cellCols, j.animK.cellRows)
		anim, err := hd.EncodeAnimTiles(frames, delays, id, boxW, boxH)
		if err != nil {
			p.encodeFailed.Add(1)
			logger.Error("kitty anim encode", err, logger.F("path", j.fsPath))
			return
		}
		p.animMu.Lock()
		p.animLRU.put(j.animK, anim)
		p.animMu.Unlock()
		logger.Event("anim_encoded",
			logger.F("path", j.fsPath),
			logger.F("frames", len(frames)),
			logger.F("first_frame_len", len(anim.Frames[0])),
		)
	} else {
		img, err := hd.LoadImage(j.fsPath)
		if err != nil {
			if isTransientReadErr(err) {
				return
			}
			p.encodeFailed.Add(1)
			logger.Error("kitty tile load", err, logger.F("path", j.fsPath))
			return
		}
		// Stable image id derived from the *source* media path: tile
		// and animation jobs for the same video share one id, so when
		// the animation lands later it replaces the still in place
		// instead of being stacked on top. That kills the
		// thumbnail-goes-black-while-gif-loads flicker.
		id := gifKittyID(j.srcPath)
		boxW, boxH := p.pixelBox(j.tileK.cellCols, j.tileK.cellRows)
		tile, err := hd.EncodeTile(img, id, boxW, boxH)
		if err != nil {
			p.encodeFailed.Add(1)
			logger.Error("kitty tile encode", err, logger.F("path", j.fsPath))
			return
		}
		enc := &TileEnc{ID: id, Transmit: tile.Transmit, PxW: tile.PxW, PxH: tile.PxH}
		p.tileMu.Lock()
		p.tileLRU.put(j.tileK, enc)
		p.noteTileAny(j.srcPath, enc)
		p.tileMu.Unlock()
	}
	if j.isAnim {
		p.animEncDone.Add(1)
	} else {
		p.tileEncDone.Add(1)
	}
	if p.onEncReady != nil {
		p.onEncReady()
	}
}

// isTransientReadErr classifies decode failures that almost certainly
// stem from a half-written file (ffmpeg is still finishing it). The
// renderer will re-issue the schedule on its next pass; counting these
// as permanent failures would flip the encode LED to "errored".
func isTransientReadErr(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	// stdlib jpeg/png/gif decoders surface short-reads as a few
	// recognisable phrases. Match all of them — false positives are
	// fine here (treat as "retry later") but false negatives flood
	// the error counter and break the LED.
	return strings.Contains(s, "unexpected EOF") ||
		strings.Contains(s, "not enough image data") ||
		strings.Contains(s, "invalid image block") ||
		strings.Contains(s, "could not get pixel offset")
}

// gifKittyID derives a stable kitty image id from a file path. The id is
// non-zero so kitty does not auto-allocate. Collisions across different
// paths are exceedingly rare; if they happen the second image overwrites
// the first — fine for our use because cells never share a path.
func gifKittyID(path string) uint32 {
	h := sha256.Sum256([]byte(path))
	id := binary.BigEndian.Uint32(h[:4])
	if id == 0 {
		id = 1
	}
	return id
}

// lruCache is a tiny LRU keyed by an opaque comparable; values are
// `any` so a single implementation serves both the tile cache (strings)
// and the anim cache (*hd.AnimFrames). Callers serialise access via an
// external mutex; keeping the LRU itself lock-free lets put/get stay
// branchless and inlinable.
type lruCache struct {
	cap   int
	items map[any]*list.Element
	order *list.List
}

type lruEntry struct {
	key any
	val any
}

func newLRU(cap int) *lruCache {
	return &lruCache{
		cap:   cap,
		items: make(map[any]*list.Element, cap),
		order: list.New(),
	}
}

func (c *lruCache) get(k any) (any, bool) {
	if e, ok := c.items[k]; ok {
		c.order.MoveToFront(e)
		return e.Value.(*lruEntry).val, true
	}
	return nil, false
}

func (c *lruCache) put(k, v any) {
	if e, ok := c.items[k]; ok {
		c.order.MoveToFront(e)
		e.Value.(*lruEntry).val = v
		return
	}
	e := c.order.PushFront(&lruEntry{key: k, val: v})
	c.items[k] = e
	for c.order.Len() > c.cap {
		oldest := c.order.Back()
		if oldest == nil {
			break
		}
		c.order.Remove(oldest)
		delete(c.items, oldest.Value.(*lruEntry).key)
	}
}
