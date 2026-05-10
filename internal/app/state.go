package app

import (
	"context"
	"sync/atomic"
	"time"

	"randomvideo/internal/config"
	"randomvideo/internal/genqueue"
	"randomvideo/internal/hd"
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
	defaultGridRows = 4
	maxGridCols     = 12
	maxGridRows     = 12
	// min is 1 in both dimensions so the user can zoom into a single
	// thumbnail filling the viewport (1×1 grid).
	minGridCols = 1
	minGridRows = 1
)

// Item is a single media file the user can navigate to.
type Item struct {
	Path    string
	Title   string
	ModTime time.Time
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
	gridRows   int

	searchInput     string
	searchCursorPos int
	dirInputValue   string
	dirInputCursor  int

	historyDirs   []string
	historyCursor int

	// initialPicker is true while the app is showing the very first path
	// picker (history or dir-input) on startup, before any directory has
	// been chosen. Esc in this state quits the app instead of looping
	// back to a non-existent previous mode.
	initialPicker bool

	sortMode string

	deleteTarget    string
	deletePermanent bool

	errorMessage string
	loading      bool

	scanResults   <-chan scan.Result
	scanDone      <-chan struct{}
	scanCancel    context.CancelFunc
	scanStartedAt time.Time

	// totalVideos is computed from a.files in handleScanComplete, used
	// by the GIF LED to know "all done" thresholds without re-walking.
	totalVideos int

	// bgCacheCancel stops the background "schedule everything in this
	// directory" goroutine when the user starts a new scan or quits.
	bgCacheCancel context.CancelFunc

	// Sticky info: most recent terminal protocol detection result string,
	// shown in HD preview mode. Empty until first attempt.
	hdProtocol string
	hdError    string

	// filesVersion bumps every time a.files mutates (scan, sort, shuffle,
	// delete, switchDir). The renderer compares it against lastFilesV to
	// decide whether to flush kitty images and start re-emitting cells.
	filesVersion int

	// cellPxW/cellPxH are the terminal's character cell size in pixels,
	// queried at startup. Used to translate cell-grid extents into the
	// pixel target width that drives thumbnail bucket selection. Falls
	// back to a sensible default if the terminal does not reply.
	cellPxW int
	cellPxH int

	// gridZoom is the current zoom step (cell-row height in characters)
	// used by the grid renderer. User-adjustable via the zoom hotkeys
	// and persisted into AppConfig.GridZoom.
	gridZoom int

	// pool runs thumbnail/GIF generation off the UI goroutine. Renderer
	// calls pool.Request for every visible (and look-ahead) cell each
	// frame; the pool dedups and bounds concurrency.
	pool *genqueue.Pool

	// redraw wakes the main loop when a background generator finishes a
	// job, so the freshly cached file gets drawn without the user having
	// to nudge a key. Buffered (cap 1) to coalesce bursts.
	redraw chan struct{}

	// imgReadySeq increments every time the encoder pool finishes a kitty
	// tile/animation job. The renderer reads it once per frame so
	// freshly cached cells are picked up by the per-cell emit loop on
	// the next pass. We never use this to invalidate the whole layout
	// any more — that caused full screen re-emits and the visible
	// flicker. Cells are emitted incrementally via emittedCells.
	imgReadySeq  atomic.Uint64
	imgReadySeen uint64

	// One-shot flag: set after the first time renderGridHD has actually
	// drawn cells, so we can emit a single diagnostic log event with
	// the resolved layout / cache result for cell 0. Without this,
	// "no thumbnails" reports require re-instrumenting the binary.
	gridDiagDone bool

	// One-shot flag for the first client-side animation frame switch —
	// emits a single anim_first_switch event so post-mortem logs can
	// confirm the gif loop is actually cycling without re-instrumenting.
	animFirstSwitchLogged bool

	// One-shot flag for the first lo→hi quality upgrade observed in
	// the renderer. Confirms that the two-stage gif ladder actually
	// promotes a cell from 5-frame to 10-frame in place.
	animFirstUpgradeLogged bool

	// Render state tracked between frames so we can paint
	// incrementally: ClearScreen + KittyDeleteAll only fire when the
	// screen geometry or file set actually changes. emittedCells
	// records the *quality level* currently on screen for each file
	// index — see the qNone/qTileSub/qTileOpt/qAnim constants in
	// render.go. The emit loop only ever upgrades the level (sub →
	// optimal tile → animation), never downgrades, so the user sees
	// a stable progressive ladder.
	lastMode      mode
	lastCols      int
	lastRows      int
	lastFilesV    int
	lastCursor    int         // file-index that owned the running gif on last paint
	emittedLayout string      // current layoutKey emittedCells is valid for
	emittedCells  map[int]int // file-index → quality level

	// animState drives client-side gif animation: per file-index we
	// remember which frame is currently on screen and when to switch
	// to the next one. Ghostty silently ignores the kitty `a=a`
	// terminal-side animate command (see C42 in BUGS.md), so the
	// renderer cycles frames itself by re-transmitting at the same
	// image id. As long as one entry exists the loop must keep
	// ticking — see App.hasActiveAnimations.
	animState map[int]*animPlay

	// fallbackEscape stores the most recent kitty escape sequence
	// emitted for each source path, regardless of (cellCols, cellRows)
	// or bucket. On a layout change (e.g. terminal resize → different
	// bucket and cell box) the proper-sized cache misses for every
	// cell and the regular probes return ""; without a fallback the
	// cells stay black for one or two encoder cycles. Emitting the
	// stale escape at the new cursor position keeps content on
	// screen — the embedded c/r is now wrong so kitty draws it at
	// the old footprint, but a slightly mis-sized image is much less
	// jarring than a black cell. The renderer marks these emits with
	// quality qFallback so any proper-sized escape that arrives
	// later (qTileSub and up) replaces them in place via the shared
	// path-derived image id. Reset only when the file set itself
	// changes (filesVersion bump), since the path → escape mapping
	// stays valid across layout changes.
	fallbackEscape map[string]string
}

// animPlay tracks one cell's running gif animation: which frame is on
// screen right now and the wall-clock instant at which the renderer
// should advance to the next frame. The bundle pointer lets us detect
// re-encodes (different *AnimFrames → reset to frame 0).
type animPlay struct {
	bundle     *hd.AnimFrames
	frameIdx   int
	nextSwitch time.Time
}

// hasActiveAnimations is true whenever the grid renderer is showing at
// least one gif. The main loop uses it to keep ticking renders at 30 fps
// so animDelay-driven frame switches actually fire — without this the
// loop would idle as soon as input stopped and animations would freeze.
// Cheap because animState only ever holds entries for visible cells.
func (a *App) hasActiveAnimations() bool {
	return len(a.animState) > 0
}

// animationFrameDue reports whether at least one running gif has a
// frame whose hold time has elapsed and so needs to be swapped in on
// the next render. Used by the main loop to decide whether the tick
// has actual work to do — without this gate, every 33 ms tick would
// trigger a full render even when every cell is mid-frame, burning
// ~30 fps of CPU on grids that visually didn't change. With the gate
// the render rate drops to roughly the aggregate frame-switch rate
// across visible cells (e.g. 16 cells × 1 fps ≈ 16 renders/s instead
// of 30/s), and the saved renders also save the kitty escape emits
// that would have written nothing new.
func (a *App) animationFrameDue(now time.Time) bool {
	for _, st := range a.animState {
		if !now.Before(st.nextSwitch) {
			return true
		}
	}
	return false
}

// rememberFallback records the last escape sequence emitted for path,
// so a subsequent layout change (terminal resize → bucket / cell-box
// change) can re-emit something visible while the proper-sized version
// is still in the encoder queue. Only the most recent escape is kept
// per path; size and source quality (tile vs anim frame) are
// irrelevant — the fallback is purely "anything is better than black."
func (a *App) rememberFallback(path, escape string) {
	if path == "" || escape == "" {
		return
	}
	if a.fallbackEscape == nil {
		a.fallbackEscape = make(map[string]string)
	}
	a.fallbackEscape[path] = escape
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
