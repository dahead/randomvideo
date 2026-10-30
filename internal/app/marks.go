package app

import (
	"fmt"

	"randomvideo/internal/logger"
	"randomvideo/internal/osutil"
)

// markGlyph prefixes the label of a marked file in grid and list.
const markGlyph = "● "

func (a *App) isMarked(path string) bool {
	_, ok := a.marked[path]
	return ok
}

// toggleMark marks or unmarks the file under the cursor and moves the
// cursor to the next file, so repeated presses mark a run of files.
func (a *App) toggleMark() {
	if a.cursor < 0 || a.cursor >= len(a.files) {
		return
	}
	p := a.files[a.cursor].Path
	if a.isMarked(p) {
		delete(a.marked, p)
	} else {
		if a.marked == nil {
			a.marked = make(map[string]struct{})
		}
		a.marked[p] = struct{}{}
	}
	if a.cursor < len(a.files)-1 {
		a.cursor++
		a.adjustListOffset()
	}
}

// clearMarks drops every mark; it reports whether there were any.
func (a *App) clearMarks() bool {
	had := len(a.marked) > 0
	a.marked = nil
	return had
}

// deleteTargets returns the marked files in view order, or the file
// under the cursor when nothing is marked.
func (a *App) deleteTargets() []string {
	var out []string
	for _, f := range a.files {
		if a.isMarked(f.Path) {
			out = append(out, f.Path)
		}
	}
	if len(out) == 0 && a.cursor >= 0 && a.cursor < len(a.files) {
		out = []string{a.files[a.cursor].Path}
	}
	return out
}

// requestDelete moves the UI into the delete confirmation for the
// marked files, or the selected one when nothing is marked.
func (a *App) requestDelete(permanent bool) {
	targets := a.deleteTargets()
	if len(targets) == 0 {
		return
	}
	a.deleteTargets_ = targets
	a.deletePermanent = permanent
	a.prevMode = a.mode
	a.mode = modeConfirmDelete
}

// performDelete trashes or deletes every confirmed target and drops
// the deleted ones from the view, the master list and the marks.
func (a *App) performDelete() {
	targets := a.deleteTargets_
	permanent := a.deletePermanent
	a.deleteTargets_ = nil
	a.deletePermanent = false
	a.mode = a.prevMode

	failed := 0
	for _, path := range targets {
		var err error
		if permanent {
			err = osutil.DeletePermanently(path)
		} else {
			err = osutil.MoveToTrash(path)
		}
		if err != nil {
			failed++
			logger.Logf("delete error: %s permanent=%v err=%v", path, permanent, err)
			continue
		}
		logger.Logf("deleted: %s permanent=%v", path, permanent)
		delete(a.marked, path)
		a.removePath(path)
	}
	if failed > 0 {
		a.reportError("delete failed for %d of %d files", failed, len(targets))
	}
}

// removePath drops path from the view and keeps the master list in
// sync, so the next filter change doesn't resurrect a deleted file.
func (a *App) removePath(path string) {
	for i, f := range a.files {
		if f.Path == path {
			a.removeFileAt(i)
			break
		}
	}
	for i, f := range a.allFiles {
		if f.Path == path {
			a.allFiles = append(a.allFiles[:i], a.allFiles[i+1:]...)
			break
		}
	}
}

// deleteSummary is the confirmation line naming what will be deleted.
func (a *App) deleteSummary() string {
	if len(a.deleteTargets_) == 1 {
		return a.deleteTargets_[0]
	}
	return fmt.Sprintf("%d marked files", len(a.deleteTargets_))
}
