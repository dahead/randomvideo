package genqueue

import (
	"os"
	"testing"

	"randomvideo/internal/cache"
	"randomvideo/internal/config"
)

// TestRequestWarmCacheCountsCoverage guards the restart-on-warm-cache
// behaviour: a Request whose output file already exists on disk must
// (a) report that no work was scheduled and (b) still count the source
// file in SrcProgress. Without (b) the activity-strip counters sit at
// 0/N in red forever after restarting on a fully cached directory,
// because the fast path skips runFF and runFF is the only other place
// that marks coverage.
func TestRequestWarmCacheCountsCoverage(t *testing.T) {
	// cache.ThumbnailPath/GifPath resolve under $XDG_CACHE_HOME/rv.
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	cfg := config.AppConfig{
		MaxCPUPercent:  50,
		FirstPreviewW:  240,
		GifMaxFrames:   5,
		GifMaxFramesHi: 10,
		// Non-zero caps so the eviction goroutine doesn't trim the
		// fixture files while the test runs.
		ThumbCacheGB: 1,
		GifCacheGB:   1,
	}
	p := New(cfg, nil, nil)

	const src = "/videos/a.mp4"
	const optBucket = 960
	touch := func(path string) {
		t.Helper()
		if err := os.WriteFile(path, []byte("x"), 0644); err != nil {
			t.Fatalf("write fixture %s: %v", path, err)
		}
	}
	touch(cache.ThumbnailPath(src, cfg.FirstPreviewW))
	touch(cache.ThumbnailPath(src, optBucket))
	touch(cache.GifPath(src, optBucket, cfg.GifMaxFrames))
	touch(cache.GifPath(src, optBucket, cfg.GifMaxFramesHi))

	if p.Request(src, KindThumb, cfg.FirstPreviewW, 0, PriAhead) {
		t.Error("sub thumb: expected warm-cache hit (false), got true")
	}
	if p.Request(src, KindThumb, optBucket, 0, PriAhead) {
		t.Error("optimal thumb: expected warm-cache hit (false), got true")
	}
	if p.Request(src, KindGif, optBucket, cfg.GifMaxFrames, PriAhead) {
		t.Error("lo gif: expected warm-cache hit (false), got true")
	}
	if p.Request(src, KindGif, optBucket, cfg.GifMaxFramesHi, PriAhead) {
		t.Error("hi gif: expected warm-cache hit (false), got true")
	}

	sub, opt, gifLo, gifHi := p.SrcProgress(optBucket)
	if sub != 1 || opt != 1 || gifLo != 1 || gifHi != 1 {
		t.Fatalf("SrcProgress after warm hits = (%d,%d,%d,%d), want (1,1,1,1)",
			sub, opt, gifLo, gifHi)
	}

	// Warm hits are idempotent — re-requesting must not inflate counts.
	p.Request(src, KindThumb, cfg.FirstPreviewW, 0, PriAhead)
	if sub, _, _, _ = p.SrcProgress(optBucket); sub != 1 {
		t.Fatalf("sub count after duplicate warm hit = %d, want 1", sub)
	}

	// A missing output must still report work to do and must not be
	// counted as covered by the Request call itself.
	if !p.Request("/videos/missing.mp4", KindThumb, cfg.FirstPreviewW, 0, PriAhead) {
		t.Error("cold request: expected work scheduled (true), got false")
	}
	if sub, _, _, _ = p.SrcProgress(optBucket); sub != 1 {
		t.Fatalf("sub count after cold request = %d, want 1", sub)
	}
}

// TestClaimJobRunsOnce guards against the promotion race: a job that
// is already running at its old priority and the promoted copy pushed
// for it must not both run. Before claimJob both passed the generation
// check, ran twice and drove inflight_total negative.
func TestClaimJobRunsOnce(t *testing.T) {
	p := &Pool{}
	val := &inflightVal{}
	val.generation.Store(1)
	p.inflight.Store("k", val)

	if p.claimJob("k", 1) == nil {
		t.Fatal("live job could not be claimed")
	}
	// Promotion after the claim: the copy carries the new generation.
	val.generation.Store(2)
	if p.claimJob("k", 2) != nil {
		t.Error("promoted copy claimed while the original is running")
	}
	if p.claimJob("k", 1) != nil {
		t.Error("job claimed twice")
	}
	if p.claimJob("missing", 1) != nil {
		t.Error("claimed a job without an inflight entry")
	}
}

// TestClaimJobDropsStaleGeneration: the original low-priority entry
// pops after its promotion and must be dropped, the promoted copy runs.
func TestClaimJobDropsStaleGeneration(t *testing.T) {
	p := &Pool{}
	val := &inflightVal{}
	val.generation.Store(2)
	p.inflight.Store("k", val)
	if p.claimJob("k", 1) != nil {
		t.Error("stale generation claimed")
	}
	if p.claimJob("k", 2) == nil {
		t.Error("promoted copy could not be claimed")
	}
}
