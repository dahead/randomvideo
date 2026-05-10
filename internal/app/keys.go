package app

import (
	"strings"

	"randomvideo/internal/config"
	"randomvideo/internal/logger"
	"randomvideo/internal/term"
)

// handleKey dispatches a single KeyEvent to the active mode. Returns true if
// the event should terminate the app.
//
// Note: Ctrl+C is *not* handled here. ISIG is re-enabled in term.Init so
// the kernel turns ^C into a real SIGINT, which the signal handler in
// app.Run translates into a clean t.Restore + os.Exit(130). That stays
// reliable even if this loop is blocked on TTY back-pressure or a slow
// renderer.
func (a *App) handleKey(e term.KeyEvent) bool {
	switch a.mode {
	case modeOverlay:
		a.mode = a.prevMode
		return false
	case modeHDPreview:
		return a.handleHDPreviewKey(e)
	case modeConfirmDelete:
		return a.handleConfirmDeleteKey(e)
	case modeHistory:
		return a.handleHistoryKey(e)
	case modeDirInput:
		return a.handleDirInputKey(e)
	case modeSearch:
		return a.handleSearchKey(e)
	case modeList, modeGrid:
		return a.handleBrowseKey(e)
	}
	return false
}

func (a *App) handleSearchKey(e term.KeyEvent) bool {
	switch e.Key {
	case "esc":
		if a.prevMode == modeList || a.prevMode == modeGrid {
			a.mode = a.prevMode
			a.searchInput = ""
			a.searchCursorPos = 0
			return false
		}
		return true
	case "enter":
		text := strings.TrimSpace(a.searchInput)
		a.searchInput = ""
		a.searchCursorPos = 0
		a.mode = modeGrid
		a.startScan(text)
		return false
	case "backspace":
		if a.searchCursorPos > 0 {
			r := []rune(a.searchInput)
			a.searchInput = string(r[:a.searchCursorPos-1]) + string(r[a.searchCursorPos:])
			a.searchCursorPos--
		}
		return false
	case "left":
		if a.searchCursorPos > 0 {
			a.searchCursorPos--
		}
		return false
	case "right":
		if a.searchCursorPos < len([]rune(a.searchInput)) {
			a.searchCursorPos++
		}
		return false
	case "f3":
		a.prevMode = a.mode
		a.mode = modeDirInput
		a.dirInputValue = ""
		a.dirInputCursor = 0
		return false
	case "f7":
		a.openHistory()
		return false
	}
	if e.Rune != 0 && e.Rune >= 0x20 {
		r := []rune(a.searchInput)
		r = append(r[:a.searchCursorPos], append([]rune{e.Rune}, r[a.searchCursorPos:]...)...)
		a.searchInput = string(r)
		a.searchCursorPos++
	}
	return false
}

func (a *App) handleDirInputKey(e term.KeyEvent) bool {
	switch e.Key {
	case "esc":
		a.dirInputValue = ""
		a.dirInputCursor = 0
		if a.initialPicker {
			return true
		}
		a.mode = a.prevMode
		return false
	case "f7":
		dirs := config.LoadLastDirs()
		if len(dirs) == 0 {
			a.reportError("no history yet")
			return false
		}
		a.dirInputValue = ""
		a.dirInputCursor = 0
		a.historyDirs = dirs
		a.historyCursor = 0
		a.mode = modeHistory
		return false
	case "enter":
		val := strings.TrimSpace(a.dirInputValue)
		a.dirInputValue = ""
		a.dirInputCursor = 0
		if val == "" {
			if a.initialPicker {
				return false
			}
			a.mode = a.prevMode
			return false
		}
		a.switchDir(val)
		return false
	case "backspace":
		if a.dirInputCursor > 0 {
			r := []rune(a.dirInputValue)
			a.dirInputValue = string(r[:a.dirInputCursor-1]) + string(r[a.dirInputCursor:])
			a.dirInputCursor--
		}
		return false
	case "left":
		if a.dirInputCursor > 0 {
			a.dirInputCursor--
		}
		return false
	case "right":
		if a.dirInputCursor < len([]rune(a.dirInputValue)) {
			a.dirInputCursor++
		}
		return false
	}
	if e.Rune != 0 && e.Rune >= 0x20 {
		r := []rune(a.dirInputValue)
		r = append(r[:a.dirInputCursor], append([]rune{e.Rune}, r[a.dirInputCursor:]...)...)
		a.dirInputValue = string(r)
		a.dirInputCursor++
	}
	return false
}

func (a *App) handleHistoryKey(e term.KeyEvent) bool {
	switch e.Key {
	case "esc":
		if a.initialPicker {
			a.mode = modeDirInput
			a.dirInputValue = ""
			a.dirInputCursor = 0
			return false
		}
		a.mode = a.prevMode
		return false
	case "f3":
		a.mode = modeDirInput
		a.dirInputValue = ""
		a.dirInputCursor = 0
		return false
	case "up":
		if a.historyCursor > 0 {
			a.historyCursor--
		}
		return false
	case "down":
		if a.historyCursor < len(a.historyDirs)-1 {
			a.historyCursor++
		}
		return false
	case "enter":
		a.chooseHistory()
		return false
	}
	return false
}

func (a *App) handleConfirmDeleteKey(e term.KeyEvent) bool {
	switch e.Key {
	case "enter":
		a.performDelete()
		return false
	case "esc":
		a.deleteTarget = ""
		a.deletePermanent = false
		a.mode = a.prevMode
		return false
	}
	return false
}

func (a *App) handleHDPreviewKey(e term.KeyEvent) bool {
	switch e.Key {
	case "esc", "f8", "enter":
		a.exitHDPreview()
		return false
	case "left":
		if a.cursor > 0 {
			a.cursor--
			a.refreshHDPreview()
		}
		return false
	case "right":
		if a.cursor < len(a.files)-1 {
			a.cursor++
			a.refreshHDPreview()
		}
		return false
	}
	return false
}

func (a *App) handleBrowseKey(e term.KeyEvent) bool {
	// All shortcuts are F-keys, modifier-arrows or Enter/Esc/Tab/Del.
	// Plain letters and symbols deliberately do nothing here so future
	// filter/path inputs can stay free.
	switch e.Key {
	case "f1":
		a.prevMode = a.mode
		a.mode = modeOverlay
		return false
	case "f2":
		a.gridZoomOut()
		return false
	case "f12":
		a.gridZoomIn()
		return false
	case "f3":
		a.prevMode = a.mode
		a.mode = modeDirInput
		a.dirInputValue = ""
		a.dirInputCursor = 0
		return false
	case "f4":
		a.cancelScan()
		a.loading = false
		a.prevMode = a.mode
		a.mode = modeSearch
		a.searchInput = ""
		a.searchCursorPos = 0
		return false
	case "f5":
		a.searchInput = ""
		a.searchCursorPos = 0
		a.startScan("")
		return false
	case "f6":
		a.toggleGifEnabled()
		return false
	case "f7":
		a.openHistory()
		return false
	case "f8":
		a.enterHDPreview()
		return false
	case "f9":
		a.openRandom()
		return false
	case "f10":
		a.shuffle()
		return false
	case "f11":
		a.sortMode = nextSortMode(a.sortMode)
		a.applySort()
		return false
	case "esc":
		a.cancelScan()
		a.loading = false
		a.prevMode = a.mode
		a.mode = modeSearch
		a.searchInput = ""
		a.searchCursorPos = 0
		return false
	case "tab":
		if a.mode == modeList {
			a.mode = modeGrid
		} else {
			a.mode = modeList
		}
		a.adjustListOffset()
		return false
	case "enter":
		a.openSelected()
		return false
	case "delete":
		a.requestDelete(false)
		return false
	case "shift+delete":
		a.requestDelete(true)
		return false
	// Asymmetric controls — change one dimension at a time. Shift+arrow
	// is safe across kitty/ghostty/wezterm: those terminals do NOT
	// rebind Shift+Arrow as a built-in shortcut, and the SGR-modifier
	// CSI sequence reaches the parser as "shift+left" etc.
	case "shift+left":
		a.gridDecrCols()
		return false
	case "shift+right":
		a.gridIncrCols()
		return false
	case "shift+up":
		a.gridDecrRows()
		return false
	case "shift+down":
		a.gridIncrRows()
		return false
	}

	// Navigation keys.
	if a.mode == modeList {
		return a.handleListNav(e)
	}
	return a.handleGridNav(e)
}

// gridZoomIn shrinks the grid in both dimensions: cells get bigger.
// At gridCols=1, gridRows=1 a single thumbnail fills the viewport.
func (a *App) gridZoomIn() {
	changed := false
	if a.gridCols > minGridCols {
		a.gridCols--
		changed = true
	}
	if a.gridRows > minGridRows {
		a.gridRows--
		changed = true
	}
	if !changed {
		return
	}
	a.invalidateGrid()
	logger.Event("grid_zoom",
		logger.F("direction", "in"),
		logger.F("grid_cols", a.gridCols),
		logger.F("grid_rows", a.gridRows),
	)
}

// gridZoomOut widens the grid in both dimensions: cells get smaller.
func (a *App) gridZoomOut() {
	changed := false
	if a.gridCols < maxGridCols {
		a.gridCols++
		changed = true
	}
	if a.gridRows < maxGridRows {
		a.gridRows++
		changed = true
	}
	if !changed {
		return
	}
	a.invalidateGrid()
	logger.Event("grid_zoom",
		logger.F("direction", "out"),
		logger.F("grid_cols", a.gridCols),
		logger.F("grid_rows", a.gridRows),
	)
}

// gridDecrCols / gridIncrCols / gridDecrRows / gridIncrRows are the
// asymmetric, single-dimension controls bound to Shift+Arrow keys.
func (a *App) gridDecrCols() {
	if a.gridCols <= minGridCols {
		return
	}
	a.gridCols--
	a.invalidateGrid()
	logger.Event("grid_dim", logger.F("dim", "cols"), logger.F("delta", -1), logger.F("grid_cols", a.gridCols))
}

func (a *App) gridIncrCols() {
	if a.gridCols >= maxGridCols {
		return
	}
	a.gridCols++
	a.invalidateGrid()
	logger.Event("grid_dim", logger.F("dim", "cols"), logger.F("delta", +1), logger.F("grid_cols", a.gridCols))
}

func (a *App) gridDecrRows() {
	if a.gridRows <= minGridRows {
		return
	}
	a.gridRows--
	a.invalidateGrid()
	logger.Event("grid_dim", logger.F("dim", "rows"), logger.F("delta", -1), logger.F("grid_rows", a.gridRows))
}

func (a *App) gridIncrRows() {
	if a.gridRows >= maxGridRows {
		return
	}
	a.gridRows++
	a.invalidateGrid()
	logger.Event("grid_dim", logger.F("dim", "rows"), logger.F("delta", +1), logger.F("grid_rows", a.gridRows))
}

// toggleGifEnabled flips cfg.GifEnabled in-memory (not persisted unless
// the user does so via config) and forces a layout reset so the grid
// re-paints with or without anim layer.
func (a *App) toggleGifEnabled() {
	a.cfg.GifEnabled = !a.cfg.GifEnabled
	a.emittedLayout = ""
	a.emittedCells = nil
	logger.Event("gif_enabled_toggled", logger.F("enabled", a.cfg.GifEnabled))
}

func (a *App) handleListNav(e term.KeyEvent) bool {
	switch e.Key {
	case "up":
		if a.cursor > 0 {
			a.cursor--
			a.adjustListOffset()
		}
	case "down":
		if a.cursor < len(a.files)-1 {
			a.cursor++
			a.adjustListOffset()
		}
	case "pgup":
		v := a.listVisibleRows()
		a.cursor -= v
		if a.cursor < 0 {
			a.cursor = 0
		}
		a.adjustListOffset()
	case "pgdn":
		v := a.listVisibleRows()
		a.cursor += v
		if a.cursor >= len(a.files) {
			a.cursor = len(a.files) - 1
		}
		a.adjustListOffset()
	case "home":
		a.cursor = 0
		a.adjustListOffset()
	case "end":
		a.cursor = len(a.files) - 1
		a.adjustListOffset()
	}
	return false
}

func (a *App) handleGridNav(e term.KeyEvent) bool {
	switch e.Key {
	case "up":
		if a.cursor >= a.gridCols {
			a.cursor -= a.gridCols
		}
	case "down":
		if a.cursor+a.gridCols < len(a.files) {
			a.cursor += a.gridCols
		}
	case "left":
		if a.cursor > 0 {
			a.cursor--
		}
	case "right":
		if a.cursor < len(a.files)-1 {
			a.cursor++
		}
	case "pgup":
		page := a.gridPageStep()
		a.cursor -= page
		if a.cursor < 0 {
			a.cursor = 0
		}
	case "pgdn":
		page := a.gridPageStep()
		a.cursor += page
		if a.cursor >= len(a.files) {
			a.cursor = len(a.files) - 1
		}
	case "home":
		a.cursor = 0
	case "end":
		a.cursor = len(a.files) - 1
	}
	return false
}

// gridPageStep returns how many list-indices a single PgUp/PgDn jumps
// in the grid. Equivalent to one screenful of cells based on the current
// zoom and column count; falls back to a sensible minimum so a tiny
// terminal still scrolls.
func (a *App) gridPageStep() int {
	rowH := a.gridZoom + 2 // image rows + label + gap
	if rowH < 3 {
		rowH = 3
	}
	rows := (a.rows - 4) / rowH
	if rows < 1 {
		rows = 1
	}
	step := rows * a.gridCols
	if step < a.gridCols {
		step = a.gridCols
	}
	return step
}
