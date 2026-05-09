package scan

import "time"

// Result is a single matched file produced by the scanner.
type Result struct {
	Title   string
	Path    string
	ModTime time.Time
}

// FileFoundMsg is emitted as a tea.Msg whenever the scanner finds a file.
type FileFoundMsg Result

// DoneMsg is emitted as a tea.Msg when the scanner has finished walking.
type DoneMsg struct{}
