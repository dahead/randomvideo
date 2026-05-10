package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
)

// maxLastDirsLimit is the runtime-configurable cap on the recent-directories
// list. Held as an int32 so updates from config.Load are race-free without a
// mutex. Defaults to MaxLastDirs (10) until SetMaxLastDirsLimit is called.
var maxLastDirsLimit atomic.Int32

// SetMaxLastDirsLimit overrides the in-memory cap on the recent-directories
// list. Called by config.Load after parsing the user's config.
func SetMaxLastDirsLimit(n int) {
	if n <= 0 {
		n = MaxLastDirs
	}
	maxLastDirsLimit.Store(int32(n))
}

func effectiveMaxLastDirs() int {
	if v := maxLastDirsLimit.Load(); v > 0 {
		return int(v)
	}
	return MaxLastDirs
}

func LoadLastDirs() []string {
	data, err := os.ReadFile(LastDirsPath())
	if err != nil {
		return nil
	}
	var dirs []string
	if err := json.Unmarshal(data, &dirs); err != nil {
		return nil
	}
	return dirs
}

func SaveLastDirs(dirs []string) {
	data, _ := json.Marshal(dirs)
	_ = os.WriteFile(LastDirsPath(), data, 0644)
}

// ClearLastDirs deletes the on-disk last-directory history. Called by
// the --clear-history CLI flag. Returns nil if the file is already
// missing — that's not an error from the user's point of view.
func ClearLastDirs() error {
	err := os.Remove(LastDirsPath())
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// AddLastDir prepends dir (made absolute) to the recent-directories list,
// drops any existing duplicate entry, and trims the list to MaxLastDirs.
func AddLastDir(dir string) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	dirs := LoadLastDirs()
	filtered := make([]string, 0, len(dirs))
	for _, d := range dirs {
		if d != abs {
			filtered = append(filtered, d)
		}
	}
	filtered = append([]string{abs}, filtered...)
	if limit := effectiveMaxLastDirs(); len(filtered) > limit {
		filtered = filtered[:limit]
	}
	SaveLastDirs(filtered)
}

func RemoveLastDir(dir string) {
	dirs := LoadLastDirs()
	filtered := make([]string, 0, len(dirs))
	for _, d := range dirs {
		if d != dir {
			filtered = append(filtered, d)
		}
	}
	SaveLastDirs(filtered)
}
