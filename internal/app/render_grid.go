package app

import (
	"fmt"
	"os"
	"strings"
	"time"

	"randomvideo/internal/cache"
	"randomvideo/internal/config"
	"randomvideo/internal/genqueue"
	"randomvideo/internal/hd"
	"randomvideo/internal/logger"
	"randomvideo/internal/term"
)

func (a *App) renderGrid(b *strings.Builder) {
	if a.inlineHDEnabled() {
		a.renderGridHD(b)
		return
	}
	a.renderGridText(b)
}

// renderGridText draws the grid as filename tiles (no images). Used when the
// terminal does not support kitty graphics.
func (a *App) renderGridText(b *strings.Builder) {
	a.writeGridHeader(b)

	const rowH = 2
	rows := (a.rows - 3 - reservedBottomRows) / rowH
	if rows < 1 {
		rows = 1
	}
	cellW := a.cols / a.gridCols
	if cellW < 6 {
		cellW = 6
	}

	l := a.layout()
	cursorRow := l.cursorSlot(a.cursor) / a.gridCols
	totalRows := l.totalRows()
	startRow := scrollStart(cursorRow, totalRows, rows)

	startY := 4
	for r := 0; r < rows; r++ {
		rowIdx := startRow + r
		// The line above each row carries the folder heading when a
		// folder block starts there, and is blank otherwise.
		heading := ""
		if dir, ok := l.rowDir[rowIdx]; ok {
			heading = " " + folderHeading(dir, a.cols-2)
		}
		a.writeLineAt(b, startY+r*rowH-1, heading)
		if rowIdx >= totalRows {
			a.writeLineAt(b, startY+r*rowH, "")
			continue
		}
		var line strings.Builder
		for c := 0; c < a.gridCols; c++ {
			idx := l.fileAt(rowIdx*a.gridCols + c)
			if idx == noFile {
				line.WriteString(strings.Repeat(" ", cellW))
				continue
			}
			f := a.files[idx]
			title := f.Title
			if a.isMarked(f.Path) {
				title = markGlyph + title
			}
			cell := term.PadRight(" "+term.Truncate(title, cellW-2), cellW)
			if idx == a.cursor {
				cell = accentB(cell)
			} else if c := subdirColor(f.Dir); c != "" {
				cell = c + cell + styleReset
			}
			line.WriteString(cell)
		}
		a.writeLineAt(b, startY+r*rowH, line.String())
	}

	a.writeLineAt(b, a.rows-2, a.footerHint())
	if a.errorMessage != "" {
		a.writeLineAt(b, a.rows-1, errStyle(summarizeError(a.errorMessage)))
	}
}

// gridDiag emits a one-shot NDJSON event with the resolved layout, the
// inline-image protocol, the source path of cell 0, the on-disk
// thumbnail path, whether that file exists right now, and whether
// KittyTile returned a cached escape string. This is the single most
// useful breadcrumb when the user reports "no thumbnails" — it tells
// us exactly which step of the pipeline broke.
func (a *App) gridDiag(cellCols, cellRows uint32, bucket, startRow, rows int) {
	if a.gridDiagDone || len(a.files) == 0 {
		return
	}
	a.gridDiagDone = true

	first := a.files[0].Path
	thumbPath := cache.ThumbnailPath(first, bucket)
	_, statErr := os.Stat(thumbPath)
	var tile *genqueue.TileEnc
	if a.pool != nil {
		tile = a.pool.KittyTile(first, bucket, cellCols, cellRows, genqueue.PriVisible)
	}
	tileLen := 0
	if tile != nil {
		tileLen = len(tile.Transmit)
	}
	proto, _ := a.detectProtocol()

	logger.Event("grid_diag",
		logger.F("protocol", proto.String()),
		logger.F("inline_hd_enabled", a.inlineHDEnabled()),
		logger.F("cols", a.cols),
		logger.F("rows", a.rows),
		logger.F("grid_cols", a.gridCols),
		logger.F("cell_pix_w", a.cellPxW),
		logger.F("cell_pix_h", a.cellPxH),
		logger.F("bucket", bucket),
		logger.F("kitty_cell_cols", cellCols),
		logger.F("kitty_cell_rows", cellRows),
		logger.F("start_row", startRow),
		logger.F("visible_rows", rows),
		logger.F("files_count", len(a.files)),
		logger.F("first_path", first),
		logger.F("first_thumb_path", thumbPath),
		logger.F("first_thumb_exists", statErr == nil),
		logger.F("first_tile_cached", tile != nil),
		logger.F("first_tile_len", tileLen),
	)
}

// gridGeom is the resolved grid geometry for the current terminal size
// and zoom level. Both the renderer and the cursor-paging code in
// keys.go derive from this single function, so "which cells are on
// screen" can never disagree between them.
//
// A cell is laid out as:
//
//	row 0            frame row   — top border of the selected cell, else blank
//	rows 1..imgRows  image band  — the thumbnail, centred, aspect preserved
//	last row         label row   — filename; bottom border of the selected cell
//
// Columns 0 and cellW-1 are the cell's margins: the selected cell's
// side bars live there, so the frame never overlaps the image (kitty
// draws images above text, which would swallow any border underneath).
type gridGeom struct {
	cellW    int // full cell width in terminal columns
	cellRowH int // full cell height in terminal rows
	imgCols  int // image band width in columns
	imgRows  int // image band height in rows
	rows     int // number of cell rows on screen
	startY   int // screen row of the first cell row
}

const gridStartY = 4

func (a *App) gridGeometry() gridGeom {
	cols := a.gridCols
	if cols < 1 {
		cols = 1
	}
	cellW := a.cols / cols
	if cellW < 8 {
		cellW = 8
	}
	avail := a.rows - 3 - reservedBottomRows
	if avail < 4 {
		avail = 4
	}
	gr := a.gridRows
	if gr < 1 {
		gr = 1
	}
	cellRowH := avail / gr
	if cellRowH < 4 { // frame row + 2 image rows + label row
		cellRowH = 4
	}
	rows := avail / cellRowH
	if rows < 1 {
		rows = 1
	}
	if rows > gr {
		rows = gr
	}
	return gridGeom{
		cellW:    cellW,
		cellRowH: cellRowH,
		imgCols:  cellW - 2,
		imgRows:  cellRowH - 2,
		rows:     rows,
		startY:   gridStartY,
	}
}

// noteFirstTile emits a single first_tile event with the delay between
// app start and the first thumbnail actually reaching the terminal.
// This is the project's headline metric, so it is a stable log event:
// grep first_tile in /tmp/randomvideo.log to see what a directory
// costs to open.
func (a *App) noteFirstTile(q int) {
	if a.firstTileLogged || a.startedAt.IsZero() {
		return
	}
	a.firstTileLogged = true
	logger.Event("first_tile",
		logger.F("ms", time.Since(a.startedAt).Milliseconds()),
		logger.F("quality", q),
		logger.F("files", len(a.files)),
		logger.F("from_cache", q >= genqueue.QSub),
	)
}

func ceilDiv(a, b int) int {
	if b <= 0 {
		return a
	}
	return (a + b - 1) / b
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// placePixels transmits one image payload and places it centred in the
// cell's image band, preserving aspect ratio.
//
// The pixel size of the payload (pxW/pxH) decides the placement extent:
// a tile encoded for exactly this cell box fills it, while a leftover
// encoding from another zoom level is fitted into the box instead of
// being stretched to it. That's what lets a cell keep showing the right
// picture — slightly soft, never black — until the correctly sized
// encode lands.
func (a *App) placePixels(b *strings.Builder, transmit string, id uint32, pxW, pxH, cellX, cellY int, g gridGeom) {
	boxW, boxH := g.imgCols*a.cellPxW, g.imgRows*a.cellPxH
	fw, fh := hd.FitBox(pxW, pxH, boxW, boxH)
	cols := clampInt(ceilDiv(fw, a.cellPxW), 1, g.imgCols)
	rows := clampInt(ceilDiv(fh, a.cellPxH), 1, g.imgRows)
	x := cellX + 1 + (g.imgCols-cols)/2
	y := cellY + 1 + (g.imgRows-rows)/2
	// Drop the id's previous image and placements first. Successive
	// draws of a cell can shrink its extent (a stale wide encoding
	// replaced by a correctly fitted one), and a lingering placement of
	// the larger predecessor would show as a sliver around the new
	// tile. Twenty bytes to make each cell paint self-contained.
	b.WriteString(hd.KittyDeleteImage(id))
	b.WriteString(term.MoveTo(y, x))
	b.WriteString(transmit)
	b.WriteString(hd.KittyPlace(id, uint32(cols), uint32(rows)))
}

// drawCellChrome paints everything about a cell that is text: the frame
// row, the two margin columns and the label row. The selected cell gets
// a closed accent box whose bottom edge carries the filename; a file
// from a subdirectory gets the same box in its folder colour (dirColor);
// every other cell gets blanks in the same positions, which is what
// erases the frame when the cursor moves away.
func (a *App) drawCellChrome(b *strings.Builder, cellX, cellY int, g gridGeom, title string, selected, marked bool, dirColor string) {
	w := g.cellW
	if marked {
		title = markGlyph + title
	}
	if selected || dirColor != "" {
		edge, label := accent, accentB
		if !selected {
			edge = func(s string) string { return dirColor + s + styleReset }
			label = edge
		}
		b.WriteString(term.MoveTo(cellY, cellX))
		b.WriteString(edge("┌" + strings.Repeat("─", w-2) + "┐"))
		for r := 1; r <= g.imgRows; r++ {
			b.WriteString(term.MoveTo(cellY+r, cellX))
			b.WriteString(edge("│"))
			b.WriteString(term.MoveTo(cellY+r, cellX+w-1))
			b.WriteString(edge("│"))
		}
		// Bottom edge with the filename inlined: └─ name ────┘
		name := term.Truncate(title, w-5)
		fill := w - 5 - term.VisibleWidth(name)
		if fill < 0 {
			fill = 0
		}
		b.WriteString(term.MoveTo(cellY+g.cellRowH-1, cellX))
		b.WriteString(label("└─ " + name + " " + strings.Repeat("─", fill) + "┘"))
		return
	}
	b.WriteString(term.MoveTo(cellY, cellX))
	b.WriteString(strings.Repeat(" ", w))
	for r := 1; r <= g.imgRows; r++ {
		b.WriteString(term.MoveTo(cellY+r, cellX))
		b.WriteString(" ")
		b.WriteString(term.MoveTo(cellY+r, cellX+w-1))
		b.WriteString(" ")
	}
	label := term.PadRight(" "+term.Truncate(title, w-2), w)
	b.WriteString(term.MoveTo(cellY+g.cellRowH-1, cellX))
	if marked {
		b.WriteString(styleBold + colGreen + label + styleReset)
	} else {
		b.WriteString(dimStyle(label))
	}
}

// renderGridHD draws the grid with inline kitty graphics.
//
// The invariant this function exists to uphold: a file whose thumbnail
// has been encoded once is never drawn as a black cell again. Every
// visible cell asks the pool for the best encoding it has (see
// genqueue.BestTile) and draws it immediately; better encodings replace
// it in place on later frames via the shared, path-derived kitty image
// id. Nothing waits for the "right" size, and nothing is suppressed
// while a scan is still running.
func (a *App) renderGridHD(b *strings.Builder) {
	a.writeGridHeader(b)

	g := a.gridGeometry()
	l := a.layout()
	totalRows := l.totalRows()

	// Page-aligned scroll: startRow snaps to the top of whichever page
	// contains the cursor, so the visible image set only changes on a
	// page flip — never on an intra-page cursor move.
	cursorRow := l.cursorSlot(a.cursor) / a.gridCols
	pageIdx := cursorRow / g.rows
	startRow := pageIdx * g.rows
	if startRow+g.rows > totalRows {
		startRow = totalRows - g.rows
	}
	if startRow < 0 {
		startRow = 0
	}

	bucket := config.PickThumbBucket(g.imgCols * a.cellPxW)
	subBucket := a.cfg.FirstPreviewW
	// Publish live geometry for the background warm pass.
	a.geomBucket.Store(int32(bucket))
	a.geomCC.Store(int32(g.imgCols))
	a.geomCR.Store(int32(g.imgRows))
	a.gridDiag(uint32(g.imgCols), uint32(g.imgRows), bucket, startRow, g.rows)
	a.scheduleVisibleAndAhead(startRow, g.rows, totalRows, bucket, g.imgCols, g.imgRows)

	// layoutKey identifies the visible-cell geometry. When it changes
	// the user effectively has a new screen: placements are wiped and
	// the per-cell emit log starts fresh, so every visible cell paints
	// once. An encoder completion does NOT invalidate the layout —
	// newly cached tiles are picked up by the per-cell loop below and
	// replace their cell in place, which is what keeps the grid free
	// of flicker.
	layoutKey := fmt.Sprintf("%d|%d|%d|%d|%d|%d|%d|%d",
		a.filesVersion, startRow, g.rows, a.gridCols, g.cellW, g.cellRowH, a.cols, bucket)
	if a.emittedLayout != layoutKey {
		if a.inlineHDEnabled() && a.emittedLayout != "" {
			b.WriteString(hd.KittyDeletePlacements())
		}
		logger.Event("layout_change",
			logger.F("from", a.emittedLayout),
			logger.F("to", layoutKey),
			logger.F("cols", a.cols),
			logger.F("rows", a.rows),
			logger.F("grid_cols", a.gridCols),
			logger.F("grid_rows", a.gridRows),
			logger.F("cell_w", g.cellW),
			logger.F("cell_row_h", g.cellRowH),
		)
		a.emittedLayout = layoutKey
		a.emittedCells = make(map[int]int, g.rows*a.gridCols)
		a.animState = nil
	}
	a.imgReadySeen = a.imgReadySeq.Load()

	// Single-cursor animation policy: only the cell under the cursor
	// runs a gif. When the cursor leaves a cell we tear down its
	// animation state and drop its emitted quality, so the next frame
	// re-draws it as a still — the animation's last frame lives under
	// the same image id and would otherwise freeze on screen.
	if a.lastCursor != a.cursor {
		if a.animState != nil {
			delete(a.animState, a.lastCursor)
		}
		if a.emittedCells != nil {
			delete(a.emittedCells, a.lastCursor)
		}
		a.lastCursor = a.cursor
	}

	now := time.Now()
	for r := 0; r < g.rows; r++ {
		rowIdx := startRow + r
		for c := 0; c < a.gridCols; c++ {
			idx := l.fileAt(rowIdx*a.gridCols + c)
			cellX := c*g.cellW + 1
			cellY := g.startY + r*g.cellRowH
			if idx == noFile {
				// Past the end of the list or row padding before a
				// folder block: blank the whole cell so a shrinking
				// file set leaves nothing behind.
				for row := 0; row < g.cellRowH; row++ {
					b.WriteString(term.MoveTo(cellY+row, cellX))
					b.WriteString(strings.Repeat(" ", g.cellW))
				}
				continue
			}
			f := a.files[idx]
			current := a.emittedCells[idx]
			cc, cr := uint32(g.imgCols), uint32(g.imgRows)

			// Animation layer for the cursor cell only. Emitting gifs
			// for every visible cell costs ~30 fps × N cells of TTY
			// bandwidth for movement nobody is looking at.
			var anim *hd.AnimFrames
			animQ := qAnimLo
			if idx == a.cursor && a.cfg.GifEnabled && a.isVideo(f.Path) {
				if a.cfg.GifHiEnabled {
					if hi := a.pool.KittyAnim(f.Path, bucket, a.cfg.GifMaxFramesHi, cc, cr, genqueue.PriVisible); hi != nil {
						anim, animQ = hi, qAnimHi
					}
				}
				if anim == nil {
					anim = a.pool.KittyAnim(f.Path, bucket, a.cfg.GifMaxFrames, cc, cr, genqueue.PriVisible)
				}
			}

			switch {
			case anim != nil && len(anim.Frames) > 0:
				if a.animState == nil {
					a.animState = make(map[int]*animPlay)
				}
				st := a.animState[idx]
				id := genqueue.KittyIDFor(f.Path)
				switch {
				case st == nil || st.bundle != anim:
					upgraded := st != nil && st.bundle != nil && current == qAnimLo && animQ == qAnimHi
					st = &animPlay{bundle: anim, frameIdx: 0, nextSwitch: now.Add(animDelay(anim, 0))}
					a.animState[idx] = st
					a.placePixels(b, anim.Frames[0], id, anim.PxW, anim.PxH, cellX, cellY, g)
					a.emittedCells[idx] = animQ
					if upgraded && !a.animFirstUpgradeLogged {
						a.animFirstUpgradeLogged = true
						logger.Event("anim_first_upgrade",
							logger.F("cell_idx", idx),
							logger.F("frames_total", len(anim.Frames)),
						)
					}
				case !now.Before(st.nextSwitch):
					st.frameIdx = (st.frameIdx + 1) % len(anim.Frames)
					st.nextSwitch = now.Add(animDelay(anim, st.frameIdx))
					a.placePixels(b, anim.Frames[st.frameIdx], id, anim.PxW, anim.PxH, cellX, cellY, g)
					a.emittedCells[idx] = animQ
					if !a.animFirstSwitchLogged {
						a.animFirstSwitchLogged = true
						logger.Event("anim_first_switch",
							logger.F("cell_idx", idx),
							logger.F("frame_idx", st.frameIdx),
							logger.F("frames_total", len(anim.Frames)),
							logger.F("delay_ms", anim.Delays[st.frameIdx]),
							logger.F("quality", animQ),
						)
					}
				}
			default:
				// No animation for this cell — drop any stale state
				// (cache eviction, cursor moved, gifs switched off).
				if a.animState != nil {
					delete(a.animState, idx)
				}
				enc, q := a.pool.BestTile(f.Path, bucket, subBucket, cc, cr, genqueue.PriVisible)
				if enc != nil && q > current {
					a.placePixels(b, enc.Transmit, enc.ID, enc.PxW, enc.PxH, cellX, cellY, g)
					a.emittedCells[idx] = q
					a.noteFirstTile(q)
				}
			}

			a.drawCellChrome(b, cellX, cellY, g, f.Title, idx == a.cursor, a.isMarked(f.Path), subdirColor(f.Dir))
		}
		if dir, ok := l.rowDir[rowIdx]; ok {
			a.drawRowHeading(b, dir, g.startY+r*g.cellRowH, g.cellW, rowIdx, l)
		}
	}

	a.writeLineAt(b, a.rows-2, a.footerHint())
	if a.errorMessage != "" {
		a.writeLineAt(b, a.rows-1, errStyle(summarizeError(a.errorMessage)))
	}
}

func (a *App) writeGridHeader(b *strings.Builder) {
	header := fmt.Sprintf("%s %dx%d  [%d/%d]  %s %s",
		accentB("GRID"), a.gridCols, a.gridRows, a.cursor+1, max(len(a.files), 0),
		section("sort"), cyanS(a.sortHeaderLabel()),
	)
	if a.inlineHDEnabled() {
		header += "  " + dimStyle("kitty inline")
	}
	if a.loading {
		header += "  " + scanPulse(a.scanFound())
	}
	a.writeLineReserveRight(b, 1, header, indicatorReservedCols)
	a.writeLineAt(b, 2, section("source")+" "+dimStyle(a.rootPath))
}

// scanPulse renders the cyberpunk scan-activity strip:
//
//	::scan ▒░▒▓░▒░▓ 1247 found
//
// Phase advances with the file count so the bar visibly pulses while
// results stream in; idles when the scan is stalled. Total is unknown
// during a scan so this is a vibe indicator, not a percent bar.
func scanPulse(count int) string {
	const width = 12
	glyphs := []rune{'░', '▒', '▓', '█', '▓', '▒'}
	phase := count % len(glyphs)
	var bar strings.Builder
	bar.Grow(width)
	for i := 0; i < width; i++ {
		bar.WriteRune(glyphs[(i+phase)%len(glyphs)])
	}
	return section("scan") + " " + accent(bar.String()) + dimStyle(fmt.Sprintf(" %d found", count))
}
