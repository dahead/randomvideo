package app

import (
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"randomvideo/internal/config"
	"randomvideo/internal/logger"
	"randomvideo/internal/osutil"
)

// sortItems orders items in place: by folder block when groupMode is
// set, then by sortMode inside each block.
func sortItems(items []Item, sortMode, groupMode string) {
	if len(items) <= 1 {
		return
	}
	sort.SliceStable(items, func(i, j int) bool {
		x, y := items[i], items[j]
		if less, decided := groupLess(x, y, groupMode); decided {
			return less
		}
		switch sortMode {
		case sortNameAsc:
			return strings.ToLower(x.Title) < strings.ToLower(y.Title)
		case sortNameDesc:
			return strings.ToLower(x.Title) > strings.ToLower(y.Title)
		case sortDateAsc:
			return x.ModTime.Before(y.ModTime)
		case sortDateDesc:
			return x.ModTime.After(y.ModTime)
		case sortCreatedAsc:
			return x.Created.Before(y.Created)
		case sortCreatedDesc:
			return x.Created.After(y.Created)
		case sortSizeAsc:
			return x.Size < y.Size
		case sortSizeDesc:
			return x.Size > y.Size
		}
		return false
	})
}

// applySort reorders a.files based on a.sortMode and clamps cursor.
func (a *App) applySort() {
	if len(a.files) <= 1 {
		return
	}
	sortItems(a.files, a.sortMode, a.groupMode)
	a.clampCursor()
	a.adjustListOffset()
	a.invalidateGrid()
}

// pathFilterPrefix switches the filter from file names to the
// subdirectory path: "//holiday" matches every file below a folder
// whose relative path contains "holiday".
const pathFilterPrefix = "//"

// filterItems returns the subset of items whose filename contains text
// (case-insensitive) — the same match rule the scanner applies to its
// --filter flag — or, with the "//" prefix, whose subdirectory path
// does. Empty text returns a copy of everything.
func filterItems(items []Item, text string) []Item {
	lower := strings.ToLower(strings.TrimSpace(text))
	byPath := strings.HasPrefix(lower, pathFilterPrefix)
	if byPath {
		lower = strings.TrimPrefix(lower, pathFilterPrefix)
	}
	out := make([]Item, 0, len(items))
	for _, it := range items {
		field := it.Title
		if byPath {
			field = it.Dir
		}
		if lower == "" || strings.Contains(strings.ToLower(field), lower) {
			out = append(out, it)
		}
	}
	return out
}

// applyFilter swaps the visible view to allFiles narrowed by text —
// purely in memory, so it's instant. When the resulting list is
// identical to what's already on screen (unchanged filter, same sort)
// nothing is invalidated and the renderer redraws nothing.
func (a *App) applyFilter(text string) {
	a.filterText = strings.TrimSpace(text)
	next := filterItems(a.allFiles, a.filterText)
	sortItems(next, a.sortMode, a.groupMode)

	same := len(next) == len(a.files)
	if same {
		for i := range next {
			if next[i].Path != a.files[i].Path {
				same = false
				break
			}
		}
	}
	logger.Event("filter_applied",
		logger.F("filter", a.filterText),
		logger.F("matches", len(next)),
		logger.F("total", len(a.allFiles)),
		logger.F("unchanged", same),
	)
	if same {
		return
	}
	a.files = next
	a.clampCursor()
	a.adjustListOffset()
	a.invalidateGrid()
}

// shuffle randomizes the file order in place.
func (a *App) shuffle() {
	rand.Shuffle(len(a.files), func(i, j int) {
		a.files[i], a.files[j] = a.files[j], a.files[i]
	})
	a.clampCursor()
	a.adjustListOffset()
	a.invalidateGrid()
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
	a.invalidateGrid()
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
	// Keep the master list in sync so the next filter change doesn't
	// resurrect the deleted file.
	for i, f := range a.allFiles {
		if f.Path == path {
			a.allFiles = append(a.allFiles[:i], a.allFiles[i+1:]...)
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
		if a.initialPicker {
			a.mode = modeDirInput
			return
		}
		a.mode = a.prevMode
		return
	}
	a.cancelScan()
	if abs != a.rootPath {
		a.randomSeen = nil
	}
	a.rootPath = abs
	a.files = a.files[:0]
	a.allFiles = nil
	a.masterFromScan = false
	a.filterText = ""
	a.cursor = 0
	a.listOffset = 0
	a.errorMessage = ""
	a.loading = false
	a.searchInput = ""
	a.searchCursorPos = 0
	a.prevMode = a.startBrowseMode()
	a.initialPicker = false
	a.mode = modeSearch
	// New directory → the terminal's resident images can never be shown
	// again; free them on the next full clear.
	a.pendingImageFlush = true
	config.AddLastDir(abs)
	a.loadCachedFiles()
	logger.Logf("switchDir: %s", abs)
}

// openHistory transitions to history mode if there's anything to show.
// When the on-disk history is empty we don't open a "list with no
// items" modal — that looks like a broken text input. Instead we send
// the user straight to the path-input modal with a hint of WHY.
func (a *App) openHistory() {
	dirs := config.LoadLastDirs()
	if len(dirs) == 0 {
		a.prevMode = a.mode
		a.mode = modeDirInput
		a.dirInputValue = ""
		a.dirInputCursor = 0
		a.reportError("no recent directories yet — enter a path")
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

// listVisibleRows returns how many file rows the list view can show given
// the current terminal height. Reserves 3 rows on top (title, path, blank)
// and reservedBottomRows at the bottom (activity / hint / error / status).
func (a *App) listVisibleRows() int {
	v := a.rows - 3 - reservedBottomRows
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
