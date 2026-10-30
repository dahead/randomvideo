package app

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"randomvideo/internal/config"
	"randomvideo/internal/genqueue"
	"randomvideo/internal/hd"
	"randomvideo/internal/logger"
	"randomvideo/internal/term"
)

func errStr(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// hexPreview formats up to limit bytes as a space-separated hex string.
// Used by the hd_detect log event so a "no thumbnails" report can be
// triaged from the NDJSON log without re-running the binary.
func hexPreview(b []byte, limit int) string {
	if len(b) > limit {
		b = b[:limit]
	}
	out := make([]byte, 0, len(b)*3)
	const hex = "0123456789abcdef"
	for i, c := range b {
		if i > 0 {
			out = append(out, ' ')
		}
		out = append(out, hex[c>>4], hex[c&0x0f])
	}
	return string(out)
}

// Run starts the TUI rooted at rootPath and blocks until the user quits.
//
// When rootPath is empty, the app boots into the path picker: history popup
// when prior directories exist, otherwise the path-input modal. Passing a
// rootPath goes straight to the grid and starts scanning immediately.
func Run(rootPath string, cfg config.AppConfig) error {
	t, err := term.Init(os.Stdin, os.Stdout)
	if err != nil {
		return err
	}
	defer t.Restore()

	// Restore terminal on signal so we don't leave the user with a broken TTY.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigs
		t.Restore()
		os.Exit(130)
	}()

	cols, rows, _ := t.Size()

	// Query the terminal cell pixel size before starting the input pump so
	// the response bytes don't get consumed by the parser. Fall back to a
	// conventional 8x16 cell when the terminal stays silent.
	pxW, pxH, ok := term.QueryCellPixelSize(t.In(), t)
	if !ok {
		pxW, pxH = 8, 16
	}
	logger.Event("term_cellsize",
		logger.F("px_w", pxW),
		logger.F("px_h", pxH),
		logger.F("detected", ok),
	)

	// Detect the terminal's inline-image protocol BEFORE starting the
	// input pump. We try the protocol-level kitty graphics query first
	// (works in any kitty-capable terminal regardless of env vars or
	// tmux/sudo passthrough). Only on negative response do we fall back
	// to rasterm's env-var detection — that catches iTerm2 and sixel
	// emulators which can't be probed the same way.
	detectVia := "none"
	queryOK, queryRaw := term.QueryKittyGraphics(t.In(), t)
	if queryOK {
		hdSt.protocol = hd.ProtoKitty
		hdSt.detectErr = nil
		hdSt.detected = true
		detectVia = "query"
	} else {
		proto, derr := hd.Detect()
		hdSt.protocol = proto
		hdSt.detectErr = derr
		hdSt.detected = true
		if derr == nil {
			detectVia = "env"
		}
	}
	logger.Event("hd_detect",
		logger.F("protocol", hdSt.protocol.String()),
		logger.F("via", detectVia),
		logger.F("query_ok", queryOK),
		logger.F("query_raw_hex", hexPreview(queryRaw, 96)),
		logger.F("query_raw_len", len(queryRaw)),
		logger.F("term_env", os.Getenv("TERM")),
		logger.F("term_program_env", os.Getenv("TERM_PROGRAM")),
		logger.F("kitty_window_id_set", os.Getenv("KITTY_WINDOW_ID") != ""),
		logger.F("error", errStr(hdSt.detectErr)),
	)

	if rootPath == "" {
		rootPath = resolveStartupDir(cfg)
	}
	a := &App{
		cfg:       cfg,
		rootPath:  rootPath,
		t:         t,
		events:    make(chan term.Event, 128),
		redraw:    make(chan struct{}, 1),
		cols:      cols,
		rows:      rows,
		gridCols:  defaultGridCols,
		gridRows:  defaultGridRows,
		gridZoom:  cfg.GridZoom,
		cellPxW:   pxW,
		cellPxH:   pxH,
		sortMode:  sortNameAsc,
		startedAt: time.Now(),
	}
	a.loadViewPrefs()
	loadTheme(configuredTheme(cfg))
	a.pool = genqueue.New(cfg, a.requestRedraw, a.imageReady)
	a.pool.SetCellPixels(pxW, pxH)

	go term.Pump(t.In(), int(t.In().Fd()), a.events)

	if rootPath != "" {
		// Straight into the grid and start scanning immediately. The
		// old flow opened a filter prompt first and only scanned on
		// Enter, which put a keystroke between "rv <dir>" and the
		// first thumbnail. The cached file list (if any) is displayed
		// while the fresh scan runs, so tiles are on screen before the
		// walk even finishes.
		a.loadCachedFiles()
		a.mode = a.startBrowseMode()
		a.startScan("")
	} else if dirs := config.LoadLastDirs(); len(dirs) > 0 {
		a.historyDirs = dirs
		a.historyCursor = 0
		a.mode = modeHistory
		a.initialPicker = true
	} else {
		a.mode = modeDirInput
		a.initialPicker = true
	}
	a.render()

	return a.loop()
}

// loop is the main event dispatcher. It multiplexes terminal input with
// active scan results and background generator wake-ups, then paints at
// most once per renderInterval so a busy scan or burst of encoder
// completions never starves input handling on TTY backpressure.
//
// A heartbeat timer fires every 2 s and emits a structured snapshot of
// the loop's state to the NDJSON log: loading flag, files count, dirty
// flag, channel-still-open flags, pool counters. That gives an external
// "is anything happening?" trace when the user reports the UI is stuck.
func (a *App) loop() error {
	const renderInterval = 33 * time.Millisecond
	tick := time.NewTicker(renderInterval)
	defer tick.Stop()
	heartbeat := time.NewTicker(2 * time.Second)
	defer heartbeat.Stop()

	dirty := true // initial paint
	for {
		select {
		case ev := <-a.events:
			if quit := a.handleEvent(ev); quit {
				return nil
			}
			dirty = true
		case r, ok := <-a.scanResults:
			if !ok {
				logger.Event("scan_results_closed",
					logger.F("files", len(a.files)),
				)
				a.scanResults = nil
				dirty = true
				continue
			}
			a.handleScanResult(r)
			// Drain any further results that have already arrived; this
			// keeps a fast scan from queueing one render per file.
			drained := 0
		drain:
			for drained < 4096 {
				select {
				case r2, ok := <-a.scanResults:
					if !ok {
						logger.Event("scan_results_closed",
							logger.F("files", len(a.files)),
							logger.F("during_drain", true),
						)
						a.scanResults = nil
						break drain
					}
					a.handleScanResult(r2)
					drained++
				default:
					break drain
				}
			}
			dirty = true
		case _, ok := <-a.scanDone:
			// scan.FindConcurrent only ever close()s this channel — it
			// never sends a value — so ok is always false. The previous
			// `if ok` guard meant handleScanComplete never fired and
			// a.loading stayed true forever, which suppressed every
			// kitty image emit downstream. Always finalize on close.
			//
			// The scanner closes results and done back to back, so this
			// case can win the select while results are still sitting
			// in the channel buffer. Drain them first: finalising on a
			// partial list truncates the directory, and with a warm
			// cache on screen it replaced a full grid with nothing.
			a.drainScanResults()
			logger.Event("scan_done_received",
				logger.F("ok", ok),
				logger.F("files", len(a.files)),
				logger.F("found", a.scanFound()),
			)
			a.scanDone = nil
			a.handleScanComplete()
			dirty = true
		case <-a.redraw:
			dirty = true
		case <-tick.C:
			// Active gif animations need a render when a frame's
			// per-frame hold has actually elapsed (see C42 in
			// BUGS.md — ghostty doesn't honour the kitty `a=a`
			// terminal-side animate command, so we cycle frames
			// client-side). The earlier version marked dirty on
			// EVERY tick whenever any animation was on screen,
			// which forced 30 fps of full grid renders even when
			// no cell actually had a frame to swap in — observable
			// as ~50% CPU on an otherwise idle grid. Now we only
			// dirty when a switch is genuinely due, so the render
			// rate tracks the aggregate switch rate (≈ N cells ×
			// 1 fps for our 1 s frame hold) instead of the tick rate.
			if !dirty && a.hasActiveAnimations() && a.animationFrameDue(time.Now()) {
				dirty = true
			}
			if dirty {
				t0 := time.Now()
				a.render()
				dirty = false
				if took := time.Since(t0); took > 100*time.Millisecond {
					logger.Warn("slow render",
						logger.F("took_ms", took.Milliseconds()),
						logger.F("mode", int(a.mode)),
						logger.F("files", len(a.files)),
					)
				}
			}
		case <-heartbeat.C:
			fields := []logger.Field{
				logger.F("loading", a.loading),
				logger.F("files", len(a.files)),
				logger.F("dirty", dirty),
				logger.F("scan_results_open", a.scanResults != nil),
				logger.F("scan_done_open", a.scanDone != nil),
				logger.F("mode", int(a.mode)),
			}
			if a.pool != nil {
				st := a.pool.Stats()
				fields = append(fields,
					logger.F("thumb_ff_inflight", st.ThumbFFInflight),
					logger.F("thumb_ff_done", st.ThumbFFDone),
					logger.F("gif_ff_inflight", st.GifFFInflight),
					logger.F("gif_ff_done", st.GifFFDone),
					logger.F("tile_enc_inflight", st.TileEncInflight),
					logger.F("tile_enc_done", st.TileEncDone),
					logger.F("anim_enc_inflight", st.AnimEncInflight),
					logger.F("anim_enc_done", st.AnimEncDone),
					logger.F("ff_failed", st.FFFailed),
					logger.F("enc_failed", st.EncFailed),
					logger.F("inflight_total", st.InflightTot),
				)
			}
			logger.Event("loop_heartbeat", fields...)
		}
	}
}

// drainScanResults absorbs every result still buffered in the scan
// channel and returns when it is empty or closed. Called before
// finalising a scan so no file is lost to the close(results) /
// close(done) select race.
func (a *App) drainScanResults() {
	for a.scanResults != nil {
		select {
		case r, ok := <-a.scanResults:
			if !ok {
				a.scanResults = nil
				return
			}
			a.handleScanResult(r)
		default:
			return
		}
	}
}

// requestRedraw signals the main loop to repaint. Safe for any goroutine to
// call. Coalesced via the buffered channel.
func (a *App) requestRedraw() {
	select {
	case a.redraw <- struct{}{}:
	default:
	}
}

// imageReady is the encoder-pool callback: a freshly encoded kitty tile or
// animation just landed in the cache. Bump the seq so the renderer's
// per-cell loop picks the new escape string up on the next frame.
func (a *App) imageReady() {
	a.imgReadySeq.Add(1)
	a.requestRedraw()
}

// handleEvent routes a single term.Event; returns true when the app should quit.
func (a *App) handleEvent(ev term.Event) bool {
	switch e := ev.(type) {
	case term.ResizeEvent:
		// Resize is a strong signal that something outside the app
		// changed the terminal geometry — useful when a hotkey turns
		// out to also be a terminal-level binding (kitty/ghostty's
		// Ctrl+Plus zooms the font, which fires SIGWINCH at the same
		// time as the '=' byte reaches our parser). Logging it makes
		// that interaction visible from the NDJSON log.
		logger.Event("resize_event",
			logger.F("cols", e.Cols),
			logger.F("rows", e.Rows),
			logger.F("prev_cols", a.cols),
			logger.F("prev_rows", a.rows),
		)
		a.cols = e.Cols
		a.rows = e.Rows
		a.adjustListOffset()
	case term.EOFEvent:
		return true
	case term.KeyEvent:
		// Per-key debug breadcrumb. Cheap, only one event per
		// keystroke, and indispensable for diagnosing live keymap
		// surprises ("did the key even reach the app?", "does
		// terminal-level zoom fire SIGWINCH AND deliver the byte?").
		if a.mode == modeList || a.mode == modeGrid {
			logger.Event("browse_key", logger.F("key", e.Key))
		}
		return a.handleKey(e)
	case term.MouseEvent:
		a.handleMouse(e)
	}
	return false
}

// reportError surfaces a transient error message in the UI.
func (a *App) reportError(format string, args ...any) {
	a.errorMessage = fmt.Sprintf(format, args...)
}
