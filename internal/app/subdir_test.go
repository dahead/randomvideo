package app

import (
	"reflect"
	"testing"
)

func TestRelDir(t *testing.T) {
	cases := map[string]string{
		"/r/a.mp4":     "",
		"/r/x/a.mp4":   "x",
		"/r/x/y/a.mp4": "x/y",
		"/other/a.mp4": "",
	}
	for path, want := range cases {
		if got := relDir("/r", path); got != want {
			t.Errorf("relDir(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestSortItemsGrouping(t *testing.T) {
	items := func() []Item {
		var out []Item
		for _, p := range []string{"/r/b/z.mp4", "/r/c.mp4", "/r/a/y.mp4", "/r/a.mp4", "/r/b/a.mp4"} {
			out = append(out, newItem("/r", p, p[len(p)-5:], Item{}))
		}
		return out
	}
	paths := func(in []Item) []string {
		var out []string
		for _, it := range in {
			out = append(out, it.Path)
		}
		return out
	}
	cases := []struct {
		group string
		want  []string
	}{
		{groupOff, []string{"/r/a.mp4", "/r/b/a.mp4", "/r/c.mp4", "/r/a/y.mp4", "/r/b/z.mp4"}},
		{groupRootFirst, []string{"/r/a.mp4", "/r/c.mp4", "/r/a/y.mp4", "/r/b/a.mp4", "/r/b/z.mp4"}},
		{groupSubdirFirst, []string{"/r/a/y.mp4", "/r/b/a.mp4", "/r/b/z.mp4", "/r/a.mp4", "/r/c.mp4"}},
	}
	for _, c := range cases {
		got := items()
		sortItems(got, sortNameAsc, c.group)
		if !reflect.DeepEqual(paths(got), c.want) {
			t.Errorf("group %q: got %v, want %v", c.group, paths(got), c.want)
		}
	}
}

func TestSubdirColor(t *testing.T) {
	if subdirColor("") != "" {
		t.Error("root files must have no colour")
	}
	if subdirColor("x/y") != subdirColor("x/y") || subdirColor("x/y") == "" {
		t.Error("subdir colour must be stable and non-empty")
	}
}
