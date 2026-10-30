package genqueue

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"strings"

	"randomvideo/internal/cache"
	"randomvideo/internal/hd"
	"randomvideo/internal/logger"
)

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
