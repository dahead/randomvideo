package app

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderGridTextColoursSubdirNames(t *testing.T) {
	// The cursor sits on a third file so neither checked cell carries
	// the selection colour.
	a := &App{cols: 80, rows: 30, gridCols: 3, gridRows: 2, rootPath: "/r", cursor: 2}
	for _, p := range []string{"/r/root.mp4", "/r/sub/inner.mp4", "/r/other.mp4"} {
		a.files = append(a.files, newItem("/r", p, filepath.Base(p), Item{}))
	}
	var b strings.Builder
	a.renderGridText(&b)
	out := b.String()
	if !strings.Contains(out, subdirColor("sub")+" inner.mp4") {
		t.Error("subdirectory file name is not in its folder colour")
	}
	for _, c := range subdirPalette {
		if strings.Contains(out, c+" root.mp4") {
			t.Error("root file name must not carry a folder colour")
		}
	}
}
