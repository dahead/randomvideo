package app

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"randomvideo/internal/config"
	"randomvideo/internal/logger"
	"randomvideo/internal/osutil"
)

// applySort reorders a.files based on a.sortMode and clamps cursor.
func (a *App) applySort() {
	if len(a.files) <= 1 {
		return
	}
	sort.SliceStable(a.files, func(i, j int) bool {
		x, y := a.files[i], a.files[j]
		switch a.sortMode {
		case sortNameAsc:
			return strings.ToLower(x.Title) < strings.ToLower(y.Title)
		case sortNameDesc:
			return strings.ToLower(x.Title) > strings.ToLower(y.Title)
		case sortDateAsc:
			return x.ModTime.Before(y.ModTime)
		case sortDateDesc:
			return x.ModTime.After(y.ModTime)
		}
		return false
	})
	a.clampCursor()
	a.adjustListOffset()
}

// shuffle randomizes the file order in place.
func (a *App) shuffle() {
	rand.Shuffle(len(a.files), func(i, j int) {
		a.files[i], a.files[j] = a.files[j], a.files[i]
	})
	a.clampCursor()
	a.adjustListOffset()
}

// openSelected launches the OS default handler for the focused file.
func (a *App) openSelected() {
	if a.cursor < 0 || a.cursor >= len(a.files) {
		return
	}
	p := a.files[a.cursor].Path
	logger.Logf("open file: %s", p)
	if err := osutil.OpenFile(p); err != nil {
		a.reportError("open failed: %v", err)
	}
}

// openRandom picks a random file and opens it.
func (a *App) openRandom() {
	if len(a.files) == 0 {
		return
	}
	idx := rand.IntN(len(a.files))
	p := a.files[idx].Path
	logger.Logf("random open: %s", p)
	if err := osutil.OpenFile(p); err != nil {
		a.reportError("open failed: %v", err)
	}
}

// openManager spawns the OS file manager focused on the current selection.
func (a *App) openManager() {
	if a.cursor < 0 || a.cursor >= len(a.files) {
		return
	}
	p := a.files[a.cursor].Path
	logger.Logf("open file manager: %s", p)
	if err := osutil.OpenManager(p); err != nil {
		a.reportError("file manager: %v", err)
	}
}

// removeFileAt drops the item at idx from a.files and clamps cursors.
func (a *App) removeFileAt(idx int) {
	if idx < 0 || idx >= len(a.files) {
		return
	}
	a.files = append(a.files[:idx], a.files[idx+1:]...)
	a.clampCursor()
	a.adjustListOffset()
}

// performDelete executes the pending delete action against deleteTarget.
func (a *App) performDelete() {
	path := a.deleteTarget
	permanent := a.deletePermanent
	a.deleteTarget = ""
	a.deletePermanent = false
	a.mode = a.prevMode

	var err error
	if permanent {
		err = osutil.DeletePermanently(path)
	} else {
		err = osutil.MoveToTrash(path)
	}
	if err != nil {
		a.reportError("delete failed: %v", err)
		logger.Logf("delete error: %s permanent=%v err=%v", path, permanent, err)
		return
	}
	logger.Logf("deleted: %s permanent=%v", path, permanent)
	for i, f := range a.files {
		if f.Path == path {
			a.removeFileAt(i)
			break
		}
	}
}

// requestDelete moves the UI into the delete confirmation mode for the
// currently selected file.
func (a *App) requestDelete(permanent bool) {
	if a.cursor < 0 || a.cursor >= len(a.files) {
		return
	}
	a.deleteTarget = a.files[a.cursor].Path
	a.deletePermanent = permanent
	a.prevMode = a.mode
	a.mode = modeConfirmDelete
}

// switchDir resets state and rescans the new directory.
func (a *App) switchDir(dir string) {
	abs, _ := filepath.Abs(dir)
	if _, err := os.Stat(abs); err != nil {
		a.reportError("path not found: %s", abs)
		a.mode = a.prevMode
		return
	}
	a.cancelScan()
	a.rootPath = abs
	a.files = a.files[:0]
	a.cursor = 0
	a.listOffset = 0
	a.errorMessage = ""
	a.loading = false
	a.searchInput = ""
	a.searchCursorPos = 0
	a.mode = modeSearch
	a.loadCachedFiles()
	logger.Logf("switchDir: %s", abs)
}

// openHistory transitions to history mode if there's anything to show.
func (a *App) openHistory() {
	dirs := config.LoadLastDirs()
	if len(dirs) == 0 {
		a.reportError("no history yet")
		return
	}
	a.historyDirs = dirs
	a.historyCursor = 0
	a.prevMode = a.mode
	a.mode = modeHistory
	a.errorMessage = ""
}

// chooseHistory acts on the currently focused history entry.
func (a *App) chooseHistory() {
	if a.historyCursor < 0 || a.historyCursor >= len(a.historyDirs) {
		return
	}
	chosen := a.historyDirs[a.historyCursor]
	if _, err := os.Stat(chosen); err != nil {
		config.RemoveLastDir(chosen)
		a.historyDirs = config.LoadLastDirs()
		if a.historyCursor >= len(a.historyDirs) {
			a.historyCursor = 0
		}
		a.reportError("removed (not found): %s", chosen)
		return
	}
	a.switchDir(chosen)
}

// clampCursor keeps a.cursor inside the valid range for the current files.
func (a *App) clampCursor() {
	if a.cursor < 0 {
		a.cursor = 0
	}
	if a.cursor >= len(a.files) {
		a.cursor = len(a.files) - 1
	}
	if a.cursor < 0 {
		a.cursor = 0
	}
}

// adjustListOffset scrolls the list viewport so the cursor stays visible.
func (a *App) adjustListOffset() {
	visible := a.listVisibleRows()
	if visible <= 0 {
		return
	}
	if a.cursor < a.listOffset {
		a.listOffset = a.cursor
	}
	if a.cursor >= a.listOffset+visible {
		a.listOffset = a.cursor - visible + 1
	}
	if a.listOffset < 0 {
		a.listOffset = 0
	}
}

// listVisibleRows returns how many file rows the list view can show given the
// current terminal height.
func (a *App) listVisibleRows() int {
	// Leave room for header (3) + footer (2).
	v := a.rows - 5
	if v < 1 {
		v = 1
	}
	return v
}

// gridVisibleRows returns how many grid rows fit; each row is gridRowHeight.
func (a *App) gridVisibleRows() int {
	v := (a.rows - 4) / gridRowHeight
	if v < 1 {
		v = 1
	}
	return v
}

// summarizeError makes the error message single-line for safe rendering.
func summarizeError(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\n", " "), "\r", " ")
}

// shorten truncates a path for display purposes; not styling-aware.
func shorten(p string, n int) string {
	if len(p) <= n {
		return p
	}
	if n <= 3 {
		return p[:n]
	}
	return ".." + p[len(p)-(n-2):]
}

// debugCounters is a hook for ad-hoc instrumentation; unused in production.
func (a *App) debugCounters() string {
	return fmt.Sprintf("files=%d cursor=%d offset=%d", len(a.files), a.cursor, a.listOffset)
}

// gridRowHeight is the number of terminal rows each grid row occupies. With
// no thumbnails it's just the title row + spacing; HD mode in stage 2 will
// inflate this dynamically based on chosen image cell size.
const gridRowHeight = 2
