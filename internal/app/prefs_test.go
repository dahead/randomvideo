package app

import (
	"path/filepath"
	"testing"

	"randomvideo/internal/config"
)

func TestFilterItemsPathPrefix(t *testing.T) {
	var items []Item
	for _, p := range []string{"/r/holiday.mp4", "/r/trips/holiday/a.mp4", "/r/trips/b.mp4"} {
		items = append(items, newItem("/r", p, filepath.Base(p), Item{}))
	}
	if got := filterItems(items, "holiday"); len(got) != 1 || got[0].Path != "/r/holiday.mp4" {
		t.Errorf("name filter: got %v", got)
	}
	if got := filterItems(items, "//holiday"); len(got) != 1 || got[0].Path != "/r/trips/holiday/a.mp4" {
		t.Errorf("path filter: got %v", got)
	}
	if got := filterItems(items, "//trips"); len(got) != 2 {
		t.Errorf("path filter trips: got %d items, want 2", len(got))
	}
}

func TestLoadViewPrefsIgnoresInvalidValues(t *testing.T) {
	a := &App{sortMode: sortNameAsc, gridCols: defaultGridCols, gridRows: defaultGridRows}
	a.cfg = config.AppConfig{SortMode: "bogus", GroupMode: "bogus", GridCols: 99, GridRows: 3}
	a.loadViewPrefs()
	if a.sortMode != sortNameAsc || a.groupMode != groupOff || a.gridCols != defaultGridCols || a.gridRows != 3 {
		t.Errorf("got sort=%q group=%q cols=%d rows=%d", a.sortMode, a.groupMode, a.gridCols, a.gridRows)
	}
}

func TestResolveStartupDir(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]string{
		config.StartupPicker: "",
		dir:                  dir,
		dir + "/missing":     "",
	}
	for in, want := range cases {
		if got := resolveStartupDir(config.AppConfig{StartupDir: in}); got != want {
			t.Errorf("resolveStartupDir(%q) = %q, want %q", in, got, want)
		}
	}
}
