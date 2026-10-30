package app

import (
	"randomvideo/internal/logger"
	"randomvideo/internal/term"
)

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
//
// Positions are grid slots (layout.go), not file indexes: with folder
// separators a block starts on a new row, and a move that lands on the
// padding after a short row is settled onto a file.
func (a *App) handleGridNav(e term.KeyEvent) bool {
	if len(a.files) == 0 {
		return false
	}
	l := a.layout()
	total := len(l.slots)
	cols := l.key.cols
	page := a.gridPageStep() // slots per page
	if page <= 0 {
		page = cols
	}
	pos := l.cursorSlot(a.cursor)
	pageStart := (pos / page) * page
	pageEnd := min(pageStart+page, total)
	forward := false

	switch e.Key {
	case "up":
		if pos-cols >= pageStart {
			// Stay within page: just move up one row.
			pos -= cols
		} else if pageStart > 0 {
			// Page-flip backward; land on the last row of the previous
			// page in the same column.
			pos = pageStart - cols + pos%cols
		}
	case "down":
		if pos+cols < pageEnd {
			pos += cols
		} else if pageEnd < total {
			// Page-flip forward; same column on the first row of the
			// next page (clamped to the slot count).
			pos = min(pageEnd+pos%cols, total-1)
		}
	case "left":
		if pos > pageStart {
			pos--
		} else if pageStart > 0 {
			pos = pageStart - 1
		}
	case "right":
		forward = true
		if pos+1 < pageEnd {
			pos++
		} else if pageEnd < total {
			pos = pageEnd
		}
	case "pgup":
		if pageStart > 0 {
			pos = max(pageStart-page, 0)
		}
	case "pgdn":
		forward = true
		if pageEnd < total {
			pos = pageEnd
		}
	case "home":
		pos = 0
	case "end":
		// Jump to the start of the last page so the cursor lands
		// somewhere predictable (top-left of the final page).
		pos = ((total - 1) / page) * page
	}
	a.cursor = l.slots[l.settle(pos, forward)]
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
