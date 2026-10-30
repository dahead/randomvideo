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
		return a.handleOverlayKey(e)
	case modeHDPreview:
		return a.handleHDPreviewKey(e)
	case modeConfirmDelete:
		return a.handleConfirmDeleteKey(e)
	case modeHistory:
		return a.handleHistoryKey(e)
	case modeRandomHistory:
		a.handleRandomHistoryKey(e.Key)
		return false
	case modeDirInput:
		return a.handleDirInputKey(e)
	case modeSearch:
		return a.handleSearchKey(e)
	case modeList, modeGrid:
		return a.handleBrowseKey(e)
	}
	return false
}

// browseMode returns the browse view to return to from a modal: the
// one the user came from, defaulting to the grid.
func (a *App) browseMode() mode {
	if a.prevMode == modeList {
		return modeList
	}
	return modeGrid
}

func (a *App) handleSearchKey(e term.KeyEvent) bool {
	switch e.Key {
	case "esc":
		// Cancel the edit and go back to browsing; the filter that was
		// active before stays active. Esc never quits — q does.
		a.searchInput = ""
		a.searchCursorPos = 0
		a.mode = a.browseMode()
		return false
	case "enter":
		text := strings.TrimSpace(a.searchInput)
		a.searchInput = ""
		a.searchCursorPos = 0
		a.mode = a.browseMode()
		// Filtering is an in-memory view over the last completed scan —
		// instant, no disk walk, no thumbnail work. Only when this
		// session has no live scan of the directory yet (first Enter,
		// or a master list that merely came from the stale disk cache)
		// does Enter trigger a real scan.
		if a.allFiles != nil && a.masterFromScan && !a.loading {
			a.applyFilter(text)
		} else {
			a.startScan(text)
		}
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
	// Pending "clear ALL? [y/N]" confirmation swallows every key:
	// y confirms, anything else cancels.
	if a.historyConfirmClear {
		a.historyConfirmClear = false
		if e.Rune == 'y' || e.Rune == 'Y' {
			if err := config.ClearLastDirs(); err != nil {
				a.reportError("clear history: %v", err)
				return false
			}
			logger.Event("history_cleared")
			a.historyDirs = nil
			a.historyCursor = 0
			a.mode = modeDirInput
			a.dirInputValue = ""
			a.dirInputCursor = 0
			a.reportError("history cleared — enter a path")
		}
		return false
	}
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
	case "o":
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
	case "delete":
		a.removeHistoryEntry()
		return false
	case "shift+delete":
		if len(a.historyDirs) > 0 {
			a.historyConfirmClear = true
		}
		return false
	}
	return false
}

// removeHistoryEntry deletes the highlighted recent-directory entry
// (no confirmation — a single entry is cheap to re-add by visiting the
// directory again). Falls through to the path-input modal when the
// last entry goes away.
func (a *App) removeHistoryEntry() {
	if a.historyCursor < 0 || a.historyCursor >= len(a.historyDirs) {
		return
	}
	removed := a.historyDirs[a.historyCursor]
	config.RemoveLastDir(removed)
	a.historyDirs = config.LoadLastDirs()
	if a.historyCursor >= len(a.historyDirs) {
		a.historyCursor = len(a.historyDirs) - 1
	}
	if a.historyCursor < 0 {
		a.historyCursor = 0
	}
	logger.Event("history_entry_removed", logger.F("dir", removed))
	if len(a.historyDirs) == 0 {
		a.mode = modeDirInput
		a.dirInputValue = ""
		a.dirInputCursor = 0
		a.reportError("history is empty now — enter a path")
	}
}

func (a *App) handleConfirmDeleteKey(e term.KeyEvent) bool {
	switch e.Key {
	case "enter", "y":
		a.performDelete()
		return false
	case "esc", "n":
		a.deleteTargets_ = nil
		a.deletePermanent = false
		a.mode = a.prevMode
		return false
	}
	return false
}

func (a *App) handleHDPreviewKey(e term.KeyEvent) bool {
	if act := previewKeys.lookup(e.Key); act == actBack || act == actFullscreen {
		a.exitHDPreview()
		return false
	}
	switch e.Key {
	case "left":
		if a.cursor > 0 {
			a.cursor--
			a.refreshHDPreview()
		}
	case "right":
		if a.cursor < len(a.files)-1 {
			a.cursor++
			a.refreshHDPreview()
		}
	}
	return false
}

// handleOverlayKey drives the shortcut card. Scrolling keys are the
// only ones that don't close it — without them the bottom of a card
// that doesn't fit the terminal would be unreachable.
func (a *App) handleOverlayKey(e term.KeyEvent) bool {
	switch e.Key {
	case "up":
		a.overlayScroll--
	case "down":
		a.overlayScroll++
	case "pgup":
		a.overlayScroll -= overlayScrollStep
	case "pgdn":
		a.overlayScroll += overlayScrollStep
	case "home":
		a.overlayScroll = 0
	case "end":
		// The renderer clamps to the real maximum, which depends on
		// the card height it just computed.
		a.overlayScroll = len(a.files) + 1<<16
	default:
		a.mode = a.prevMode
		a.overlayScroll = 0
		return false
	}
	if a.overlayScroll < 0 {
		a.overlayScroll = 0
	}
	return false
}

// handleBrowseKey dispatches list and grid mode keys through browseKeys.
// Letters are free for actions because every text field (filter, path)
// is a modal input with its own handler — nothing types into the
// browse view. Keys that map to no action are navigation keys.
func (a *App) handleBrowseKey(e term.KeyEvent) bool {
	act := browseKeys.lookup(e.Key)
	if persistedActions[act] {
		defer a.saveViewPrefs()
	}
	switch act {
	// --- app
	case actQuit:
		return true
	case actHelp:
		a.prevMode = a.mode
		a.overlayScroll = 0
		a.mode = modeOverlay
	case actToggleFooter:
		a.showFooter = !a.showFooter

	// --- view
	case actZoomIn:
		a.gridZoomIn()
	case actZoomOut:
		a.gridZoomOut()
	case actColsDecr:
		a.gridDecrCols()
	case actColsIncr:
		a.gridIncrCols()
	case actRowsDecr:
		a.gridDecrRows()
	case actRowsIncr:
		a.gridIncrRows()
	case actToggleView:
		if a.mode == modeList {
			a.mode = modeGrid
		} else {
			a.mode = modeList
		}
		a.adjustListOffset()
	case actToggleGif:
		a.toggleGifEnabled()

	// --- directory
	case actFilter:
		a.prevMode = a.mode
		a.mode = modeSearch
		a.searchInput = a.filterText
		a.searchCursorPos = len([]rune(a.searchInput))
	case actDirInput:
		a.prevMode = a.mode
		a.mode = modeDirInput
		a.dirInputValue = ""
		a.dirInputCursor = 0
	case actRecentDirs:
		a.openHistory()
	case actRescan:
		a.searchInput = ""
		a.searchCursorPos = 0
		a.startScan("")
	case actSortNameAsc, actSortNameDesc, actSortDateAsc, actSortDateDesc,
		actSortCreatedAsc, actSortCreatedDesc, actSortSizeAsc, actSortSizeDesc:
		a.sortMode = sortModeFor[act]
		a.applySort()
	case actGroupRootFirst:
		a.toggleGroupMode(groupRootFirst)
	case actGroupSubdirFirst:
		a.toggleGroupMode(groupSubdirFirst)
	case actShuffle:
		a.shuffle()

	// --- random
	case actRandom:
		a.openRandom()
	case actRandomReset:
		a.resetRandomRound("key")
	case actRandomHistory:
		a.openRandomHistory()
	case actRandomRepeat:
		a.repeatRandom()

	// --- files
	case actOpen:
		a.openSelected()
	case actFullscreen:
		a.enterHDPreview()
	case actTrash:
		a.requestDelete(false)
	case actDelete:
		a.requestDelete(true)

	case actToggleMark:
		a.toggleMark()

	case actBack:
		// Esc clears marks first, then an active filter, and otherwise
		// does nothing — quitting is q, so Esc can never drop the user
		// out of the app by accident.
		if a.clearMarks() {
			break
		}
		if a.filterText != "" {
			a.applyFilter("")
			logger.Event("filter_cleared")
		}

	default:
		if a.mode == modeList {
			return a.handleListNav(e)
		}
		return a.handleGridNav(e)
	}
	return false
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
// asymmetric, single-dimension controls bound to [ ] and { }.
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
	a.animState = nil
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

// handleGridNav implements true paged navigation: the cursor only
// moves inside the visible page. Reaching the page boundary (down
// past the last row, up past the first row, right past the last cell,
// left past the first cell) flips the page and re-positions the cursor
// at the appropriate corner of the new page. PgUp/PgDn always page-
// flip; Home/End jump to first / last page.
//
// The win is two-fold: (1) the kitty image set only changes on a
// page flip, never on intra-page cursor moves, so there's no
// re-emission flicker while navigating; (2) the renderer's
// scroll-by-row centering work disappears.
func (a *App) handleGridNav(e term.KeyEvent) bool {
	if len(a.files) == 0 {
		return false
	}
	page := a.gridPageStep() // cells per page
	if page <= 0 {
		page = a.gridCols
	}
	pageStart := (a.cursor / page) * page
	pageEnd := pageStart + page
	if pageEnd > len(a.files) {
		pageEnd = len(a.files)
	}

	switch e.Key {
	case "up":
		if a.cursor-a.gridCols >= pageStart {
			// Stay within page: just move up one row.
			a.cursor -= a.gridCols
		} else if pageStart > 0 {
			// Page-flip backward; land at the last row of the prev
			// page in the same column when possible.
			col := a.cursor % a.gridCols
			prevStart := pageStart - page
			if prevStart < 0 {
				prevStart = 0
			}
			lastRowStart := pageStart - a.gridCols
			if lastRowStart < prevStart {
				lastRowStart = prevStart
			}
			a.cursor = lastRowStart + col
			if a.cursor >= pageStart {
				a.cursor = pageStart - 1
			}
		}
	case "down":
		if a.cursor+a.gridCols < pageEnd {
			a.cursor += a.gridCols
		} else if pageEnd < len(a.files) {
			// Page-flip forward; same column on the first row of the
			// next page (clamped to file count).
			col := a.cursor % a.gridCols
			next := pageEnd + col
			if next >= len(a.files) {
				next = len(a.files) - 1
			}
			a.cursor = next
		}
	case "left":
		if a.cursor > pageStart {
			a.cursor--
		} else if pageStart > 0 {
			a.cursor = pageStart - 1
		}
	case "right":
		if a.cursor+1 < pageEnd {
			a.cursor++
		} else if pageEnd < len(a.files) {
			a.cursor = pageEnd
		}
	case "pgup":
		if pageStart > 0 {
			next := pageStart - page
			if next < 0 {
				next = 0
			}
			a.cursor = next
		}
	case "pgdn":
		if pageEnd < len(a.files) {
			a.cursor = pageEnd
		}
	case "home":
		a.cursor = 0
	case "end":
		// Jump to the start of the last page so the cursor lands
		// somewhere predictable (top-left of the final page).
		last := len(a.files) - 1
		a.cursor = (last / page) * page
	}
	return false
}

// gridPageStep returns how many list indices fit on one visible page.
// It derives from the same gridGeometry the renderer uses, so the
// cursor can never page to a row the renderer doesn't draw.
func (a *App) gridPageStep() int {
	g := a.gridGeometry()
	step := g.rows * a.gridCols
	if step < a.gridCols {
		step = a.gridCols
	}
	return step
}
