package app

import (
	"reflect"
	"testing"

	"randomvideo/internal/config"
	"randomvideo/internal/term"
)

// Root has 3 files, sub has 2; with 2 columns and separators the root
// block pads its second row and sub starts on a new row.
func layoutFiles() []Item {
	var out []Item
	for _, p := range []string{"/r/a", "/r/b", "/r/c", "/r/s/d", "/r/s/e"} {
		out = append(out, newItem("/r", p, p, Item{}))
	}
	return out
}

func TestBuildLayoutWithSeparators(t *testing.T) {
	l := buildLayout(layoutFiles(), layoutKey{cols: 2, separators: true})
	if want := []int{0, 1, 2, noFile, 3, 4}; !reflect.DeepEqual(l.slots, want) {
		t.Errorf("slots = %v, want %v", l.slots, want)
	}
	if want := map[int]string{0: "", 2: "s"}; !reflect.DeepEqual(l.rowDir, want) {
		t.Errorf("rowDir = %v, want %v", l.rowDir, want)
	}
	if want := []int{noFile, 0, 1, 2, noFile, 3, 4}; !reflect.DeepEqual(l.lines, want) {
		t.Errorf("lines = %v, want %v", l.lines, want)
	}
}

func TestBuildLayoutWithoutSeparatorsIsIdentity(t *testing.T) {
	l := buildLayout(layoutFiles(), layoutKey{cols: 2})
	if want := []int{0, 1, 2, 3, 4}; !reflect.DeepEqual(l.slots, want) || !reflect.DeepEqual(l.lines, want) {
		t.Errorf("slots = %v, lines = %v, want identity", l.slots, l.lines)
	}
	if len(l.rowDir) != 0 || len(l.lineDir) != 0 {
		t.Error("no headings expected without separators")
	}
}

func TestGridNavAcrossFolderPadding(t *testing.T) {
	a := &App{cols: 80, rows: 60, gridCols: 2, gridRows: 4, groupMode: groupRootFirst,
		cfg: config.AppConfig{FolderSeparators: true}, files: layoutFiles()}
	a.cursor = 2 // c: alone in the root block's second row
	a.handleGridNav(term.KeyEvent{Key: "right"})
	if a.cursor != 3 {
		t.Errorf("right from the block's last file: cursor %d, want 3 (first file of s)", a.cursor)
	}
	a.cursor = 1 // b: second column of the first row
	a.handleGridNav(term.KeyEvent{Key: "down"})
	if a.cursor != 2 {
		t.Errorf("down into padding: cursor %d, want 2 (last file of that row)", a.cursor)
	}
	a.handleGridNav(term.KeyEvent{Key: "down"})
	if a.cursor != 3 {
		t.Errorf("down into the next block: cursor %d, want 3", a.cursor)
	}
}
