package app

import (
	"fmt"
	"hash/fnv"
	"path/filepath"
	"strings"
)

// Folder grouping modes, set with d / D. Grouping is independent of the
// sort mode: it decides which block a file belongs to, sortMode orders
// the files inside each block.
const (
	groupOff         = ""
	groupRootFirst   = "root-first"
	groupSubdirFirst = "subdir-first"
)

// toggleGroupMode switches to g, or turns grouping off when g is
// already active.
func (a *App) toggleGroupMode(g string) {
	if a.groupMode == g {
		a.groupMode = groupOff
	} else {
		a.groupMode = g
	}
	a.applySort()
}

func groupLabel(g string) string {
	switch g {
	case groupRootFirst:
		return "root first"
	case groupSubdirFirst:
		return "subdirs first"
	}
	return ""
}

// relDir returns path's directory relative to root, or "" when the file
// sits directly in root (or cannot be expressed relative to it).
func relDir(root, path string) string {
	rel, err := filepath.Rel(root, filepath.Dir(path))
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return ""
	}
	return rel
}

// newItem builds an Item for a file found under root.
func newItem(root, path, title string, it Item) Item {
	it.Path = path
	it.Title = title
	it.Dir = relDir(root, path)
	return it
}

// groupLess orders x and y by folder block. decided is false when both
// files share a block, in which case the sort mode breaks the tie.
// Subdirectory blocks are always ordered by path, ascending.
func groupLess(x, y Item, groupMode string) (less, decided bool) {
	if groupMode == groupOff || x.Dir == y.Dir {
		return false, false
	}
	xRoot, yRoot := x.Dir == "", y.Dir == ""
	if xRoot != yRoot {
		return xRoot == (groupMode == groupRootFirst), true
	}
	return strings.ToLower(x.Dir) < strings.ToLower(y.Dir), true
}

// subdirPalette holds the frame colours for subdirectory files. Yellow
// (selection) and magenta/red (danger) are deliberately absent.
var subdirPalette = []string{
	"\x1b[38;5;39m",  // blue
	"\x1b[38;5;46m",  // green
	"\x1b[38;5;208m", // orange
	"\x1b[38;5;141m", // violet
	"\x1b[38;5;51m",  // cyan
	"\x1b[38;5;172m", // brown
	"\x1b[38;5;120m", // light green
	"\x1b[38;5;117m", // light blue
}

// subdirColor returns the escape colour for files in dir, or "" for
// files in the root directory. The same dir always maps to the same
// colour.
func subdirColor(dir string) string {
	if dir == "" {
		return ""
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(dir))
	return subdirPalette[h.Sum32()%uint32(len(subdirPalette))]
}

// sortHeaderLabel is the sort mode as shown in the header, with the
// folder grouping appended when it is on.
func (a *App) sortHeaderLabel() string {
	label := sortLabel(a.sortMode)
	if g := groupLabel(a.groupMode); g != "" {
		label += " · " + g
	}
	if n := len(a.marked); n > 0 {
		label += fmt.Sprintf(" · %d marked", n)
	}
	return label
}
