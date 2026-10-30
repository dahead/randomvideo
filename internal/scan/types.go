package scan

import "time"

// Result is a single matched file produced by the scanner.
type Result struct {
	Title   string
	Path    string
	ModTime time.Time
	Created time.Time
	Size    int64
}
