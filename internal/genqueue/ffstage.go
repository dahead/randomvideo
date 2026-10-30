package genqueue

import (
	"context"
	"fmt"
	"os"

	"randomvideo/internal/cache"
	"randomvideo/internal/logger"
	"randomvideo/internal/thumb"
)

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
