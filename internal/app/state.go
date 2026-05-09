package app

import (
	"context"
	"time"

	"randomvideo/internal/config"
	"randomvideo/internal/scan"
	"randomvideo/internal/term"
)

// mode is the top-level UI state of the application.
type mode int

const (
	modeSearch mode = iota
	modeList
	modeGrid
	modeHistory
	modeDirInput
	modeHelp
	modeOverlay
	modeConfirmDelete
	modeHDPreview
)

const (
	sortNameAsc  = "name-asc"
	sortNameDesc = "name-desc"
	sortDateAsc  = "modified-asc"
	sortDateDesc = "modified-desc"
)

const (
	defaultGridCols = 4
	maxGridCols     = 12
	minGridCols     = 1
)

// Item is a single media file the user can navigate to.
type Item struct {
	Path      string
	Title     string
	ModTime   time.Time
	ThumbPath string // path to cached preview JPEG, empty if not yet generated
}

// App holds all UI state plus references to the active scan / terminal.
type App struct {
	cfg      config.AppConfig
	rootPath string

	t         *term.Term
	events    chan term.Event
	cols      int
	rows      int

	mode     mode
	prevMode mode

	files      []Item
	cursor     int
	listOffset int
	gridCols   int

	searchInput     string
	searchCursorPos int
	dirInputValue   string
	dirInputCursor  int

	historyDirs   []string
	historyCursor int

	sortMode string

	deleteTarget    string
	deletePermanent bool

	errorMessage string
	loading      bool

	scanResults <-chan scan.Result
	scanDone    <-chan struct{}
	scanCancel  context.CancelFunc

	// Sticky info: most recent terminal protocol detection result string,
	// shown in HD preview mode. Empty until first attempt.
	hdProtocol string
	hdError    string
}

func nextSortMode(s string) string {
	switch s {
	case sortNameAsc:
		return sortNameDesc
	case sortNameDesc:
		return sortDateAsc
	case sortDateAsc:
		return sortDateDesc
	case sortDateDesc:
		return sortNameAsc
	default:
		return sortNameAsc
	}
}

func sortLabel(s string) string {
	switch s {
	case sortNameAsc:
		return "name asc"
	case sortNameDesc:
		return "name desc"
	case sortDateAsc:
		return "modified asc"
	case sortDateDesc:
		return "modified desc"
	}
	return "unsorted"
}
