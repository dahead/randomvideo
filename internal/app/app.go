package app

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"randomvideo/internal/cache"
	"randomvideo/internal/config"
	"randomvideo/internal/logger"
	"randomvideo/internal/scan"
	"randomvideo/internal/term"
	"randomvideo/internal/thumb"
)

// Run starts the TUI rooted at rootPath and blocks until the user quits.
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
	a := &App{
		cfg:      cfg,
		rootPath: rootPath,
		t:        t,
		events:   make(chan term.Event, 128),
		cols:     cols,
		rows:     rows,
		mode:     modeSearch,
		gridCols: defaultGridCols,
		sortMode: sortNameAsc,
	}

	go term.Pump(t.In(), int(t.In().Fd()), a.events)

	a.loadCachedFiles()
	a.render()

	return a.loop()
}

// loop is the main event dispatcher. It multiplexes terminal input with
// active scan results so the UI stays responsive while scanning.
func (a *App) loop() error {
	for {
		select {
		case ev := <-a.events:
			if quit := a.handleEvent(ev); quit {
				return nil
			}
		case r, ok := <-a.scanResults:
			if !ok {
				a.scanResults = nil
				continue
			}
			a.handleScanResult(r)
		case _, ok := <-a.scanDone:
			a.scanDone = nil
			if ok {
				a.handleScanComplete()
			}
		}
		a.render()
	}
}

// handleEvent routes a single term.Event; returns true when the app should quit.
func (a *App) handleEvent(ev term.Event) bool {
	switch e := ev.(type) {
	case term.ResizeEvent:
		a.cols = e.Cols
		a.rows = e.Rows
		a.adjustListOffset()
	case term.EOFEvent:
		return true
	case term.KeyEvent:
		return a.handleKey(e)
	case term.MouseEvent:
		a.handleMouse(e)
	}
	return false
}

// invalidateGrid notifies the renderer that a.files (or its order) has
// changed so that any cached kitty image layout is rebuilt on the next frame.
func (a *App) invalidateGrid() {
	a.filesVersion++
	a.gridImageKey = ""
}

// loadCachedFiles populates a.files from the on-disk scan cache for rootPath.
func (a *App) loadCachedFiles() {
	c, err := cache.Load(a.rootPath)
	if err != nil {
		logger.Logf("loadCachedFiles: no cache for %s: %v", a.rootPath, err)
		return
	}
	a.files = a.files[:0]
	for _, p := range c.Files {
		mt := c.ModTimes[p]
		thumbPath := c.Thumbnails[p]
		a.files = append(a.files, Item{
			Path:      p,
			Title:     filepath.Base(p),
			ModTime:   mt,
			ThumbPath: thumbPath,
		})
	}
	a.applySort()
	a.invalidateGrid()
	logger.Logf("loadCachedFiles: %d items", len(a.files))
}

// startScan kicks off a fresh scan of the current rootPath with the given
// search term. Cancels any running scan first.
func (a *App) startScan(termText string) {
	a.cancelScan()
	a.files = a.files[:0]
	a.cursor = 0
	a.listOffset = 0
	a.loading = true
	a.errorMessage = ""

	results, done, cancel := scan.Start(a.rootPath, termText, a.cfg)
	a.scanResults = results
	a.scanDone = done
	a.scanCancel = cancel

	config.AddLastDir(a.rootPath)
	logger.Logf("scan start: root=%s term=%q", a.rootPath, termText)
}

// cancelScan stops any running scan goroutine, if one is active.
func (a *App) cancelScan() {
	if a.scanCancel != nil {
		a.scanCancel()
		a.scanCancel = nil
	}
}

// handleScanResult absorbs one scan.Result and queues async thumbnail
// generation so the cache populates as the scan runs.
func (a *App) handleScanResult(r scan.Result) {
	it := Item{
		Path:    r.Path,
		Title:   r.Title,
		ModTime: r.ModTime,
	}
	a.files = append(a.files, it)
	a.invalidateGrid()

	go func(p string) {
		if _, err := thumb.Generate(p, a.cfg); err != nil {
			logger.Logf("thumb error %s: %v", p, err)
		}
	}(r.Path)
}

// handleScanComplete finalizes a scan: persist to cache and stop the spinner.
func (a *App) handleScanComplete() {
	a.loading = false

	for i := range a.files {
		p := cache.ThumbnailPath(a.files[i].Path)
		if _, err := os.Stat(p); err == nil {
			a.files[i].ThumbPath = p
		}
	}

	a.persistCache()
	a.applySort()
	a.invalidateGrid()
	logger.Logf("scan done: %d items", len(a.files))
}

// persistCache writes the current file list back to disk.
func (a *App) persistCache() {
	paths := make([]string, len(a.files))
	thumbs := make(map[string]string)
	mtimes := make(map[string]time.Time)
	for i, f := range a.files {
		paths[i] = f.Path
		if f.ThumbPath != "" {
			thumbs[f.Path] = f.ThumbPath
		}
		if !f.ModTime.IsZero() {
			mtimes[f.Path] = f.ModTime
		}
	}
	c := &cache.Data{
		RootPath:   a.rootPath,
		Files:      paths,
		Thumbnails: thumbs,
		ModTimes:   mtimes,
		LastScan:   time.Now(),
	}
	if err := cache.Save(c); err != nil {
		logger.Logf("cache save error: %v", err)
	}
}

// reportError surfaces a transient error message in the UI.
func (a *App) reportError(format string, args ...any) {
	a.errorMessage = fmt.Sprintf(format, args...)
}
