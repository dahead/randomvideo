package app

import (
	"fmt"
	"image"
	"strings"

	"randomvideo/internal/config"
	"randomvideo/internal/genqueue"
	"randomvideo/internal/hd"
	"randomvideo/internal/term"
)

// ANSI styling helpers used across the renderer. Kept inline to avoid an
// extra abstraction layer; lipgloss is dropped to stay zero-dep beyond the
// raw terminal byte stream.
const (
	styleBold   = "\x1b[1m"
	styleDim    = "\x1b[2m"
	styleItalic = "\x1b[3m"
	styleReset  = term.Reset
)

func accent(s string) string  { return "\x1b[38;5;170m" + s + styleReset }
func accentB(s string) string { return styleBold + "\x1b[38;5;170m" + s + styleReset }
func errStyle(s string) string {
	return "\x1b[38;5;196m" + s + styleReset
}
func dimStyle(s string) string { return styleDim + s + styleReset }
func bold(s string) string     { return styleBold + s + styleReset }

// render builds the current frame and writes it to the terminal in one shot.
func (a *App) render() {
	if a.mode != modeGrid {
		a.gridImageKey = ""
	}

	var b strings.Builder
	b.WriteString(term.CursorHide)
	b.WriteString(term.MoveTo(1, 1))
	b.WriteString(term.ClearScreen)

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
	case modeHelp:
		a.renderHelp(&b)
	case modeOverlay:
		a.renderOverlay(&b)
	case modeConfirmDelete:
		a.renderConfirmDelete(&b)
	case modeHDPreview:
		a.renderHDPreview(&b)
	}

	a.t.WriteString(b.String())
}

// writeLineAt positions the cursor at (row, 1) and writes a single line,
// padded/truncated to the terminal width.
func (a *App) writeLineAt(b *strings.Builder, row int, s string) {
	b.WriteString(term.MoveTo(row, 1))
	b.WriteString(term.PadRight(s, a.cols))
}

func (a *App) renderSearch(b *strings.Builder) {
	a.renderBackdrop(b)

	hint := dimStyle("Enter") + " search   " +
		dimStyle("/") + " dir   " +
		dimStyle("F7") + " history   " +
		dimStyle("?") + " help   " +
		dimStyle("Esc") + " quit"

	inner := a.cardInnerWidth()
	input := renderInputLine(a.searchInput, a.searchCursorPos, inner-1)
	lines := []string{
		dimStyle("Filter (empty = show all)"),
		input,
	}
	if a.errorMessage != "" {
		lines = append(lines, errStyle(summarizeError(a.errorMessage)))
	}
	a.drawCenteredCard(b, "Filter", lines, hint, inner)
}

func (a *App) renderList(b *strings.Builder) {
	header := fmt.Sprintf("%s  %s  sort:%s",
		bold("List"),
		fmt.Sprintf("[%d/%d]", a.cursor+1, max(len(a.files), 0)),
		accent(sortLabel(a.sortMode)),
	)
	if a.loading {
		header += "  " + dimStyle(fmt.Sprintf("scanning %s ... %d found", a.rootPath, len(a.files)))
	}
	a.writeLineAt(b, 1, header)
	a.writeLineAt(b, 2, dimStyle(a.rootPath))

	visible := a.listVisibleRows()
	startRow := 4
	for i := 0; i < visible; i++ {
		idx := a.listOffset + i
		if idx >= len(a.files) {
			a.writeLineAt(b, startRow+i, "")
			continue
		}
		f := a.files[idx]
		marker := "  "
		row := f.Title
		if idx == a.cursor {
			marker = accent("> ")
			row = accentB(f.Title)
		}
		modStr := ""
		if !f.ModTime.IsZero() {
			modStr = "  " + dimStyle(f.ModTime.Format("2006-01-02 15:04"))
		}
		a.writeLineAt(b, startRow+i, marker+row+modStr)
	}

	a.writeLineAt(b, a.rows-1, listFooterHint())
	if a.errorMessage != "" {
		a.writeLineAt(b, a.rows, errStyle(summarizeError(a.errorMessage)))
	}
}

func listFooterHint() string {
	return dimStyle("Enter") + ":open  " +
		dimStyle("R") + ":random  " +
		dimStyle("S") + ":shuffle  " +
		dimStyle("O") + ":sort  " +
		dimStyle("H") + ":HD  " +
		dimStyle("[/]") + ":zoom  " +
		dimStyle("Del") + ":trash  " +
		dimStyle("Tab") + ":grid  " +
		dimStyle("F5") + ":rescan  " +
		dimStyle("F6") + ":filemgr  " +
		dimStyle("F7") + ":history  " +
		dimStyle("/") + ":dir  " +
		dimStyle("i") + ":overlay  " +
		dimStyle("?") + ":help  " +
		dimStyle("Esc") + ":search"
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
	rows := (a.rows - 4) / rowH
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

	a.writeLineAt(b, a.rows-1, listFooterHint())
	if a.errorMessage != "" {
		a.writeLineAt(b, a.rows, errStyle(summarizeError(a.errorMessage)))
	}
}

// renderGridHD draws the grid with inline kitty graphics. Each cell shows a
// thumbnail above its filename label; cells are sized so the grid fits the
// current terminal viewport, and the thumbnail bucket is picked from the
// terminal's per-cell pixel size so images stay sharp without wasting cache.
func (a *App) renderGridHD(b *strings.Builder) {
	a.writeGridHeader(b)

	const labelRows = 1
	const gapRows = 1
	imgRows := a.gridZoom
	if imgRows < 1 {
		imgRows = config.DefaultGridZoom
	}
	cellRowH := imgRows + labelRows + gapRows

	rows := (a.rows - 4) / cellRowH
	if rows < 1 {
		rows = 1
		imgRows = a.rows - 4 - labelRows - gapRows
		if imgRows < 1 {
			imgRows = 1
		}
		cellRowH = imgRows + labelRows + gapRows
	}

	cellW := a.cols / a.gridCols
	if cellW < 6 {
		cellW = 6
	}

	cursorRow := a.cursor / a.gridCols
	totalRows := (len(a.files) + a.gridCols - 1) / a.gridCols
	startRow := scrollStart(cursorRow, totalRows, rows)

	bucket := config.PickThumbBucket((cellW - 1) * a.cellPxW)
	a.scheduleVisibleAndAhead(startRow, rows, totalRows, bucket, cellW-1, imgRows)

	// While a scan is streaming results in, suppress all kitty image
	// emission and only paint the label rows. This keeps the TTY write
	// volume tiny so the loop never blocks on terminal backpressure and
	// the input pump stays drained. Once loading flips false (in
	// handleScanComplete), the next render emits the full image set.
	if a.loading {
		a.gridImageKey = ""
	}

	// Cheap re-emit guard: only retransmit images when the visible-set
	// layout changes OR a brand-new encoded image is sitting in the cache.
	// Cursor movement inside a stable layout just refreshes labels, which
	// is essentially free. len(a.files) is intentionally NOT part of the
	// key — the scan appends to the tail, the visible window stays
	// addressable by (startRow, rows) without invalidating.
	if seq := a.imgReadySeq.Load(); seq != a.imgReadySeen {
		a.imgReadySeen = seq
		a.gridImageKey = ""
	}
	layoutKey := fmt.Sprintf("%d|%d|%d|%d|%d|%d|%d|%d|%d",
		a.filesVersion, startRow, rows, a.gridCols, cellW, imgRows, cellRowH, a.cols, bucket)
	emitImages := !a.loading && a.gridImageKey != layoutKey
	if emitImages {
		b.WriteString(hd.KittyDeleteAll())
		a.gridImageKey = layoutKey
	}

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

			if emitImages {
				seq := ""
				if a.isVideo(f.Path) {
					seq = a.pool.KittyAnim(f.Path, bucket, uint32(cellW-1), uint32(imgRows))
				}
				if seq == "" {
					seq = a.pool.KittyTile(f.Path, bucket, uint32(cellW-1), uint32(imgRows))
				}
				if seq != "" {
					b.WriteString(term.MoveTo(cellY, cellX))
					b.WriteString(seq)
				}
			}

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

	a.writeLineAt(b, a.rows-1, listFooterHint())
	if a.errorMessage != "" {
		a.writeLineAt(b, a.rows, errStyle(summarizeError(a.errorMessage)))
	}
}

func (a *App) writeGridHeader(b *strings.Builder) {
	header := fmt.Sprintf("%s %dx  [%d/%d]  sort:%s",
		bold("Grid"), a.gridCols, a.cursor+1, max(len(a.files), 0),
		accent(sortLabel(a.sortMode)),
	)
	if a.inlineHDEnabled() {
		header += "  " + dimStyle("kitty inline")
	}
	if a.loading {
		header += "  " + dimStyle(fmt.Sprintf("scanning ... %d found", len(a.files)))
	}
	a.writeLineAt(b, 1, header)
	a.writeLineAt(b, 2, dimStyle(a.rootPath))
}

// scheduleVisibleAndAhead asks the generator pool to produce thumbnails for
// the visible grid range plus two pages of look-ahead in either direction,
// at the given bucket width, and to pre-encode the kitty escape strings for
// the same range so that nothing heavy runs on the UI goroutine when those
// cells scroll into view. Pool deduplicates requests, so calling this every
// render is cheap.
func (a *App) scheduleVisibleAndAhead(startRow, visibleRows, totalRows, bucket, cellCols, cellRows int) {
	if a.pool == nil {
		return
	}
	rng := visibleRows * 2
	from := (startRow - rng) * a.gridCols
	to := (startRow + visibleRows + rng) * a.gridCols
	if from < 0 {
		from = 0
	}
	if to > len(a.files) {
		to = len(a.files)
	}
	cc := uint32(cellCols)
	cr := uint32(cellRows)
	for i := from; i < to; i++ {
		p := a.files[i].Path
		a.pool.Request(p, genqueue.KindThumb, bucket)
		// KittyTile/KittyAnim double as schedule-on-miss for the encode
		// stage; the returned string is unused here, the renderer reads
		// the cache directly when it draws the visible window.
		_ = a.pool.KittyTile(p, bucket, cc, cr)
		if a.isVideo(p) {
			a.pool.Request(p, genqueue.KindGif, bucket)
			_ = a.pool.KittyAnim(p, bucket, cc, cr)
		}
	}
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
	switch a.prevMode {
	case modeList:
		a.renderList(b)
	case modeGrid:
		a.renderGrid(b)
	default:
		a.renderBackdrop(b)
	}

	hint := dimStyle("Enter") + " open   " +
		dimStyle("Up/Down") + " navigate   " +
		dimStyle("/") + " new path   " +
		dimStyle("Esc") + " back"

	inner := a.cardInnerWidth()
	lines := make([]string, 0, len(a.historyDirs)+2)
	if len(a.historyDirs) == 0 {
		lines = append(lines, dimStyle("No directories yet."))
	} else {
		lines = append(lines, dimStyle("Pick a directory:"))
		for i, dir := range a.historyDirs {
			row := "  " + shorten(dir, inner-3)
			if i == a.historyCursor {
				row = accent("> ") + accentB(shorten(dir, inner-3))
			}
			lines = append(lines, row)
		}
	}
	if a.errorMessage != "" {
		lines = append(lines, errStyle(summarizeError(a.errorMessage)))
	}
	a.drawCenteredCard(b, "Recent directories", lines, hint, inner)
}

func (a *App) renderDirInput(b *strings.Builder) {
	switch a.prevMode {
	case modeList:
		a.renderList(b)
	case modeGrid:
		a.renderGrid(b)
	default:
		a.renderBackdrop(b)
	}

	hint := dimStyle("Enter") + " confirm   " + dimStyle("Esc") + " cancel"

	inner := a.cardInnerWidth()
	input := renderInputLine(a.dirInputValue, a.dirInputCursor, inner-1)
	lines := []string{
		dimStyle("Path (absolute or relative)"),
		input,
	}
	a.drawCenteredCard(b, "Open directory", lines, hint, inner)
}

// renderBackdrop paints a minimal background (title + current root path) so
// modal popups don't sit on a fully empty screen when no list/grid mode is
// underneath.
func (a *App) renderBackdrop(b *strings.Builder) {
	a.writeLineAt(b, 1, bold("randomvideo")+"  "+dimStyle(a.rootPath))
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
		out.WriteString("\x1b[7m \x1b[27m")
	}

	cur := term.VisibleWidth(out.String())
	if cur < maxW {
		out.WriteString(strings.Repeat(" ", maxW-cur))
	}
	return out.String()
}

// drawCenteredCard renders a bordered popup centered on the screen with a
// title bar, body lines, and a hint footer. innerW is the content width
// (excluding the two border columns); callers should size lines to that
// width when they need exact padding.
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

	border := strings.Repeat("─", innerW)
	sep := accent("├") + accent(border) + accent("┤")
	bar := accent("│")

	b.WriteString(term.MoveTo(startY, startX))
	b.WriteString(accent("┌") + accent(border) + accent("┐"))

	b.WriteString(term.MoveTo(startY+1, startX))
	b.WriteString(bar + term.PadRight(" "+bold(title), innerW) + bar)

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
	b.WriteString(accent("└") + accent(border) + accent("┘"))
}

func (a *App) renderHelp(b *strings.Builder) {
	a.writeLineAt(b, 1, bold("Keyboard shortcuts"))
	rows := shortcutTable()
	for i, r := range rows {
		a.writeLineAt(b, 3+i, fmt.Sprintf("  %s  %s", accentB(padKey(r[0], 14)), r[1]))
	}
	a.writeLineAt(b, a.rows-1, dimStyle("Press any key to close."))
}

func (a *App) renderOverlay(b *strings.Builder) {
	switch a.prevMode {
	case modeGrid:
		a.renderGrid(b)
	default:
		a.renderList(b)
	}

	rows := shortcutTable()
	cardW := 0
	for _, r := range rows {
		w := len(r[0]) + 2 + len(r[1]) + 4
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

	border := accent(strings.Repeat("─", cardW-2))
	b.WriteString(term.MoveTo(startY, startX))
	b.WriteString(accent("┌") + border + accent("┐"))
	b.WriteString(term.MoveTo(startY+1, startX))
	b.WriteString(accent("│") + " " + bold("Shortcuts") + strings.Repeat(" ", cardW-3-len("Shortcuts")) + accent("│"))
	for i, r := range rows {
		b.WriteString(term.MoveTo(startY+2+i, startX))
		line := fmt.Sprintf(" %s %s", accentB(padKey(r[0], 13)), r[1])
		line = term.PadRight(line, cardW-2)
		b.WriteString(accent("│") + line + accent("│"))
	}
	b.WriteString(term.MoveTo(startY+cardH-2, startX))
	b.WriteString(accent("│") + term.PadRight(" "+dimStyle("any key to close"), cardW-2) + accent("│"))
	b.WriteString(term.MoveTo(startY+cardH-1, startX))
	b.WriteString(accent("└") + border + accent("┘"))
}

func (a *App) renderConfirmDelete(b *strings.Builder) {
	if a.deletePermanent {
		a.writeLineAt(b, 2, errStyle(bold("Permanently delete this file?")))
	} else {
		a.writeLineAt(b, 2, bold("Move this file to trash?"))
	}
	a.writeLineAt(b, 4, "  "+a.deleteTarget)
	if a.deletePermanent {
		a.writeLineAt(b, 6, errStyle("This cannot be undone."))
	}
	a.writeLineAt(b, 8,
		accentB("Y")+"/"+accentB("Enter")+": confirm   "+
			accentB("N")+"/"+accentB("Esc")+": cancel",
	)
}

func (a *App) renderHDPreview(b *strings.Builder) {
	// Drop any prior kitty image from the canvas; sixel/iTerm don't need
	// this since their pixels live in or scroll with the cell buffer.
	if a.hdProtocol == hd.ProtoKitty.String() {
		b.WriteString(hd.KittyDeleteAll())
	}
	title := bold("HD preview") + dimStyle("  ["+a.hdProtocol+"]")
	a.writeLineAt(b, 1, title)
	if a.cursor >= 0 && a.cursor < len(a.files) {
		a.writeLineAt(b, 2, dimStyle(fmt.Sprintf("[%d/%d] ", a.cursor+1, len(a.files)))+a.files[a.cursor].Title)
	}

	if a.hdError != "" {
		a.writeLineAt(b, 4, errStyle(a.hdError))
		a.writeLineAt(b, 6, dimStyle("Open this directory in kitty, ghostty, wezterm, foot,"))
		a.writeLineAt(b, 7, dimStyle("Konsole 25.04+, or any terminal with sixel support."))
		a.writeLineAt(b, a.rows-1, dimStyle("Esc/H/Enter")+": close")
		return
	}

	img, err := a.hdImage()
	if err != nil {
		a.writeLineAt(b, 4, errStyle("preview failed: "+err.Error()))
		a.writeLineAt(b, a.rows-1, dimStyle("Esc/H/Enter")+": close   "+dimStyle("Left/Right")+": prev/next")
		return
	}
	if img == nil {
		a.writeLineAt(b, 4, dimStyle("preparing preview ..."))
		a.writeLineAt(b, a.rows-1, dimStyle("Esc/H/Enter")+": close   "+dimStyle("Left/Right")+": prev/next")
		return
	}

	// Reserve top 3 rows for status, bottom 1 row for hint.
	imgTopRow := 4
	imgRows := uint32(a.rows - imgTopRow - 1)
	imgCols := uint32(a.cols)

	// Move to image position and emit image escape sequence.
	b.WriteString(term.MoveTo(imgTopRow, 1))
	if err := a.emitImage(b, img, imgCols, imgRows); err != nil {
		a.writeLineAt(b, 4, errStyle("emit failed: "+err.Error()))
	}

	a.writeLineAt(b, a.rows-1,
		dimStyle("Esc/H/Enter")+": close   "+
			dimStyle("Left/Right")+": prev/next",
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
		{"Enter", "Open selected file"},
		{"R", "Open a random file"},
		{"S", "Shuffle file list"},
		{"O", "Cycle sort: name/modified asc/desc"},
		{"H", "HD preview of selection"},
		{"Tab", "Toggle list / grid view"},
		{"-/=", "Decrease / increase grid columns"},
		{"[/]", "Zoom out / in (cell row height)"},
		{"Del", "Move selected file to trash (with confirm)"},
		{"Shift+Del", "Permanently delete file (with confirm)"},
		{"F5", "Rescan directory"},
		{"F6", "Open file manager at selection"},
		{"F7", "Show directory history"},
		{"/", "Open a different directory"},
		{"i", "Toggle this overlay"},
		{"?", "Full help screen"},
		{"Esc", "Back to search / close mode"},
		{"Ctrl+C", "Quit"},
	}
}
