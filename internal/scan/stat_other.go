//go:build !linux

package scan

import (
	"os"
	"time"
)

// statFile returns size and modification time of path; without statx
// the creation time is reported as the modification time.
func statFile(path string) (size int64, mod, created time.Time, ok bool) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, time.Time{}, time.Time{}, false
	}
	return info.Size(), info.ModTime(), info.ModTime(), true
}
