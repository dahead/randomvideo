package tui

const (
	modeHistory       = "history"
	modeDirInput      = "dirInput"
	modeSearch        = "search"
	modeList          = "list"
	modeGrid          = "grid"
	modeHelp          = "help"
	modeConfirmDelete = "confirmDelete"
	modeOverlay       = "overlay"
)

const (
	defaultGridCols = 4
	maxGridCols     = 12
	minGridCols     = 1

	listThumbWidth  = 12
	listThumbHeight = 8
)

// Sort modes cycled through with the "o" hotkey.
const (
	sortNameAsc  = "name-asc"
	sortNameDesc = "name-desc"
	sortDateAsc  = "modified-asc"
	sortDateDesc = "modified-desc"
)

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
		return "name ↑"
	case sortNameDesc:
		return "name ↓"
	case sortDateAsc:
		return "modified ↑"
	case sortDateDesc:
		return "modified ↓"
	default:
		return "unsorted"
	}
}
