package app

import (
	"randomvideo/internal/genqueue"
)

// scheduleVisibleAndAhead asks the generator pool for the work needed
// to fill the current viewport at progressive quality:
//
//  1. Sub-bucket (240px) thumbnails for every visible cell at
//     PriVisible — the "fast first paint" wave. These show up
//     almost immediately so the screen isn't blank.
//  2. Optimal-bucket thumbnails for visible cells at PriVisible —
//     display-quality stills for the whole viewport. Drains after
//     wave 1 inside Q0.
//  3. Gif (lo + hi) for the cursor cell ONLY at PriVisible. Per
//     the single-cursor animation policy, only the focused cell
//     runs an animation; non-cursor visible cells stay as static
//     tiles. Pre-warming gifs for cells the user might never look
//     at would burn ffmpeg + tty bandwidth and reproduce the
//     ~50% idle CPU we just fixed.
//  4. Look-ahead range at PriAhead — thumbs only.
//
// Pool dedup means re-issuing every render is cheap.
func (a *App) scheduleVisibleAndAhead(startRow, visibleRows, totalRows, bucket, cellCols, cellRows int) {
	if a.pool == nil {
		return
	}
	l := a.layout()
	visStart, visEnd := l.filesInSlots(startRow*a.gridCols, (startRow+visibleRows)*a.gridCols)

	rng := visibleRows * 2
	ahdStart, ahdEnd := l.filesInSlots((startRow-rng)*a.gridCols, (startRow+visibleRows+rng)*a.gridCols)

	cc := uint32(cellCols)
	cr := uint32(cellRows)

	subW := a.cfg.FirstPreviewW

	// Wave 1 — viewport sub-bucket: instant first paint. PriVisible
	// keeps these in Q0 ahead of every other request.
	for i := visStart; i < visEnd; i++ {
		a.scheduleSub(a.files[i].Path, subW, cc, cr)
	}
	// Wave 2 — viewport optimal thumbs at PriVisible. Display
	// quality stills for every visible cell.
	for i := visStart; i < visEnd; i++ {
		a.scheduleOptimalThumbVisible(a.files[i].Path, bucket, cc, cr)
	}
	// Wave 3 — gif (lo + hi) ONLY for the cursor cell. The cell the
	// user is currently focused on is the single source of animation
	// on screen.
	if a.cursor >= visStart && a.cursor < visEnd {
		a.scheduleCursorGif(a.files[a.cursor].Path, bucket, cc, cr)
	}
	// Wave 4 — look-ahead range at PriAhead. Thumbs only — no
	// gifs, since look-ahead cells aren't the cursor either.
	for i := ahdStart; i < ahdEnd; i++ {
		if i >= visStart && i < visEnd {
			continue
		}
		a.scheduleOptimalAhead(a.files[i].Path, bucket, cc, cr)
	}
}

// scheduleSub queues the small-bucket still for fast first paint.
//
// This wave looks redundant now that the encoder scales tiles from any
// source bucket, but it is not: ffmpeg's cost is seek + decode + SCALE,
// and scaling a 4K frame down to 960 px is expensive. Measured on a
// cold cache over /home/dh/Videos, first_tile was 234 ms with this wave
// and 765 ms with only the optimal bucket requested.
func (a *App) scheduleSub(path string, subW int, cc, cr uint32) {
	a.pool.Request(path, genqueue.KindThumb, subW, 0, genqueue.PriVisible)
	_ = a.pool.KittyTile(path, subW, cc, cr, genqueue.PriVisible)
}

// scheduleOptimalThumbVisible queues the display-quality still for a
// visible cell at PriVisible. Per the single-cursor animation policy
// it does NOT touch gifs — those are handled by scheduleCursorGif for
// the focused cell only.
func (a *App) scheduleOptimalThumbVisible(path string, bucket int, cc, cr uint32) {
	a.pool.Request(path, genqueue.KindThumb, bucket, 0, genqueue.PriVisible)
	_ = a.pool.KittyTile(path, bucket, cc, cr, genqueue.PriVisible)
}

// scheduleCursorGif queues both gif stages for the single cell the
// user is currently focused on. Lo (5 frames) is requested first so
// it leads the FIFO inside Q1 and the cursor sees movement quickly;
// hi (10 frames) follows in the same queue and replaces lo in place
// once it lands. When the cursor moves, the new cell calls this and
// the previous cell stops getting re-requested — its already-encoded
// gif stays in the LRU and on disk so a quick back-and-forth is
// instant on the second visit.
func (a *App) scheduleCursorGif(path string, bucket int, cc, cr uint32) {
	if !a.cfg.GifEnabled || !a.isVideo(path) {
		return
	}
	a.pool.Request(path, genqueue.KindGif, bucket, a.cfg.GifMaxFrames, genqueue.PriVisible)
	_ = a.pool.KittyAnim(path, bucket, a.cfg.GifMaxFrames, cc, cr, genqueue.PriVisible)
	if a.cfg.GifHiEnabled {
		a.pool.Request(path, genqueue.KindGif, bucket, a.cfg.GifMaxFramesHi, genqueue.PriVisible)
		_ = a.pool.KittyAnim(path, bucket, a.cfg.GifMaxFramesHi, cc, cr, genqueue.PriVisible)
	}
}

// scheduleOptimalAhead is the look-ahead variant — thumbs only at
// PriAhead. No gifs are pre-warmed for look-ahead either, for the
// same reason scheduleOptimalThumbVisible doesn't: only the cursor
// cell ever animates, and it's not in the look-ahead range by
// definition.
func (a *App) scheduleOptimalAhead(path string, bucket int, cc, cr uint32) {
	a.pool.Request(path, genqueue.KindThumb, bucket, 0, genqueue.PriAhead)
	_ = a.pool.KittyTile(path, bucket, cc, cr, genqueue.PriAhead)
}

// scrollStart returns the topmost visible grid row so that cursorRow is
// roughly centered, with bounds clamped to [0, totalRows-visible].
func scrollStart(cursorRow, totalRows, visible int) int {
	start := cursorRow - visible/2
	if start < 0 {
		start = 0
	}
	if start+visible > totalRows {
		start = totalRows - visible
		if start < 0 {
			start = 0
		}
	}
	return start
}
