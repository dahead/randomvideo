package app

import (
	"fmt"
	"strings"

	"randomvideo/internal/hd"
	"randomvideo/internal/term"
)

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
			{"v", "Choose a colour theme"},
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
