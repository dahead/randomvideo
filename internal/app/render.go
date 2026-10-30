package app

import (
	"fmt"
	"image"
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

// animDelay returns how long frame i of the bundle should stay on
// screen before the renderer advances to frame i+1. Falls back to a
// 100 ms slot if the gif decoder didn't supply one (defensive — the
// composer in internal/hd already substitutes 40 ms for missing /
// zero delays).
func animDelay(a *hd.AnimFrames, i int) time.Duration {
	if i < len(a.Delays) && a.Delays[i] > 0 {
		return time.Duration(a.Delays[i]) * time.Millisecond
	}
	return 100 * time.Millisecond
}

// ANSI styling helpers used across the renderer. The palette follows the
// Cyberpunk 2077 NCPD/Netrunner aesthetic: yellow as the primary accent,
// cyan for secondary/dim accents, magenta-pink for danger/errors. Kept
// inline to avoid an extra abstraction layer; lipgloss is intentionally
// dropped to stay zero-dep beyond the raw terminal byte stream.
const (
	styleBold  = "\x1b[1m"
	styleDim   = "\x1b[2m"
	styleReset = term.Reset

	// Cyberpunk palette (xterm-256 indices).
	colYellow  = "\x1b[38;5;226m" // primary accent — borders, brackets, highlights
	colCyan    = "\x1b[38;5;51m"  // secondary accent — sections, status footer
	colGreen   = "\x1b[38;5;46m"  // idle indicator LED
	colMagenta = "\x1b[38;5;201m" // danger — errors, permanent-delete confirms
	colDim     = "\x1b[38;5;245m" // muted text — hints, paths, helper labels
)

// reservedBottomRows is the number of rows the renderer reserves at the
// bottom of the screen across all browse modes:
//
//	row a.rows     — blank (was identity strip; identity removed,
//	                 LED indicators in top-right carry the state)
//	row a.rows-1   — error message (when present)
//	row a.rows-2   — footer hint (listFooterHint)
//	row a.rows-3   — blank spacer (visual breathing room)
//	row a.rows-4   — activity strip (dim grey "what's running")
const reservedBottomRows = 5

// Progressive image-quality ladder. The renderer always emits the best
// available level for a cell and only ever upgrades, so a cell goes
// stale picture → fast still → display still → animation as workers
// catch up, and never flickers back down. The first four ranks are the
// pool's, so a BestTile result can be compared directly against what a
// cell already shows.
const (
	qNone    = genqueue.QNone  // nothing encoded for this file yet
	qStale   = genqueue.QStale // an encoding from another zoom level
	qTileSub = genqueue.QSub   // fast first-paint bucket at this geometry
	qTileOpt = genqueue.QOpt   // display-quality bucket at this geometry
	qAnimLo  = 4               // 5-frame gif
	qAnimHi  = 5               // 10-frame gif
)

// Style helpers. accent/accentB use yellow (primary); the *2 family uses
// cyan; danger uses magenta. dimStyle and bold remain neutral.
func accent(s string) string  { return colYellow + s + styleReset }
func accentB(s string) string { return styleBold + colYellow + s + styleReset }
func cyanS(s string) string   { return colCyan + s + styleReset }
func cyanB(s string) string   { return styleBold + colCyan + s + styleReset }
func errStyle(s string) string {
	return colMagenta + s + styleReset
}
func dimStyle(s string) string { return styleDim + colDim + s + styleReset }
func bold(s string) string     { return styleBold + s + styleReset }

// hk renders a Cyberpunk-style hotkey label, e.g. hk("ENTR") → yellow
// brackets around bold yellow text. Used in every footer hint line.
func hk(label string) string {
	return colYellow + "[" + styleReset + accentB(label) + colYellow + "]" + styleReset
}

// section renders a "::name" sectional prefix in cyan, used inside cards
// and the backdrop for that NCPD HUD feel.
func section(name string) string {
	return colCyan + "::" + name + styleReset
}

// colRed is xterm-256 #196 (bright red). Used for "not started yet"
// indicators, distinct from the cyberpunk magenta error tone.
const colRed = "\x1b[38;5;196m"

// indicatorStrip is the tri-dot status group that lives at the top
// right of every screen. Three coloured ● bullets, no letters:
//
//	pos 1 = SCAN   red=not started, yellow=in progress, green=done
//	pos 2 = THUMB  ffmpeg-thumb + tile-encode combined
//	pos 3 = GIF    ffmpeg-gif    + anim-encode combined
//
// Strict semantics:
//   - red    = nothing has happened yet for this stage
//   - yellow = at least one job is queued or running RIGHT NOW
//   - green  = no jobs queued or running AND at least one job has
//     completed successfully → safe to call "done"
func (a *App) indicatorStrip() string {
	scanCol := colRed
	if a.loading {
		scanCol = colYellow
	} else if len(a.files) > 0 {
		scanCol = colGreen
	}
	thumbCol := colRed
	gifCol := colRed
	if a.pool != nil {
		st := a.pool.Stats()
		thumbInflight := st.ThumbFFInflight + st.TileEncInflight
		thumbDone := st.ThumbFFDone + st.TileEncDone
		switch {
		case thumbInflight > 0:
			thumbCol = colYellow
		case thumbDone > 0:
			thumbCol = colGreen
		}
		gifInflight := st.GifFFInflight + st.AnimEncInflight
		gifDone := st.GifFFDone + st.AnimEncDone
		switch {
		case gifInflight > 0:
			gifCol = colYellow
		case gifDone > 0:
			gifCol = colGreen
		}
	}
	return scanCol + "●" + styleReset + " " +
		thumbCol + "●" + styleReset + " " +
		gifCol + "●" + styleReset
}

// activityLine produces the pipeline progress strip that sits just
// above the shortcut hint footer. A done/total counter exists only for
// a stage the current config actually runs — 240px thumbnails always;
// display-quality thumbnails only when the zoom bucket differs from
// the 240px bucket; lo gifs only when gifs are enabled and videos are
// present; hi gifs additionally require a hi frame count distinct from
// lo (equal counts collapse the two stages into one on-disk file).
// A counter is shown only while its stage has outstanding work (red =
// not started, yellow = in progress) and disappears the moment the
// stage completes; when no stage has outstanding work the strip is
// gone entirely — completed pipelines take up no screen space.
func (a *App) activityLine() string {
	if a.loading {
		return dimStyle(fmt.Sprintf("indexing  %s  %d found", a.rootPath, a.scanFound()))
	}
	if a.pool == nil || len(a.allFiles) == 0 {
		return ""
	}
	optBucket := int(a.geomBucket.Load())
	sub, opt, gifLo, gifHi := a.pool.SrcProgress(optBucket)
	totalFiles := len(a.allFiles)

	counters := [][2]int{{sub, totalFiles}}
	// At very small cells the optimal bucket IS the 240px bucket — one
	// job class, no second counter.
	if optBucket != a.cfg.FirstPreviewW {
		counters = append(counters, [2]int{opt, totalFiles})
	}
	if a.cfg.GifEnabled && a.totalVideos > 0 {
		counters = append(counters, [2]int{gifLo, a.totalVideos})
		if a.cfg.GifHiEnabled && a.cfg.GifMaxFramesHi != a.cfg.GifMaxFrames {
			counters = append(counters, [2]int{gifHi, a.totalVideos})
		}
	}

	var out strings.Builder
	for _, c := range counters {
		done, total := c[0], c[1]
		if done >= total {
			continue // stage complete → drop its counter
		}
		col := colYellow
		if done == 0 {
			col = colRed
		}
		if out.Len() > 0 {
			out.WriteString("  ")
		}
		out.WriteString(col + fmt.Sprintf("%d/%d", done, total) + styleReset)
	}
	return out.String()
}

// indicatorReservedCols is how much horizontal space the renderer keeps
// clear on row 1 for the tri-dot LED strip. Five visible cells for the
// LEDs themselves ("● ● ●") plus a 2-cell right safety margin so a
// font that draws ● slightly wider than 1 cell (some fonts in ghostty
// do) doesn't push the rightmost dot off-screen. Headers must pad
// only up to (a.cols - indicatorReservedCols) so they don't clobber
// the LEDs each frame — that overwrite-then-rewrite cycle was the
// "all three LEDs flicker together" symptom.
const indicatorReservedCols = 5 + 2

// writeIndicators paints the tri-dot LED status group right-aligned on
// the very top row (row 1). The strip occupies the rightmost
// indicatorReservedCols cells; everything to its left is left
// untouched (writeGridHeader / renderList already padded the header up
// to the LED-zone boundary, so there's no overwrite race).
func (a *App) writeIndicators(b *strings.Builder) {
	leds := a.indicatorStrip()
	w := term.VisibleWidth(leds)
	// Right-align with a 2-cell safety margin from the terminal edge.
	col := a.cols - w - 1
	if col < 1 {
		col = 1
	}
	b.WriteString(term.MoveTo(1, col))
	b.WriteString(leds)
}

// writeActivity paints the centred "what is the pool doing" message
// into the row just above the shortcut footer. The whole line is
// cleared first (ESC[2K) so a previous, longer message doesn't leave
// trailing characters on screen. Plain dim grey, no accent colour.
func (a *App) writeActivity(b *strings.Builder, row int) {
	b.WriteString(term.MoveTo(row, 1))
	b.WriteString(term.ClearLine)
	msg := a.activityLine()
	if msg == "" {
		return
	}
	msgW := term.VisibleWidth(msg)
	col := (a.cols - msgW) / 2
	if col < 1 {
		col = 1
	}
	b.WriteString(term.MoveTo(row, col))
	b.WriteString(msg)
}

// render builds the current frame and writes it to the terminal in one shot.
//
// Frame composition is incremental: ClearScreen and the kitty
// delete-all sequence only fire when the screen layout actually
// changes (mode flip, terminal resize, file list invalidated). On
// every other frame the renderer just rewrites the per-line strings
// that have already been padded to a.cols width — they overwrite the
// previous content of those lines without disturbing pixels in
// between. That's what kills the flicker: stable cells stay on screen
// untouched while new thumbnails get sent in only when they're new.
func (a *App) render() {
	if a.mode != modeGrid {
		a.emittedLayout = ""
		a.emittedCells = nil
		a.animState = nil
	}

	var b strings.Builder
	b.WriteString(term.CursorHide)

	// Detect an "everything changed" condition: mode flip, terminal
	// resized, or the file list got invalidated (sort, scan complete,
	// delete). Only those cases warrant a full ClearScreen +
	// KittyDeleteAll, which is the expensive part to avoid.
	fullClear := a.lastMode != a.mode ||
		a.lastCols != a.cols ||
		a.lastRows != a.rows ||
		a.lastFilesV != a.filesVersion
	if fullClear {
		b.WriteString(term.MoveTo(1, 1))
		b.WriteString(term.ClearScreen)
		// Kitty placements outlive ClearScreen on a real terminal, so
		// wipe them whenever we do a full reset — otherwise stale tiles
		// bleed through the new layout. A directory switch additionally
		// frees the image data (d=A): those pixels can never be shown
		// again, and the terminal's memory should not hold them.
		if a.inlineHDEnabled() {
			if a.pendingImageFlush {
				b.WriteString(hd.KittyDeleteAll())
			} else {
				b.WriteString(hd.KittyDeletePlacements())
			}
		}
		a.pendingImageFlush = false
		a.emittedLayout = ""
		a.emittedCells = nil
		a.animState = nil
	}
	a.lastMode = a.mode
	a.lastCols = a.cols
	a.lastRows = a.rows
	a.lastFilesV = a.filesVersion

	switch a.mode {
	case modeSearch:
		a.renderSearch(&b)
	case modeList:
		a.renderList(&b)
	case modeGrid:
		a.renderGrid(&b)
	case modeHistory:
		a.renderHistory(&b)
	case modeRandomHistory:
		a.renderRandomHistory(&b)
	case modeDirInput:
		a.renderDirInput(&b)
	case modeOverlay:
		a.renderOverlay(&b)
	case modeConfirmDelete:
		a.renderConfirmDelete(&b)
	case modeHDPreview:
		a.renderHDPreview(&b)
	}

	// LEDs go on the very top row (right-aligned), activity strip sits
	// two rows above the shortcut hint footer (with a blank spacer
	// between them so the activity text isn't crammed against the hint
	// line). Both only make sense in browse modes — modal cards centre
	// themselves on top of an empty backdrop.
	switch a.mode {
	case modeList, modeGrid:
		a.writeIndicators(&b)
		a.writeActivity(&b, a.rows-4)
	}
	a.writeStatusFooter(&b)

	a.t.WriteString(b.String())
}

// writeStatusFooter is intentionally a no-op. The user removed the
// "<<NCPD>> // RANDOMVIDEO // [STATE]" identity strip — the three LED
// indicators in the top-right convey the same information without
// burning a row at the bottom. Kept as a function so the call site in
// render() stays stable.
func (a *App) writeStatusFooter(b *strings.Builder) {
	// Clear the row in case an older build left content there during
	// the same session (resize, mode swap).
	b.WriteString(term.MoveTo(a.rows, 1))
	b.WriteString(term.ClearLine)
}

// writeLineAt positions the cursor at (row, 1) and writes a single line,
// padded/truncated to the terminal width.
func (a *App) writeLineAt(b *strings.Builder, row int, s string) {
	b.WriteString(term.MoveTo(row, 1))
	b.WriteString(term.PadRight(s, a.cols))
}

// writeLineAtReserveRight is like writeLineAt but pads only up to
// (a.cols - reserveRight) so a right-anchored element (typically the
// LED indicator strip) isn't overwritten by the line's trailing
// padding. Without this, every render's header pad clobbers the LED
// zone with spaces for a few microseconds before writeIndicators
// repaints — visible as synchronous "all LEDs flicker together".
func (a *App) writeLineReserveRight(b *strings.Builder, row int, s string, reserveRight int) {
	w := a.cols - reserveRight
	if w < 1 {
		w = 1
	}
	b.WriteString(term.MoveTo(row, 1))
	b.WriteString(term.PadRight(s, w))
}

func (a *App) renderSearch(b *strings.Builder) {
	// Hide kitty images first — otherwise the previous grid's
	// thumbnails sit on top of the modal card. Placements only (d=a):
	// the pixel data stays resident so leaving the modal re-places the
	// grid instantly.
	if a.inlineHDEnabled() && a.emittedLayout != "" {
		b.WriteString(hd.KittyDeletePlacements())
		a.emittedLayout = ""
		a.emittedCells = nil
		a.animState = nil
	}
	a.renderBackdrop(b)

	hint := hk("ENTR") + dimStyle(" apply   ") +
		hk("ESC") + dimStyle(" cancel")

	inner := a.cardInnerWidth()
	input := renderInputLine(a.searchInput, a.searchCursorPos, inner-1)
	lines := []string{
		section("filter") + dimStyle("  empty = show all"),
		input,
	}
	if a.errorMessage != "" {
		lines = append(lines, errStyle(summarizeError(a.errorMessage)))
	}
	a.drawCenteredCard(b, "FILTER", lines, hint, inner)
}

func (a *App) renderList(b *strings.Builder) {
	header := fmt.Sprintf("%s  %s  %s%s",
		accentB("LIST"),
		fmt.Sprintf("[%d/%d]", a.cursor+1, max(len(a.files), 0)),
		section("sort"), dimStyle(" ")+cyanS(a.sortHeaderLabel()),
	)
	if a.loading {
		header += "  " + scanPulse(a.scanFound())
	}
	a.writeLineReserveRight(b, 1, header, indicatorReservedCols)
	a.writeLineAt(b, 2, section("source")+" "+dimStyle(a.rootPath))

	visible := a.listVisibleRows()
	startRow := 4
	l := a.layout()
	for i := 0; i < visible; i++ {
		line := a.listOffset + i
		if line >= len(l.lines) {
			a.writeLineAt(b, startRow+i, "")
			continue
		}
		idx := l.lines[line]
		if idx == noFile {
			a.writeLineAt(b, startRow+i, folderHeading(l.lineDir[line], a.cols-1))
			continue
		}
		f := a.files[idx]
		marker := "    "
		row := f.Title
		if a.isMarked(f.Path) {
			marker = styleBold + colGreen + "[" + strings.TrimSpace(markGlyph) + "] " + styleReset
		}
		if idx == a.cursor {
			if !a.isMarked(f.Path) {
				marker = accent("[>] ")
			}
			row = accentB(f.Title)
		} else if c := subdirColor(f.Dir); c != "" && a.cfg.ColorSubdirNames {
			row = c + f.Title + styleReset
		}
		modStr := ""
		if !f.ModTime.IsZero() {
			modStr = "  " + dimStyle(f.ModTime.Format("2006-01-02 15:04"))
		}
		a.writeLineAt(b, startRow+i, marker+row+modStr)
	}

	// Reserved bottom rows: a.rows = identity strip,
	// a.rows-1 = errorMessage, a.rows-2 = footer hint, a.rows-3 = activity.
	a.writeLineAt(b, a.rows-2, a.footerHint())
	if a.errorMessage != "" {
		a.writeLineAt(b, a.rows-1, errStyle(summarizeError(a.errorMessage)))
	}
}

// footerHint shows the handful of keys worth having on screen, or
// nothing while the footer is hidden (i toggles it). The full table is
// one keypress away via F1.
func (a *App) footerHint() string {
	if !a.showFooter {
		return ""
	}
	return hk("SPC") + dimStyle(":random  ") +
		hk("ENTR") + dimStyle(":open  ") +
		hk("/") + dimStyle(":filter  ") +
		hk("o") + dimStyle(":dir  ") +
		hk("+") + dimStyle("/") + hk("-") + dimStyle(":zoom  ") +
		hk("TAB") + dimStyle(":view  ") +
		hk("F1") + dimStyle(":help  ") +
		hk("i") + dimStyle(":hide  ") +
		hk("q") + dimStyle(":quit")
}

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

func (a *App) renderHistory(b *strings.Builder) {
	// Don't re-render the underlying browse view — kitty images would
	// otherwise sit on top of the modal card. Placements only (d=a);
	// data stays resident for an instant return to the grid.
	if a.inlineHDEnabled() && a.emittedLayout != "" {
		b.WriteString(hd.KittyDeletePlacements())
		a.emittedLayout = ""
		a.emittedCells = nil
		a.animState = nil
	}
	a.renderBackdrop(b)

	hint := hk("ENTR") + dimStyle(" open   ") +
		hk("↑") + dimStyle("/") + hk("↓") + dimStyle(" navigate   ") +
		hk("DEL") + dimStyle(" remove   ") +
		hk("S+DEL") + dimStyle(" clear   ") +
		hk("o") + dimStyle(" new path   ") +
		hk("ESC") + dimStyle(" back")

	inner := a.cardInnerWidth()
	lines := make([]string, 0, len(a.historyDirs)+2)
	if len(a.historyDirs) == 0 {
		// Defensive: openHistory routes empties straight to the path
		// input modal, so this branch only ever fires if the user's
		// last_dirs.json was tampered with at runtime. Keep it
		// explicit so they don't see a half-empty card.
		lines = append(lines, dimStyle("No recent directories yet."))
		lines = append(lines, "")
		lines = append(lines, dimStyle("Press ")+hk("o")+dimStyle(" to enter a path."))
	} else {
		lines = append(lines, dimStyle(fmt.Sprintf("  Pick a recent directory  (%d)", len(a.historyDirs))))
		// Numbered list with full-row reverse-video highlight on the
		// selected entry. The number prefix and the bg-coloured bar
		// make it unambiguous that this is a list (and which item is
		// selected) even when there's only one entry.
		for i, dir := range a.historyDirs {
			prefix := fmt.Sprintf("  %2d. ", i+1)
			text := shorten(dir, inner-len(prefix)-1)
			row := prefix + text
			if i == a.historyCursor {
				// Pad the row to inner width inside the inverted
				// block so the highlight extends to the right edge.
				padded := term.PadRight(row, inner-1)
				row = colYellow + "\x1b[7m" + padded + "\x1b[27m" + styleReset
			} else {
				row = dimStyle(row)
			}
			lines = append(lines, row)
		}
	}
	if a.historyConfirmClear {
		lines = append(lines, "")
		lines = append(lines, errStyle("Clear ALL recent directories? ")+accentB("[y/N]"))
	}
	if a.errorMessage != "" {
		lines = append(lines, errStyle(summarizeError(a.errorMessage)))
	}
	a.drawCenteredCard(b, "RECENT DIRECTORIES", lines, hint, inner)
}

func (a *App) renderDirInput(b *strings.Builder) {
	// Hide kitty images first — same as renderSearch / renderHistory:
	// otherwise the previous grid's thumbnails would obscure the
	// modal card. Placements only; data stays resident.
	if a.inlineHDEnabled() && a.emittedLayout != "" {
		b.WriteString(hd.KittyDeletePlacements())
		a.emittedLayout = ""
		a.emittedCells = nil
		a.animState = nil
	}
	a.renderBackdrop(b)

	hint := hk("ENTR") + dimStyle(" confirm   ") + hk("ESC") + dimStyle(" cancel")

	inner := a.cardInnerWidth()
	input := renderInputLine(a.dirInputValue, a.dirInputCursor, inner-1)
	lines := []string{
		section("path") + dimStyle("  absolute or relative"),
		input,
	}
	a.drawCenteredCard(b, "OPEN DIRECTORY", lines, hint, inner)
}

// renderBackdrop paints a minimal background (title + current root path) so
// modal popups don't sit on a fully empty screen when no list/grid mode is
// underneath.
func (a *App) renderBackdrop(b *strings.Builder) {
	a.writeLineAt(b, 1, accentB("RANDOMVIDEO")+"  "+dimStyle(a.rootPath))
}

// cardInnerWidth picks a content width for centered popups: roughly two
// thirds of the terminal, clamped so the card stays readable on tiny and
// gigantic terminals alike.
func (a *App) cardInnerWidth() int {
	w := a.cols * 2 / 3
	if w < 32 {
		w = 32
	}
	if w > a.cols-4 {
		w = a.cols - 4
	}
	if w < 10 {
		w = 10
	}
	return w
}

// renderInputLine draws an editable text line with an inline reverse-video
// cursor block. The visible region is at most maxW cells wide; when the
// value overflows, the window scrolls horizontally so the cursor stays in
// view. Output is padded to maxW so card alignment is preserved.
func renderInputLine(value string, cursorPos, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	r := []rune(value)
	if cursorPos < 0 {
		cursorPos = 0
	}
	if cursorPos > len(r) {
		cursorPos = len(r)
	}

	// Reserve one cell for the cursor block when it sits past the last
	// character; this also keeps a stable trailing caret on empty input.
	winW := maxW
	start := 0
	if cursorPos >= winW {
		start = cursorPos - winW + 1
	}
	end := start + winW
	if end > len(r) {
		end = len(r)
	}
	visible := r[start:end]
	relCursor := cursorPos - start

	var out strings.Builder
	// Glitch-style prefix prompt.
	prompt := colYellow + ">> " + styleReset
	out.WriteString(prompt)
	for i, ch := range visible {
		if i == relCursor {
			out.WriteString("\x1b[7m")
			out.WriteRune(ch)
			out.WriteString("\x1b[27m")
		} else {
			out.WriteRune(ch)
		}
	}
	if relCursor >= len(visible) {
		// Blinking-style cursor block; the actual blink depends on the
		// terminal's reverse-video rendering, but it stays clearly visible.
		out.WriteString("\x1b[7m \x1b[27m")
	}

	cur := term.VisibleWidth(out.String())
	if cur < maxW+3 { // +3 for ">> " prompt
		out.WriteString(strings.Repeat(" ", maxW+3-cur))
	}
	return out.String()
}

// drawCenteredCard renders a bordered popup centered on the screen with a
// title bar, body lines, and a hint footer. Uses Cyberpunk-style double
// box drawing in yellow. innerW is the content width (excluding the two
// border columns); callers should size lines to that width when they need
// exact padding.
func (a *App) drawCenteredCard(b *strings.Builder, title string, lines []string, hint string, innerW int) {
	if innerW < 8 {
		innerW = 8
	}
	cardW := innerW + 2
	bodyRows := len(lines)
	cardH := 1 + 1 + 1 + bodyRows + 1 + 1 + 1 // top, title, sep, body, sep, hint, bottom

	startY := (a.rows - cardH) / 2
	if startY < 1 {
		startY = 1
	}
	startX := (a.cols - cardW) / 2
	if startX < 1 {
		startX = 1
	}

	border := strings.Repeat("═", innerW)
	sep := accent("╠") + accent(border) + accent("╣")
	bar := accent("║")

	b.WriteString(term.MoveTo(startY, startX))
	b.WriteString(accent("╔") + accent(border) + accent("╗"))

	b.WriteString(term.MoveTo(startY+1, startX))
	b.WriteString(bar + term.PadRight(" "+accentB(title), innerW) + bar)

	b.WriteString(term.MoveTo(startY+2, startX))
	b.WriteString(sep)

	for i, l := range lines {
		b.WriteString(term.MoveTo(startY+3+i, startX))
		b.WriteString(bar + " " + term.PadRight(l, innerW-1) + bar)
	}

	b.WriteString(term.MoveTo(startY+3+bodyRows, startX))
	b.WriteString(sep)

	b.WriteString(term.MoveTo(startY+4+bodyRows, startX))
	b.WriteString(bar + term.PadRight(" "+hint, innerW) + bar)

	b.WriteString(term.MoveTo(startY+5+bodyRows, startX))
	b.WriteString(accent("╚") + accent(border) + accent("╝"))
}

// renderOverlay draws the scrollable shortcut card (F1).
//
// Kitty images live above the text layer, so the grid's thumbnails have
// to be un-placed before the card is drawn or they would cover it. That
// is safe here because the renderer re-transmits every visible tile
// when the overlay closes — the pool still holds the encodings, so the
// return costs one page of placements, not one ffmpeg run.
func (a *App) renderOverlay(b *strings.Builder) {
	if a.inlineHDEnabled() && a.emittedLayout != "" {
		b.WriteString(hd.KittyDeletePlacements())
		// The next browse-mode render must re-transmit every cell from
		// scratch, so reset the per-cell tracking.
		a.emittedLayout = ""
		a.emittedCells = nil
		a.animState = nil
	}
	a.renderBackdrop(b)

	lines, keyW := shortcutLines()

	// Card width: widest "key  description" row, clamped to the screen.
	cardW := keyW + 4 + shortcutDescWidth() + 4
	if cardW > a.cols-2 {
		cardW = a.cols - 2
	}
	if cardW < 24 {
		cardW = 24
	}
	innerW := cardW - 2

	// Card height: title + separator + body + separator + footer +
	// two borders. The body scrolls when the terminal is too short.
	const chrome = 6
	maxBody := a.rows - 2 - chrome
	if maxBody < 3 {
		maxBody = 3
	}
	body := len(lines)
	if body > maxBody {
		body = maxBody
	}
	maxScroll := len(lines) - body
	if maxScroll < 0 {
		maxScroll = 0
	}
	if a.overlayScroll > maxScroll {
		a.overlayScroll = maxScroll
	}
	if a.overlayScroll < 0 {
		a.overlayScroll = 0
	}

	cardH := body + chrome
	startY := (a.rows - cardH) / 2
	if startY < 1 {
		startY = 1
	}
	startX := (a.cols - cardW) / 2
	if startX < 1 {
		startX = 1
	}

	border := accent(strings.Repeat("─", innerW))
	bar := accent("│")
	sep := accent("├") + border + accent("┤")

	b.WriteString(term.MoveTo(startY, startX))
	b.WriteString(accent("┌") + border + accent("┐"))

	title := accentB("SHORTCUTS")
	if maxScroll > 0 {
		title += "  " + dimStyle(fmt.Sprintf("%d-%d/%d",
			a.overlayScroll+1, a.overlayScroll+body, len(lines)))
	}
	b.WriteString(term.MoveTo(startY+1, startX))
	b.WriteString(bar + " " + term.PadRight(title, innerW-1) + bar)
	b.WriteString(term.MoveTo(startY+2, startX))
	b.WriteString(sep)

	for i := 0; i < body; i++ {
		line := lines[a.overlayScroll+i].render(keyW)
		b.WriteString(term.MoveTo(startY+3+i, startX))
		b.WriteString(bar + " " + term.PadRight(line, innerW-1) + bar)
	}

	b.WriteString(term.MoveTo(startY+3+body, startX))
	b.WriteString(sep)

	hint := dimStyle("any key closes")
	if maxScroll > 0 {
		hint = hk("↑") + dimStyle("/") + hk("↓") + dimStyle(" scroll   ") + hint
	}
	b.WriteString(term.MoveTo(startY+4+body, startX))
	b.WriteString(bar + " " + term.PadRight(hint, innerW-1) + bar)

	b.WriteString(term.MoveTo(startY+5+body, startX))
	b.WriteString(accent("└") + border + accent("┘"))
}

// overlayLine is one row of the shortcut card: a group heading, a
// binding, or a blank spacer.
type overlayLine struct {
	heading string
	key     string
	desc    string
}

func (l overlayLine) render(keyW int) string {
	switch {
	case l.heading != "":
		return section(l.heading)
	case l.key == "" && l.desc == "":
		return ""
	case l.key == "":
		return dimStyle(l.desc)
	}
	return hk(l.key) + strings.Repeat(" ", keyW-len(l.key)+2) + dimStyle(l.desc)
}

// shortcutLines flattens the grouped binding table into card rows and
// returns the width the key column needs.
func shortcutLines() ([]overlayLine, int) {
	groups := shortcutGroups()
	keyW := 0
	for _, g := range groups {
		for _, r := range g.rows {
			if len(r[0]) > keyW {
				keyW = len(r[0])
			}
		}
	}
	var out []overlayLine
	for i, g := range groups {
		if i > 0 {
			out = append(out, overlayLine{})
		}
		out = append(out, overlayLine{heading: g.title})
		for _, r := range g.rows {
			out = append(out, overlayLine{key: r[0], desc: r[1]})
		}
	}
	return out, keyW
}

// shortcutDescWidth is the widest description across all groups, used
// to size the card.
func shortcutDescWidth() int {
	w := 0
	for _, g := range shortcutGroups() {
		for _, r := range g.rows {
			if len(r[1]) > w {
				w = len(r[1])
			}
		}
	}
	return w
}

// overlayScrollStep is how far PgUp/PgDn move inside the card.
const overlayScrollStep = 8

func (a *App) renderConfirmDelete(b *strings.Builder) {
	if a.deletePermanent {
		a.writeLineAt(b, 2, errStyle(bold("[!! PERMANENT DELETE !!] confirm?")))
	} else {
		a.writeLineAt(b, 2, accentB("MOVE TO TRASH?"))
	}
	a.writeLineAt(b, 4, "  "+dimStyle(a.deleteSummary()))
	if a.deletePermanent {
		a.writeLineAt(b, 6, errStyle("this cannot be undone"))
	}
	a.writeLineAt(b, 8,
		hk("ENTR")+dimStyle("/")+hk("y")+dimStyle(" confirm   ")+
			hk("ESC")+dimStyle("/")+hk("n")+dimStyle(" cancel"),
	)
}

func (a *App) renderHDPreview(b *strings.Builder) {
	// Drop any prior kitty image from the canvas; sixel/iTerm don't need
	// this since their pixels live in or scroll with the cell buffer.
	// This is a real data wipe (d=A) — the preview transmits large
	// images each frame that must not accumulate.
	if a.hdProtocol == hd.ProtoKitty.String() {
		b.WriteString(hd.KittyDeleteAll())
	}
	title := accentB("HD PREVIEW") + "  " + section("proto") + " " + cyanS(a.hdProtocol)
	a.writeLineAt(b, 1, title)
	if a.cursor >= 0 && a.cursor < len(a.files) {
		a.writeLineAt(b, 2, dimStyle(fmt.Sprintf("[%d/%d] ", a.cursor+1, len(a.files)))+a.files[a.cursor].Title)
	}

	if a.hdError != "" {
		a.writeLineAt(b, 4, errStyle(a.hdError))
		a.writeLineAt(b, 6, dimStyle("open this directory in kitty, ghostty, wezterm, foot,"))
		a.writeLineAt(b, 7, dimStyle("Konsole 25.04+, or any terminal with sixel support"))
		a.writeLineAt(b, a.rows-2, hk("ESC")+dimStyle("/")+hk("F11")+dimStyle(" close"))
		return
	}

	img, err := a.hdImage()
	if err != nil {
		a.writeLineAt(b, 4, errStyle("preview failed: "+err.Error()))
		a.writeLineAt(b, a.rows-2, hk("ESC")+dimStyle(" close   ")+hk("LFT")+dimStyle("/")+hk("RGT")+dimStyle(" prev/next"))
		return
	}
	if img == nil {
		a.writeLineAt(b, 4, dimStyle("preparing preview ..."))
		a.writeLineAt(b, a.rows-2, hk("ESC")+dimStyle(" close   ")+hk("LFT")+dimStyle("/")+hk("RGT")+dimStyle(" prev/next"))
		return
	}

	// Reserve top 3 rows for status, bottom 2 rows for hint + status footer.
	imgTopRow := 4
	imgRows := uint32(a.rows - imgTopRow - 2)
	imgCols := uint32(a.cols)

	// Move to image position and emit image escape sequence.
	b.WriteString(term.MoveTo(imgTopRow, 1))
	if err := a.emitImage(b, img, imgCols, imgRows); err != nil {
		a.writeLineAt(b, 4, errStyle("emit failed: "+err.Error()))
	}

	a.writeLineAt(b, a.rows-2,
		hk("ESC")+dimStyle("/")+hk("F11")+dimStyle(" close   ")+
			hk("LFT")+dimStyle("/")+hk("RGT")+dimStyle(" prev/next"),
	)
}

// emitImage writes the inline-image escape sequence into b using the
// detected protocol. cellCols/cellRows constrain only kitty placements.
func (a *App) emitImage(b *strings.Builder, img image.Image, cellCols, cellRows uint32) error {
	proto, _ := a.detectProtocol()
	return hd.Render(b, img, proto, cellCols, cellRows)
}

// shortcutGroup is one titled block of key bindings in the help card.
type shortcutGroup struct {
	title string
	rows  [][2]string
}

// shortcutGroups is the single source of truth for the key map: the
// help overlay renders it, and README.md mirrors it. Bindings follow
// the conventions a Linux TUI user already has in their fingers —
// hjkl/arrows to move, g/G for ends, "/" to filter, q to quit — with
// the old F-keys kept as aliases.
func shortcutGroups() []shortcutGroup {
	return []shortcutGroup{
		{"navigate", [][2]string{
			{"arrows", "Move selection"},
			{"PgUp PgDn", "Previous / next page"},
			{"Home End", "First / last file"},
			{"ENTER", "Open selected file"},
			{"F11 (f)", "Fullscreen HD preview"},
		}},
		{"random", [][2]string{
			{"SPACE", "Open a random file (no repeats)"},
			{"u", "Start a new random round"},
			{"p", "Recently drawn random files"},
			{"P", "Reopen the last random file"},
		}},
		{"view", [][2]string{
			{"TAB", "Toggle grid / list view"},
			{"+ -", "Zoom in / out (bigger / smaller cells)"},
			{"[ ]", "Fewer / more columns"},
			{"{ }", "Fewer / more rows"},
			{"a", "Toggle animated GIF previews"},
			{"i", "Show / hide the key hint line"},
		}},
		{"sort", [][2]string{
			{"n N", "Name ascending / descending"},
			{"m M", "Modified ascending / descending"},
			{"c C", "Created ascending / descending"},
			{"s S", "Size ascending / descending"},
			{"d D", "Root / subdirectory files first (again: off)"},
			{"z", "Shuffle the list"},
		}},
		{"directory", [][2]string{
			{"/", "Filter by name (//text: by folder path)"},
			{"o", "Open another directory"},
			{"O", "Recent directories"},
			{"F5 (r)", "Rescan current directory"},
		}},
		{"files", [][2]string{
			{"INS (t)", "Mark / unmark, then next file"},
			{"DEL", "Trash marked or selected (with confirm)"},
			{"S+DEL", "Delete permanently (with confirm)"},
			{"ESC", "Clear marks, then the filter"},
		}},
		{"app", [][2]string{
			{"F1", "Toggle this overlay"},
			{"q ^C", "Quit (^C works even on a stuck UI)"},
		}},
	}
}
