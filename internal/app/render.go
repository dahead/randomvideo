package app

import (
	"fmt"
	"strings"
	"time"

	"randomvideo/internal/genqueue"
	"randomvideo/internal/hd"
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
