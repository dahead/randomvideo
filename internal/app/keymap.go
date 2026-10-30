package app

// action names what a key does, independent of which key triggers it.
type action string

const (
	actNone          action = ""
	actQuit          action = "quit"
	actHelp          action = "help"
	actZoomIn        action = "zoom-in"
	actZoomOut       action = "zoom-out"
	actColsDecr      action = "cols-decr"
	actColsIncr      action = "cols-incr"
	actRowsDecr      action = "rows-decr"
	actRowsIncr      action = "rows-incr"
	actToggleView    action = "toggle-view"
	actToggleGif     action = "toggle-gif"
	actToggleFooter  action = "toggle-footer"
	actFilter        action = "filter"
	actDirInput      action = "dir-input"
	actRecentDirs    action = "recent-dirs"
	actRescan        action = "rescan"
	actSort          action = "sort"
	actGroup         action = "group"
	actShuffle       action = "shuffle"
	actRandom        action = "random"
	actRandomReset   action = "random-reset"
	actRandomHistory action = "random-history"
	actRandomRepeat  action = "random-repeat"
	actOpen          action = "open"
	actFullscreen    action = "fullscreen"
	actTrash         action = "trash"
	actDelete        action = "delete"
	actBack          action = "back"
)

// keymap binds each action to exactly one primary key; aliases holds
// any additional keys for the same action. The key scheme (see
// docs/roadmap.md): a dedicated key whose meaning matches the action
// wins; letters only where no such key exists, lower case = action,
// upper case = a variant of the same action.
type keymap struct {
	primary map[string]action
	aliases map[string]action
}

func (m keymap) lookup(key string) action {
	if act, ok := m.primary[key]; ok {
		return act
	}
	return m.aliases[key]
}

// browseKeys is the key map for list and grid mode. Navigation keys
// (arrows, Home/End, PgUp/PgDn) are not actions and go straight to the
// list / grid navigation handlers.
var browseKeys = keymap{
	primary: map[string]action{
		"q":            actQuit,
		"f1":           actHelp,
		"+":            actZoomIn,
		"-":            actZoomOut,
		"[":            actColsDecr,
		"]":            actColsIncr,
		"{":            actRowsDecr,
		"}":            actRowsIncr,
		"tab":          actToggleView,
		"a":            actToggleGif,
		"i":            actToggleFooter,
		"/":            actFilter,
		"c":            actDirInput,
		"C":            actRecentDirs,
		"f5":           actRescan,
		"s":            actSort,
		"S":            actGroup,
		"z":            actShuffle,
		" ":            actRandom,
		"N":            actRandomReset,
		"p":            actRandomHistory,
		"P":            actRandomRepeat,
		"enter":        actOpen,
		"f11":          actFullscreen,
		"delete":       actTrash,
		"shift+delete": actDelete,
		"esc":          actBack,
	},
	aliases: map[string]action{
		"=": actZoomIn, // the unshifted "+" on most layouts
		"r": actRescan,
		"f": actFullscreen,
	},
}

// previewKeys is the key map for the fullscreen preview; arrows step
// through the list there.
var previewKeys = keymap{
	primary: map[string]action{
		"esc": actBack,
		"f11": actFullscreen,
	},
	aliases: map[string]action{
		"f": actFullscreen,
	},
}
