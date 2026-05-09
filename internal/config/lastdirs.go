package config

import (
	"encoding/json"
	"os"
	"path/filepath"
)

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
	if len(filtered) > MaxLastDirs {
		filtered = filtered[:MaxLastDirs]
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
