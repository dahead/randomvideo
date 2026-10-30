package app

import (
	"testing"

	"randomvideo/internal/config"
)

// Every action has exactly one primary key, and an alias never shadows
// a primary key.
func TestKeymapOnePrimaryPerAction(t *testing.T) {
	for name, m := range map[string]keymap{"browse": browseKeys, "preview": previewKeys} {
		seen := map[action]string{}
		for key, act := range m.primary {
			if prev, dup := seen[act]; dup {
				t.Errorf("%s: action %q bound to both %q and %q", name, act, prev, key)
			}
			seen[act] = key
		}
		for key := range m.aliases {
			if _, clash := m.primary[key]; clash {
				t.Errorf("%s: alias %q is also a primary key", name, key)
			}
		}
	}
}

func TestOpenRandomDrawsEachVideoOnce(t *testing.T) {
	a := &App{cfg: config.AppConfig{
		VideoExtensions:  []string{".mp4"},
		ImageExtensions:  []string{".jpg"},
		RandomPool:       config.RandomPoolVideos,
		RandomHistoryLen: 2,
	}}
	for _, p := range []string{"/r/a.mp4", "/r/b.jpg", "/r/c.mp4", "/r/d.mp4"} {
		a.files = append(a.files, Item{Path: p})
	}
	drawn := map[string]bool{}
	for range 3 {
		idx := a.randomCandidates()
		if len(idx) == 0 {
			t.Fatal("ran out of candidates before the round ended")
		}
		p := a.files[idx[0]].Path
		if drawn[p] {
			t.Fatalf("%s drawn twice in one round", p)
		}
		drawn[p] = true
		if a.randomSeen == nil {
			a.randomSeen = map[string]struct{}{}
		}
		a.randomSeen[p] = struct{}{}
		a.pushRandomHistory(p)
	}
	if drawn["/r/b.jpg"] {
		t.Error("image drawn from the videos pool")
	}
	if len(a.randomCandidates()) != 0 {
		t.Error("round should be exhausted")
	}
	if len(a.randomHistory) != 2 {
		t.Errorf("history len = %d, want 2", len(a.randomHistory))
	}
}
