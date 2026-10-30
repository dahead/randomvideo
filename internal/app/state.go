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
	"randomvideo/internal/theme"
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
	modeRandomHistory
	modeThemePicker
)

const (
	sortNameAsc     = "name-asc"
	sortNameDesc    = "name-desc"
	sortDateAsc     = "modified-asc"
	sortDateDesc    = "modified-desc"
	sortCreatedAsc  = "created-asc"
	sortCreatedDesc = "created-desc"
	sortSizeAsc     = "size-asc"
	sortSizeDesc    = "size-desc"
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
	Created time.Time
	Size    int64
	// Dir is the file's directory relative to rootPath, "" for the root.
	Dir string
}

// App holds all UI state plus references to the active scan / terminal.
type App struct {
	cfg      config.AppConfig
	rootPath string

	t      *term.Term
	events chan term.Event
	cols   int
	rows   int

	mode     mode
	prevMode mode

	// allFiles is the master, unfiltered result of the last completed
	// scan of rootPath. files is the current view: allFiles narrowed by
	// filterText (and possibly re-ordered by sort/shuffle). Filtering is
	// a pure in-memory operation over allFiles — no disk walk, no
	// re-generation, so applying or clearing a filter is instant.
	allFiles   []Item
	filterText string

	// masterFromScan is true once allFiles reflects a scan completed in
	// THIS session. A master list loaded from the on-disk cache may be
	// stale, so the first filter Enter still triggers a real scan;
	// every later filter change is an instant in-memory view swap.
	masterFromScan bool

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

	// historyConfirmClear is true while the recent-directories popup is
	// asking "clear ALL? [y/N]" after the user pressed X.
	historyConfirmClear bool

	// initialPicker is true while the app is showing the very first path
	// picker (history or dir-input) on startup, before any directory has
	// been chosen. Esc in this state quits the app instead of looping
	// back to a non-existent previous mode.
	initialPicker bool

	sortMode  string
	groupMode string

	// showFooter shows the key hint line; off by default, toggled with i.
	showFooter bool

	// randomSeen holds the files drawn in the current random round;
	// randomHistory the most recent draws, newest first.
	randomSeen          map[string]struct{}
	randomHistory       []string
	randomHistoryCursor int

	// themeRefs lists the themes in the theme popup.
	themeRefs   []theme.Ref
	themeCursor int

	// deleteTargets_ holds the files awaiting delete confirmation.
	deleteTargets_  []string
	deletePermanent bool

	// marked holds the files marked with Insert; Del / Shift+Del act on
	// them instead of the selected file.
	marked map[string]struct{}

	errorMessage string
	loading      bool

	// scanBuf accumulates a scan's results while the previous list
	// (disk cache or earlier scan) stays on screen; scanStreaming is
	// true instead when there was nothing to show, in which case
	// results go straight into a.files so the first page fills as the
	// walk progresses.
	scanBuf       []Item
	scanStreaming bool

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

	// viewLayout caches the grid slot / list line layout (layout.go).
	viewLayout *viewLayout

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

	// startedAt is the process's UI start instant, and
	// firstTileLogged guards the one-shot first_tile event. Together
	// they measure the number this project exists to minimise: the
	// delay between opening a directory and seeing a picture.
	startedAt       time.Time
	firstTileLogged bool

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

	// overlayScroll is the first visible line of the help overlay. The
	// shortcut table is taller than a small terminal, so the card
	// scrolls instead of being clipped.
	overlayScroll int

	// pendingImageFlush requests a real data wipe (kitty d=A) on the
	// next full-clear render, freeing every resident image in the
	// terminal. Set when the file set genuinely changes (switchDir),
	// not on mere placement invalidations like scroll or filter.
	pendingImageFlush bool

	// geomBucket / geomCC / geomCR mirror the grid geometry the renderer
	// last used (thumbnail bucket, cell box in terminal cells). Written
	// by renderGridHD each frame, read by the background anim pre-encode
	// goroutine so it warms bundles at the geometry actually on screen —
	// including after a zoom change.
	geomBucket atomic.Int32
	geomCC     atomic.Int32
	geomCR     atomic.Int32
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
	case sortCreatedAsc:
		return "created asc"
	case sortCreatedDesc:
		return "created desc"
	case sortSizeAsc:
		return "size asc"
	case sortSizeDesc:
		return "size desc"
	}
	return "unsorted"
}
