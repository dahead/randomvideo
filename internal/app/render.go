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
//   row a.rows     — blank (was identity strip; identity removed,
//                    LED indicators in top-right carry the state)
//   row a.rows-1   — error message (when present)
//   row a.rows-2   — footer hint (listFooterHint)
//   row a.rows-3   — blank spacer (visual breathing room)
//   row a.rows-4   — activity strip (dim grey "what's running")
const reservedBottomRows = 5

// Progressive image-quality ladder. The renderer always emits the
// best available level for a cell; the per-cell loop only upgrades,
// never downgrades, so a user looking at a sub-bucket thumbnail
// smoothly transitions to the optimal tile and finally to the
// animated gif as workers catch up — without flickering between
// levels.
const (
	qNone     = 0
	qFallback = 1 // any cached escape (possibly mis-sized) — survives resize gap
	qTileSub  = 2 // small bucket still (fast first paint)
	qTileOpt  = 3 // optimal bucket still (display-quality)
	qAnimLo   = 4 // 5-frame gif (visible-fast, drains Q1 first)
	qAnimHi   = 5 // 10-frame gif (visible-smooth upgrade)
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
//              completed successfully → safe to call "done"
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
		return dimStyle(fmt.Sprintf("indexing  %s  %d found", a.rootPath, len(a.files)))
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
		// Kitty placements outlive ClearScreen on a real terminal; wipe
		// them too whenever we do a full reset, to avoid stale tiles
		// bleeding through on the next layout. The image DATA stays
		// resident (d=a, not d=A) so the next grid paint re-places it
		// without re-uploading a single pixel — unless a real flush was
		// requested (directory switch), where the old images can never
		// be shown again and the terminal's memory should be freed.
		if a.inlineHDEnabled() {
			if a.pendingImageFlush {
				b.WriteString(hd.KittyDeleteAll())
				a.sentImages = nil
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
	if a.inlineHDEnabled() {
		b.WriteString(hd.KittyDeletePlacements())
		a.emittedLayout = ""
		a.emittedCells = nil
		a.animState = nil
	}
	a.renderBackdrop(b)

	hint := hk("ENTR") + dimStyle(" search   ") +
		hk("F3") + dimStyle(" dir   ") +
		hk("F7") + dimStyle(" history   ") +
		hk("F1") + dimStyle(" help   ") +
		hk("ESC") + dimStyle(" quit")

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
		section("sort"), dimStyle(" ")+cyanS(sortLabel(a.sortMode)),
	)
	if a.loading {
		header += "  " + scanPulse(len(a.files))
	}
	a.writeLineReserveRight(b, 1, header, indicatorReservedCols)
	a.writeLineAt(b, 2, section("source")+" "+dimStyle(a.rootPath))

	visible := a.listVisibleRows()
	startRow := 4
	for i := 0; i < visible; i++ {
		idx := a.listOffset + i
		if idx >= len(a.files) {
			a.writeLineAt(b, startRow+i, "")
			continue
		}
		f := a.files[idx]
		marker := "    "
		row := f.Title
		if idx == a.cursor {
			marker = accent("[>] ")
			row = accentB(f.Title)
		}
		modStr := ""
		if !f.ModTime.IsZero() {
			modStr = "  " + dimStyle(f.ModTime.Format("2006-01-02 15:04"))
		}
		a.writeLineAt(b, startRow+i, marker+row+modStr)
	}

	// Reserved bottom rows: a.rows = identity strip,
	// a.rows-1 = errorMessage, a.rows-2 = footer hint, a.rows-3 = activity.
	a.writeLineAt(b, a.rows-2, listFooterHint())
	if a.errorMessage != "" {
		a.writeLineAt(b, a.rows-1, errStyle(summarizeError(a.errorMessage)))
	}
}

// listFooterHint shows only the minimum set of hotkeys; the full table
// is one keypress away via F1 (overlay) so we don't crowd the UI.
func listFooterHint() string {
	return hk("ENTR") + dimStyle(":open  ") +
		hk("F1") + dimStyle(":overlay  ") +
		hk("F3") + dimStyle(":dir  ") +
		hk("F4") + dimStyle(":filter  ") +
		hk("F7") + dimStyle(":history  ") +
		hk("F12") + dimStyle("/") + hk("F2") + dimStyle(":zoom-/+  ") +
		hk("S+L/R") + dimStyle(":cols  ") +
		hk("S+U/D") + dimStyle(":rows  ") +
		hk("TAB") + dimStyle(":grid  ") +
		hk("^C") + dimStyle(":quit")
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

	cursorRow := a.cursor / a.gridCols
	totalRows := (len(a.files) + a.gridCols - 1) / a.gridCols
	startRow := scrollStart(cursorRow, totalRows, rows)

	startY := 4
	for r := 0; r < rows; r++ {
		rowIdx := startRow + r
		if rowIdx >= totalRows {
			a.writeLineAt(b, startY+r*rowH, "")
			continue
		}
		var line strings.Builder
		for c := 0; c < a.gridCols; c++ {
			idx := rowIdx*a.gridCols + c
			if idx >= len(a.files) {
				line.WriteString(strings.Repeat(" ", cellW))
				continue
			}
			f := a.files[idx]
			cell := term.Truncate(f.Title, cellW-2)
			cell = " " + cell
			cell = term.PadRight(cell, cellW)
			if idx == a.cursor {
				cell = accentB(cell)
			}
			line.WriteString(cell)
		}
		a.writeLineAt(b, startY+r*rowH, line.String())
	}

	a.writeLineAt(b, a.rows-2, listFooterHint())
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

// renderGridHD draws the grid with inline kitty graphics. Each cell shows a
// thumbnail above its filename label; cells are sized so the grid fits the
// current terminal viewport, and the thumbnail bucket is picked from the
// terminal's per-cell pixel size so images stay sharp without wasting cache.
func (a *App) renderGridHD(b *strings.Builder) {
	a.writeGridHeader(b)

	const labelRows = 1
	const gapRows = 1

	cellW := a.cols / a.gridCols
	if cellW < 6 {
		cellW = 6
	}

	// Cell height is driven by gridRows directly: divide the available
	// vertical space by the requested row count. At gridRows=1 the
	// single image takes the full viewport height.
	availableRows := a.rows - 3 - reservedBottomRows
	if availableRows < 3 {
		availableRows = 3
	}
	cellRowH := availableRows / a.gridRows
	if cellRowH < 3 { // need at least 1 image row + label + gap
		cellRowH = 3
	}
	imgRows := cellRowH - labelRows - gapRows
	if imgRows < 1 {
		imgRows = 1
	}

	rows := availableRows / cellRowH
	if rows < 1 {
		rows = 1
	}
	if rows > a.gridRows {
		rows = a.gridRows
	}

	totalRows := (len(a.files) + a.gridCols - 1) / a.gridCols

	// Page-aligned scroll: startRow snaps to the top of whichever page
	// contains the cursor. Inside a page the cursor moves freely
	// without scrolling — cursor-up/down only changes startRow when it
	// would leave the page (handled by handleGridNav). Effect: no
	// per-cell shifting, no row-by-row flicker, just clean page flips.
	pageRows := rows
	if pageRows < 1 {
		pageRows = 1
	}
	cursorRow := a.cursor / a.gridCols
	pageIdx := cursorRow / pageRows
	startRow := pageIdx * pageRows
	if startRow+pageRows > totalRows {
		startRow = totalRows - pageRows
		if startRow < 0 {
			startRow = 0
		}
	}

	bucket := config.PickThumbBucket((cellW - 1) * a.cellPxW)
	// Publish the live grid geometry for the background anim warm pass,
	// which encodes bundles at whatever bucket / cell box is on screen.
	a.geomBucket.Store(int32(bucket))
	a.geomCC.Store(int32(cellW - 1))
	a.geomCR.Store(int32(imgRows))
	a.gridDiag(uint32(cellW-1), uint32(imgRows), bucket, startRow, rows)
	a.scheduleVisibleAndAhead(startRow, rows, totalRows, bucket, cellW-1, imgRows)

	// During a scan we still suppress images entirely — labels are
	// cheap to write and image transmission would compete with the
	// pool's cache phase for terminal bandwidth.
	if a.loading {
		a.emittedLayout = ""
		a.emittedCells = nil
		a.animState = nil
	}

	// layoutKey identifies the visible-cell geometry (window, grid
	// shape, source-file ordering). When it changes the user effectively
	// has a new screen: we wipe kitty images and start a fresh
	// per-cell emit log so every visible cell paints once.
	//
	// Critically, an encoder completion (imgReadySeq bump) does NOT
	// invalidate the layout. Newly cached tiles are picked up by the
	// per-cell loop below — they appear without disturbing already-
	// drawn cells. That's what removes the flicker.
	layoutKey := fmt.Sprintf("%d|%d|%d|%d|%d|%d|%d|%d|%d",
		a.filesVersion, startRow, rows, a.gridCols, cellW, imgRows, cellRowH, a.cols, bucket)
	if a.emittedLayout != layoutKey {
		// Placements only (d=a): the terminal keeps every transmitted
		// image resident, so the per-cell loop below re-places already-
		// uploaded tiles with ~30-byte commands. A page flip or filter
		// change re-uploads nothing.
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
			logger.F("cell_w", cellW),
			logger.F("cell_row_h", cellRowH),
		)
		a.emittedLayout = layoutKey
		a.emittedCells = make(map[int]int, rows*a.gridCols)
		a.animState = nil
	}
	// A bump on imgReadySeq doesn't trigger a wipe — we just consume it
	// so the seen counter tracks; freshly cached cells are emitted by
	// the per-cell loop on this same frame.
	a.imgReadySeen = a.imgReadySeq.Load()

	// Single-cursor animation policy: only the cell under the cursor
	// runs a gif. When the cursor moves off a cell we tear down its
	// animation state and force a re-emit at static-tile quality so
	// the per-path kitty image-id is overwritten with a still frame.
	// Without the emittedCells reset the renderer would see "current
	// quality is qAnimLo/Hi, no upgrade available, do nothing" and
	// the last anim frame would freeze on screen indefinitely.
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
	startY := 4
	for r := 0; r < rows; r++ {
		rowIdx := startRow + r
		if rowIdx >= totalRows {
			break
		}
		for c := 0; c < a.gridCols; c++ {
			idx := rowIdx*a.gridCols + c
			if idx >= len(a.files) {
				break
			}
			f := a.files[idx]
			cellX := c*cellW + 1
			cellY := startY + r*cellRowH

			// Progressive emit ladder. Find the highest-quality cached
			// representation for this file and emit it only if it's
			// strictly better than what the cell already shows — except
			// for animation, where we always check whether the next gif
			// frame is due to be swapped in.
			//
			//   qAnim    = optimal-bucket animation (client-side cycled)
			//   qTileOpt = optimal-bucket still
			//   qTileSub = small-bucket still
			//
			// The kitty image-id is derived from the source path for
			// every layer, so each upgrade replaces the previous
			// transmission in place — no flicker, no black gap. Animation
			// frame switches reuse that same id: emitting the next a=T
			// payload replaces the displayed frame in place.
			//
			// Every cell drawn here is by definition inside the viewport,
			// so all encode-on-miss requests MUST use PriVisible — that
			// puts them in Q0/Q1 of the encoder pool, ahead of every
			// look-ahead and background encode. With PriAhead they ended
			// up in Q3 behind ~4000 background gif encodes and the user
			// never saw the viewport animation.
			if !a.loading {
				current := a.emittedCells[idx]
				cc, cr := uint32(cellW-1), uint32(imgRows)

				// Single-cursor animation: the gif probe only runs for
				// the cell the user is currently focused on. Every
				// other visible cell stays as a static tile, even if
				// its gif happens to be cached — emitting 16 parallel
				// gifs costs ~30 fps × 16 cells of TTY bandwidth and
				// burned the user's CPU for no real benefit. Two-stage
				// hi/lo ladder still applies for the cursor cell:
				// prefer hi (smoother) when cached, fall back to lo,
				// schedule the missing one in scheduleVisibleAndAhead.
				var anim *hd.AnimFrames
				animQ := qAnimLo
				isCursor := idx == a.cursor
				if isCursor && a.cfg.GifEnabled && a.isVideo(f.Path) {
					if a.cfg.GifHiEnabled {
						if hi := a.pool.KittyAnim(f.Path, bucket, a.cfg.GifMaxFramesHi, cc, cr, genqueue.PriVisible); hi != nil {
							anim = hi
							animQ = qAnimHi
						}
					}
					if anim == nil {
						anim = a.pool.KittyAnim(f.Path, bucket, a.cfg.GifMaxFrames, cc, cr, genqueue.PriVisible)
					}
				}

				if anim != nil && len(anim.Frames) > 0 {
					if a.animState == nil {
						a.animState = make(map[int]*animPlay)
					}
					st := a.animState[idx]
					if st == nil || st.bundle != anim {
						upgraded := st != nil && st.bundle != nil && current == qAnimLo && animQ == qAnimHi
						st = &animPlay{
							bundle:     anim,
							frameIdx:   0,
							nextSwitch: now.Add(animDelay(anim, 0)),
						}
						a.animState[idx] = st
						b.WriteString(term.MoveTo(cellY, cellX))
						b.WriteString(anim.Frames[0])
						a.emittedCells[idx] = animQ
						a.noteSent(b, f.Path, animQ, bucket)
						if upgraded && !a.animFirstUpgradeLogged {
							a.animFirstUpgradeLogged = true
							logger.Event("anim_first_upgrade",
								logger.F("cell_idx", idx),
								logger.F("frames_total", len(anim.Frames)),
							)
						}
					} else if !now.Before(st.nextSwitch) {
						st.frameIdx = (st.frameIdx + 1) % len(anim.Frames)
						st.nextSwitch = now.Add(animDelay(anim, st.frameIdx))
						b.WriteString(term.MoveTo(cellY, cellX))
						b.WriteString(anim.Frames[st.frameIdx])
						a.emittedCells[idx] = animQ
						a.noteSent(b, f.Path, animQ, bucket)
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
				} else {
					// No anim available — drop any stale animation
					// state for this cell (e.g. cache eviction).
					if a.animState != nil {
						delete(a.animState, idx)
					}
					best := qNone
					var bestEnc *genqueue.TileEnc
					bestBucket := bucket
					if enc := a.pool.KittyTile(f.Path, bucket, cc, cr, genqueue.PriVisible); enc != nil {
						best, bestEnc = qTileOpt, enc
					} else if enc := a.pool.KittyTile(f.Path, a.cfg.FirstPreviewW, cc, cr, genqueue.PriVisible); enc != nil {
						best, bestEnc, bestBucket = qTileSub, enc, a.cfg.FirstPreviewW
					}
					if best > current && bestEnc != nil {
						// Transmit the pixels only if the terminal does
						// not already hold this exact (quality, bucket)
						// for the path; otherwise a placement command
						// alone re-shows it — that's the transmit-once
						// fast path that makes page flips instant.
						b.WriteString(term.MoveTo(cellY, cellX))
						res, resident := a.sentImages[f.Path]
						if !resident || res.q != best || res.bucket != bestBucket {
							b.WriteString(bestEnc.Transmit)
						}
						b.WriteString(hd.KittyPlace(bestEnc.ID, cc, cr))
						a.noteSent(b, f.Path, best, bestBucket)
						a.emittedCells[idx] = best
					} else if current < qFallback {
						// Nothing encoded at the current geometry yet,
						// but the terminal may still hold this path's
						// pixels from an earlier bucket or quality
						// (right after a zoom / resize). Re-placing
						// that stale data scaled into the new cell box
						// beats a black cell; the proper-sized encode
						// that lands later upgrades it in place via
						// the shared path-derived image id.
						if _, resident := a.sentImages[f.Path]; resident {
							b.WriteString(term.MoveTo(cellY, cellX))
							b.WriteString(hd.KittyPlace(genqueue.KittyIDFor(f.Path), cc, cr))
							a.emittedCells[idx] = qFallback
						}
					}
				}
			}

			// Labels are always rewritten — they're a single PadRight
			// per cell and the cursor highlight has to stay in sync
			// with arrow key navigation.
			label := term.Truncate(f.Title, cellW-2)
			label = " " + label
			label = term.PadRight(label, cellW)
			if idx == a.cursor {
				label = accentB(label)
			}
			b.WriteString(term.MoveTo(cellY+imgRows, cellX))
			b.WriteString(label)
		}
	}

	a.writeLineAt(b, a.rows-2, listFooterHint())
	if a.errorMessage != "" {
		a.writeLineAt(b, a.rows-1, errStyle(summarizeError(a.errorMessage)))
	}
}

func (a *App) writeGridHeader(b *strings.Builder) {
	header := fmt.Sprintf("%s %dx%d  [%d/%d]  %s %s",
		accentB("GRID"), a.gridCols, a.gridRows, a.cursor+1, max(len(a.files), 0),
		section("sort"), cyanS(sortLabel(a.sortMode)),
	)
	if a.inlineHDEnabled() {
		header += "  " + dimStyle("kitty inline")
	}
	if a.loading {
		header += "  " + scanPulse(len(a.files))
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
//   1. Sub-bucket (240px) thumbnails for every visible cell at
//      PriVisible — the "fast first paint" wave. These show up
//      almost immediately so the screen isn't blank.
//   2. Optimal-bucket thumbnails for visible cells at PriVisible —
//      display-quality stills for the whole viewport. Drains after
//      wave 1 inside Q0.
//   3. Gif (lo + hi) for the cursor cell ONLY at PriVisible. Per
//      the single-cursor animation policy, only the focused cell
//      runs an animation; non-cursor visible cells stay as static
//      tiles. Pre-warming gifs for cells the user might never look
//      at would burn ffmpeg + tty bandwidth and reproduce the
//      ~50% idle CPU we just fixed.
//   4. Look-ahead range at PriAhead — thumbs only.
//
// Pool dedup means re-issuing every render is cheap.
func (a *App) scheduleVisibleAndAhead(startRow, visibleRows, totalRows, bucket, cellCols, cellRows int) {
	if a.pool == nil {
		return
	}
	visStart := startRow * a.gridCols
	visEnd := (startRow + visibleRows) * a.gridCols
	if visStart < 0 {
		visStart = 0
	}
	if visEnd > len(a.files) {
		visEnd = len(a.files)
	}

	rng := visibleRows * 2
	ahdStart := (startRow - rng) * a.gridCols
	ahdEnd := (startRow + visibleRows + rng) * a.gridCols
	if ahdStart < 0 {
		ahdStart = 0
	}
	if ahdEnd > len(a.files) {
		ahdEnd = len(a.files)
	}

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
	if a.inlineHDEnabled() {
		b.WriteString(hd.KittyDeletePlacements())
		a.emittedLayout = ""
		a.emittedCells = nil
		a.animState = nil
	}
	a.renderBackdrop(b)

	hint := hk("ENTR") + dimStyle(" open   ") +
		hk("UP") + dimStyle("/") + hk("DN") + dimStyle(" navigate   ") +
		hk("x") + dimStyle(" remove   ") +
		hk("X") + dimStyle(" clear   ") +
		hk("F3") + dimStyle(" new path   ") +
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
		lines = append(lines, dimStyle("Press ")+hk("F3")+dimStyle(" to enter a path."))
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
	if a.inlineHDEnabled() {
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

func (a *App) renderOverlay(b *strings.Builder) {
	// Don't re-render the underlying grid here: re-emitting the kitty
	// images would push them on top of the overlay card (they live in
	// kitty's image layer, above plain text). Hide placements and paint
	// only a minimal backdrop so the card is the only thing visible.
	if a.inlineHDEnabled() {
		b.WriteString(hd.KittyDeletePlacements())
		// The next browse-mode render needs to re-place cells from
		// scratch, so reset the per-cell tracking.
		a.emittedLayout = ""
		a.emittedCells = nil
		a.animState = nil
	}
	a.renderBackdrop(b)

	rows := shortcutTable()
	cardW := 0
	for _, r := range rows {
		w := len(r[0]) + 4 + len(r[1]) + 4
		if w > cardW {
			cardW = w
		}
	}
	if cardW > a.cols-4 {
		cardW = a.cols - 4
	}
	cardH := len(rows) + 4

	startY := (a.rows - cardH) / 2
	if startY < 1 {
		startY = 1
	}
	startX := (a.cols - cardW) / 2
	if startX < 1 {
		startX = 1
	}

	border := accent(strings.Repeat("═", cardW-2))
	b.WriteString(term.MoveTo(startY, startX))
	b.WriteString(accent("╔") + border + accent("╗"))
	b.WriteString(term.MoveTo(startY+1, startX))
	b.WriteString(accent("║") + " " + accentB("SHORTCUTS") + strings.Repeat(" ", cardW-3-len("SHORTCUTS")) + accent("║"))
	for i, r := range rows {
		b.WriteString(term.MoveTo(startY+2+i, startX))
		line := fmt.Sprintf(" %s  %s", hk(r[0]), dimStyle(r[1]))
		line = term.PadRight(line, cardW-2)
		b.WriteString(accent("║") + line + accent("║"))
	}
	b.WriteString(term.MoveTo(startY+cardH-2, startX))
	b.WriteString(accent("║") + term.PadRight(" "+dimStyle("any key to close"), cardW-2) + accent("║"))
	b.WriteString(term.MoveTo(startY+cardH-1, startX))
	b.WriteString(accent("╚") + border + accent("╝"))
}

func (a *App) renderConfirmDelete(b *strings.Builder) {
	if a.deletePermanent {
		a.writeLineAt(b, 2, errStyle(bold("[!! PERMANENT DELETE !!] confirm?")))
	} else {
		a.writeLineAt(b, 2, accentB("MOVE TO TRASH?"))
	}
	a.writeLineAt(b, 4, "  "+dimStyle(a.deleteTarget))
	if a.deletePermanent {
		a.writeLineAt(b, 6, errStyle("this cannot be undone"))
	}
	a.writeLineAt(b, 8,
		hk("ENTR")+dimStyle(" confirm   ")+
			hk("ESC")+dimStyle(" cancel"),
	)
}

func (a *App) renderHDPreview(b *strings.Builder) {
	// Drop any prior kitty image from the canvas; sixel/iTerm don't need
	// this since their pixels live in or scroll with the cell buffer.
	// This is a real data wipe (d=A) — the preview transmits large
	// images each frame that must not accumulate — so the grid's
	// residency tracking is void afterwards.
	if a.hdProtocol == hd.ProtoKitty.String() {
		b.WriteString(hd.KittyDeleteAll())
		a.sentImages = nil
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
		a.writeLineAt(b, a.rows-2, hk("ESC")+dimStyle("/")+hk("F8")+dimStyle("/")+hk("ENTR")+dimStyle(" close"))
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
		hk("ESC")+dimStyle("/")+hk("F8")+dimStyle("/")+hk("ENTR")+dimStyle(" close   ")+
			hk("LFT")+dimStyle("/")+hk("RGT")+dimStyle(" prev/next"),
	)
}

// emitImage writes the inline-image escape sequence into b using the
// detected protocol. cellCols/cellRows constrain only kitty placements.
func (a *App) emitImage(b *strings.Builder, img image.Image, cellCols, cellRows uint32) error {
	proto, _ := a.detectProtocol()
	return hd.Render(b, img, proto, cellCols, cellRows)
}

func padKey(s string, n int) string {
	if len(s) >= n {
		return s
	}
	return s + strings.Repeat(" ", n-len(s))
}

func shortcutTable() [][2]string {
	return [][2]string{
		{"ENTR", "Open selected file"},
		{"TAB", "Toggle list / grid view"},
		{"DEL", "Move selected file to trash (with confirm)"},
		{"S+DEL", "Permanently delete file (with confirm)"},
		{"F1", "Toggle this overlay"},
		{"F2", "Grid zoom OUT (smaller cells)"},
		{"F3", "Open a different directory"},
		{"F4", "Re-enter the filter prompt"},
		{"/", "Re-enter the filter prompt (same as F4)"},
		{"F5", "Rescan directory"},
		{"F6", "Toggle GIF generation on / off"},
		{"F7", "Show directory history"},
		{"F8", "HD preview of selection"},
		{"F9", "Open a random file"},
		{"F10", "Shuffle file list"},
		{"F11", "Cycle sort: name/modified asc/desc"},
		{"F12", "Grid zoom IN (bigger cells)"},
		{"S+L/R", "Decrease / increase grid columns"},
		{"S+U/D", "Decrease / increase grid rows"},
		{"ESC", "Back to filter / close modal"},
		{"^C", "Quit (always works, even on a stuck UI)"},
	}
}

