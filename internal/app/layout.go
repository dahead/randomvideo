package app

import (
	"strings"

	"randomvideo/internal/term"
)

// Folder separators: while folder grouping is on (and the
// folder_separators config field allows it), every folder block starts
// on a fresh grid row with the folder name above it, and the list shows
// a header line before each block. Grid and list therefore no longer map
// file index i straight to screen position i; they go through a layout
// of grid slots and list lines built here. Without separators both
// layouts are the identity and behave exactly as before.

// noFile marks a grid slot or list line that holds no file.
const noFile = -1

type viewLayout struct {
	// key identifies the inputs the layout was built from.
	key layoutKey

	// slots maps grid slot → file index (noFile for row padding);
	// fileSlot is the inverse. rowDir holds the folder (relative dir)
	// whose block starts at a grid row.
	slots    []int
	fileSlot []int
	rowDir   map[int]string

	// lines maps list line → file index (noFile for a header line);
	// fileLine is the inverse; lineDir holds the header lines' folder.
	lines    []int
	fileLine []int
	lineDir  map[int]string
}

type layoutKey struct {
	filesVersion int
	files        int
	cols         int
	groupMode    string
	separators   bool
}

// separatorsActive reports whether folder blocks get separators.
func (a *App) separatorsActive() bool {
	return a.groupMode != groupOff && a.cfg.FolderSeparators
}

// layout returns the current grid / list layout, rebuilding it only
// when the file list, column count or grouping changed.
func (a *App) layout() *viewLayout {
	key := layoutKey{
		filesVersion: a.filesVersion,
		files:        len(a.files),
		cols:         max(a.gridCols, 1),
		groupMode:    a.groupMode,
		separators:   a.separatorsActive(),
	}
	if a.viewLayout != nil && a.viewLayout.key == key {
		return a.viewLayout
	}
	a.viewLayout = buildLayout(a.files, key)
	return a.viewLayout
}

// folderLabel is the separator text for a folder block.
func folderLabel(dir string) string {
	if dir == "" {
		return "./"
	}
	return dir + "/"
}

func buildLayout(files []Item, key layoutKey) *viewLayout {
	l := &viewLayout{
		key:      key,
		fileSlot: make([]int, len(files)),
		fileLine: make([]int, len(files)),
		rowDir:   map[int]string{},
		lineDir:  map[int]string{},
	}
	for i, f := range files {
		if key.separators && (i == 0 || f.Dir != files[i-1].Dir) {
			for len(l.slots)%key.cols != 0 {
				l.slots = append(l.slots, noFile)
			}
			l.rowDir[len(l.slots)/key.cols] = f.Dir
			l.lineDir[len(l.lines)] = f.Dir
			l.lines = append(l.lines, noFile)
		}
		l.fileSlot[i] = len(l.slots)
		l.slots = append(l.slots, i)
		l.fileLine[i] = len(l.lines)
		l.lines = append(l.lines, i)
	}
	return l
}

// cursorSlot is the grid slot of file index cursor (0 when out of range).
func (l *viewLayout) cursorSlot(cursor int) int {
	if cursor < 0 || cursor >= len(l.fileSlot) {
		return 0
	}
	return l.fileSlot[cursor]
}

// cursorLine is the list line of file index cursor (0 when out of range).
func (l *viewLayout) cursorLine(cursor int) int {
	if cursor < 0 || cursor >= len(l.fileLine) {
		return 0
	}
	return l.fileLine[cursor]
}

// folderHeading renders the separator for dir, in its folder colour.
func folderHeading(dir string, width int) string {
	text := term.Truncate("▸ "+folderLabel(dir), max(width, 1))
	if c := subdirColor(dir); c != "" {
		return styleBold + c + text + styleReset
	}
	return styleBold + colSecondary + text + styleReset
}

// totalRows is the number of grid rows the layout spans.
func (l *viewLayout) totalRows() int {
	return (len(l.slots) + l.key.cols - 1) / l.key.cols
}

// fileAt returns the file index in grid slot s, or noFile.
func (l *viewLayout) fileAt(s int) int {
	if s < 0 || s >= len(l.slots) {
		return noFile
	}
	return l.slots[s]
}

// filesInSlots returns the half-open file index range covered by grid
// slots [from, to). Slots hold files in ascending order, so the range
// is contiguous.
func (l *viewLayout) filesInSlots(from, to int) (lo, hi int) {
	from = max(from, 0)
	to = min(to, len(l.slots))
	lo, hi = -1, -1
	for s := from; s < to; s++ {
		if f := l.slots[s]; f != noFile {
			if lo < 0 {
				lo = f
			}
			hi = f + 1
		}
	}
	if lo < 0 {
		return 0, 0
	}
	return lo, hi
}

// settle moves slot s onto a file: forward when the move was forward
// (right, page down), otherwise backward to the last file of the row.
func (l *viewLayout) settle(s int, forward bool) int {
	s = min(max(s, 0), len(l.slots)-1)
	if l.slots[s] != noFile {
		return s
	}
	step := -1
	if forward {
		step = 1
	}
	for t := s; t >= 0 && t < len(l.slots); t += step {
		if l.slots[t] != noFile {
			return t
		}
	}
	for t := s; t >= 0 && t < len(l.slots); t -= step {
		if l.slots[t] != noFile {
			return t
		}
	}
	return s
}

// drawRowHeading writes the folder name over the frame row (y) of the
// first grid row of a folder block, like a title in a border line. The
// selected cell's columns are left alone so its accent box stays whole.
func (a *App) drawRowHeading(b *strings.Builder, dir string, y, cellW, rowIdx int, l *viewLayout) {
	x, width := 2, a.cols-2
	if s := l.cursorSlot(a.cursor); s/l.key.cols == rowIdx {
		if col := s % l.key.cols; col == 0 {
			x, width = cellW+2, a.cols-cellW-2
		} else {
			width = col*cellW - 2
		}
	}
	if width < 4 {
		return
	}
	b.WriteString(term.MoveTo(y, x))
	b.WriteString(folderHeading(dir, width))
}
