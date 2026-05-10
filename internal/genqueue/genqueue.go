// Package genqueue runs ffmpeg-driven thumbnail/GIF generation and the
// CPU-bound kitty image/animation encoding off the UI goroutine.
//
// Two independent worker pools share one Pool struct: an ffmpeg pool sized
// to the configured CPU budget for KindThumb/KindGif jobs, and a smaller
// encode pool for kitty-protocol encoding so that long ffmpeg runs cannot
// starve the renderer of fresh images.
//
// The encoded escape strings live in bounded LRU caches owned by the pool;
// the renderer only ever reads through KittyTile / KittyAnim, which look
// up the cache and schedule a background encode on miss. The renderer
// never decodes or encodes images itself.
package genqueue

import (
	"container/list"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"runtime"
	"sync"
	"sync/atomic"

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

const (
	ffmpegMaxWorkers = 8
	encodeMaxWorkers = 4
	encCacheCap      = 256
)

// Pool dedups + throttles asynchronous thumbnail/GIF generation and the
// kitty-encoding stage. A single pool is owned by App; the renderer calls
// the lookup methods every frame and dedup keeps the caller cheap.
type Pool struct {
	cfg        config.AppConfig
	ffmpegSem  chan struct{}
	encodeSem  chan struct{}
	inflight   sync.Map
	onFFReady  func()
	onEncReady func()

	// inflightCount is the number of worker goroutines currently spawned
	// (queued or running). Exposed through Inflight() so the headless
	// runner can poll for "cache phase drained".
	inflightCount atomic.Int64

	tileMu  sync.Mutex
	tileLRU *lruCache

	animMu  sync.Mutex
	animLRU *lruCache
}

// Inflight returns the number of jobs currently queued or executing.
// Useful for headless / benchmark callers that want to wait until the
// cache phase has drained.
func (p *Pool) Inflight() int64 { return p.inflightCount.Load() }

// New starts a pool. The ffmpeg worker count is runtime.NumCPU() ×
// cfg.MaxCPUPercent / 100, clamped to [1, ffmpegMaxWorkers]; the encode
// pool is sized the same but clamped to [1, encodeMaxWorkers] so the two
// stages can run concurrently without overwhelming the host.
//
// onFFReady fires once per successful ffmpeg job (KindThumb/KindGif), so
// the renderer can re-schedule the encode stage; onEncReady fires once per
// successful encode (KittyTile/KittyAnim), signalling that a brand-new
// escape string is sitting in the cache and the next render must actually
// emit images even if the layout key did not change.
func New(cfg config.AppConfig, onFFReady, onEncReady func()) *Pool {
	n := runtime.NumCPU() * cfg.MaxCPUPercent / 100
	ff := clamp(n, 1, ffmpegMaxWorkers)
	en := clamp(n, 1, encodeMaxWorkers)
	logger.Logf("genqueue: ffmpeg=%d workers, encode=%d workers", ff, en)
	return &Pool{
		cfg:        cfg,
		ffmpegSem:  make(chan struct{}, ff),
		encodeSem:  make(chan struct{}, en),
		onFFReady:  onFFReady,
		onEncReady: onEncReady,
		tileLRU:    newLRU(encCacheCap),
		animLRU:    newLRU(encCacheCap),
	}
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// Request enqueues an ffmpeg job (KindThumb or KindGif) if one is not
// already in flight for the same (path, kind, bucket). Returns immediately;
// actual work runs in a worker goroutine that blocks on the ffmpeg
// semaphore.
func (p *Pool) Request(path string, kind Kind, bucket int) {
	if path == "" || bucket <= 0 {
		return
	}
	key := fmt.Sprintf("ff|%d|w%d|%s", kind, bucket, path)
	if _, busy := p.inflight.LoadOrStore(key, true); busy {
		return
	}
	p.inflightCount.Add(1)
	go func() {
		defer p.inflightCount.Add(-1)
		defer p.inflight.Delete(key)
		p.ffmpegSem <- struct{}{}
		defer func() { <-p.ffmpegSem }()

		var err error
		switch kind {
		case KindThumb:
			_, err = thumb.Generate(path, p.cfg, bucket)
		case KindGif:
			_, err = thumb.GenerateGif(path, p.cfg, bucket)
		}
		if err != nil {
			logger.Logf("genqueue ff %d %s w%d: %v", kind, path, bucket, err)
			return
		}
		if p.onFFReady != nil {
			p.onFFReady()
		}
	}()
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
	gifPath  string
	cellCols uint32
	cellRows uint32
}

// KittyTile returns the cached kitty escape sequence for the static
// thumbnail of path at the given bucket and cell box. On a miss it
// schedules a background encode (if the source thumbnail file exists) and
// returns "". The renderer is expected to call this every frame and
// repaint when onReady fires.
func (p *Pool) KittyTile(path string, bucket int, cellCols, cellRows uint32) string {
	if path == "" || cellCols == 0 || cellRows == 0 {
		return ""
	}
	thumbPath := cache.ThumbnailPath(path, bucket)
	key := tileKey{thumbPath: thumbPath, cellCols: cellCols, cellRows: cellRows}

	p.tileMu.Lock()
	if s, ok := p.tileLRU.get(key); ok {
		p.tileMu.Unlock()
		return s
	}
	p.tileMu.Unlock()

	if _, err := os.Stat(thumbPath); err != nil {
		return ""
	}
	p.scheduleTileEncode(thumbPath, key)
	return ""
}

func (p *Pool) scheduleTileEncode(thumbPath string, key tileKey) {
	jkey := fmt.Sprintf("etile|%dx%d|%s", key.cellCols, key.cellRows, thumbPath)
	if _, busy := p.inflight.LoadOrStore(jkey, true); busy {
		return
	}
	p.inflightCount.Add(1)
	go func() {
		defer p.inflightCount.Add(-1)
		defer p.inflight.Delete(jkey)
		p.encodeSem <- struct{}{}
		defer func() { <-p.encodeSem }()

		img, err := hd.LoadImage(thumbPath)
		if err != nil {
			logger.Logf("kitty tile load %s: %v", thumbPath, err)
			return
		}
		enc, err := hd.EncodeKitty(img, key.cellCols, key.cellRows)
		if err != nil {
			logger.Logf("kitty tile encode %s: %v", thumbPath, err)
			return
		}
		p.tileMu.Lock()
		p.tileLRU.put(key, enc)
		p.tileMu.Unlock()
		if p.onEncReady != nil {
			p.onEncReady()
		}
	}()
}

// KittyAnim returns the cached kitty animation escape stream for the GIF
// preview of path at the given bucket and cell box. Behaviour mirrors
// KittyTile: cache hit → string, miss with on-disk GIF → schedule and
// return "", miss without on-disk GIF → "" (caller still needs to
// Request(KindGif, ...) to produce it).
func (p *Pool) KittyAnim(path string, bucket int, cellCols, cellRows uint32) string {
	if path == "" || cellCols == 0 || cellRows == 0 {
		return ""
	}
	gifPath := cache.GifPath(path, bucket)
	key := animKey{gifPath: gifPath, cellCols: cellCols, cellRows: cellRows}

	p.animMu.Lock()
	if s, ok := p.animLRU.get(key); ok {
		p.animMu.Unlock()
		return s
	}
	p.animMu.Unlock()

	if _, err := os.Stat(gifPath); err != nil {
		return ""
	}
	p.scheduleAnimEncode(path, gifPath, key)
	return ""
}

func (p *Pool) scheduleAnimEncode(srcPath, gifPath string, key animKey) {
	jkey := fmt.Sprintf("eanim|%dx%d|%s", key.cellCols, key.cellRows, gifPath)
	if _, busy := p.inflight.LoadOrStore(jkey, true); busy {
		return
	}
	p.inflightCount.Add(1)
	go func() {
		defer p.inflightCount.Add(-1)
		defer p.inflight.Delete(jkey)
		p.encodeSem <- struct{}{}
		defer func() { <-p.encodeSem }()

		g, err := hd.LoadGIF(gifPath)
		if err != nil {
			logger.Logf("kitty anim load %s: %v", gifPath, err)
			return
		}
		frames, delays := hd.ComposeFrames(g)
		if len(frames) == 0 {
			logger.Logf("kitty anim %s: no frames", gifPath)
			return
		}
		id := gifKittyID(srcPath)
		enc, err := hd.EncodeKittyAnim(frames, delays, id, key.cellCols, key.cellRows)
		if err != nil {
			logger.Logf("kitty anim encode %s: %v", gifPath, err)
			return
		}
		p.animMu.Lock()
		p.animLRU.put(key, enc)
		p.animMu.Unlock()
		if p.onEncReady != nil {
			p.onEncReady()
		}
	}()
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

// lruCache is a tiny string-valued LRU keyed by an opaque comparable. The
// caller serialises access via an external mutex; keeping the LRU itself
// lock-free lets put/get stay branchless and inlinable.
type lruCache struct {
	cap   int
	items map[any]*list.Element
	order *list.List
}

type lruEntry struct {
	key any
	val string
}

func newLRU(cap int) *lruCache {
	return &lruCache{
		cap:   cap,
		items: make(map[any]*list.Element, cap),
		order: list.New(),
	}
}

func (c *lruCache) get(k any) (string, bool) {
	if e, ok := c.items[k]; ok {
		c.order.MoveToFront(e)
		return e.Value.(*lruEntry).val, true
	}
	return "", false
}

func (c *lruCache) put(k any, v string) {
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
