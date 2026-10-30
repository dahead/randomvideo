package app

import (
	"fmt"
	"image"
	"strings"

	"randomvideo/internal/hd"
	"randomvideo/internal/term"
)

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
				row = colAccent + "\x1b[7m" + padded + "\x1b[27m" + styleReset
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
	prompt := colAccent + ">> " + styleReset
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
