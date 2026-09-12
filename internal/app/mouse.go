package app

import "randomvideo/internal/term"

// handleMouse turns mouse events into navigation. Wheel events advance the
// cursor by exactly one item per tick.
func (a *App) handleMouse(e term.MouseEvent) {
	if e.Action != "press" {
		return
	}
	switch e.Button {
	case "wheel-up":
		a.wheelUp()
	case "wheel-down":
		a.wheelDown()
	}
}

func (a *App) wheelUp() {
	if a.mode == modeOverlay {
		if a.overlayScroll > 0 {
			a.overlayScroll--
		}
		return
	}
	if a.mode == modeList {
		if a.cursor > 0 {
			a.cursor--
			a.adjustListOffset()
		}
		return
	}
	if a.mode == modeGrid {
		switch {
		case a.cursor >= a.gridCols:
			a.cursor -= a.gridCols
		case a.cursor > 0:
			a.cursor--
		}
		return
	}
	if a.mode == modeHistory && a.historyCursor > 0 {
		a.historyCursor--
	}
}

func (a *App) wheelDown() {
	if a.mode == modeOverlay {
		// The renderer clamps to the real maximum, which depends on
		// the card height it just computed.
		a.overlayScroll++
		return
	}
	if a.mode == modeList {
		if a.cursor < len(a.files)-1 {
			a.cursor++
			a.adjustListOffset()
		}
		return
	}
	if a.mode == modeGrid {
		switch {
		case a.cursor+a.gridCols < len(a.files):
			a.cursor += a.gridCols
		case a.cursor < len(a.files)-1:
			a.cursor++
		}
		return
	}
	if a.mode == modeHistory && a.historyCursor < len(a.historyDirs)-1 {
		a.historyCursor++
	}
}
