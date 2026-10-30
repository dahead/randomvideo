package app

import (
	"os"

	"randomvideo/internal/config"
	"randomvideo/internal/logger"
)

const (
	viewGrid = "grid"
	viewList = "list"
)

// persistedActions are the browse actions whose result is saved to
// config.json, so the next start shows the same view.
var persistedActions = map[action]bool{
	actSortNameAsc:      true,
	actSortNameDesc:     true,
	actSortDateAsc:      true,
	actSortDateDesc:     true,
	actSortCreatedAsc:   true,
	actSortCreatedDesc:  true,
	actSortSizeAsc:      true,
	actSortSizeDesc:     true,
	actGroupRootFirst:   true,
	actGroupSubdirFirst: true,
	actToggleView:       true,
	actZoomIn:           true,
	actZoomOut:          true,
	actColsDecr:         true,
	actColsIncr:         true,
	actRowsDecr:         true,
	actRowsIncr:         true,
	actToggleFooter:     true,
	actToggleGif:        true,
}

// loadViewPrefs applies the view state saved in the config. Unknown or
// out-of-range values keep the built-in defaults.
func (a *App) loadViewPrefs() {
	switch a.cfg.SortMode {
	case sortNameAsc, sortNameDesc, sortDateAsc, sortDateDesc,
		sortCreatedAsc, sortCreatedDesc, sortSizeAsc, sortSizeDesc:
		a.sortMode = a.cfg.SortMode
	}
	switch a.cfg.GroupMode {
	case groupOff, groupRootFirst, groupSubdirFirst:
		a.groupMode = a.cfg.GroupMode
	}
	if a.cfg.GridCols >= minGridCols && a.cfg.GridCols <= maxGridCols {
		a.gridCols = a.cfg.GridCols
	}
	if a.cfg.GridRows >= minGridRows && a.cfg.GridRows <= maxGridRows {
		a.gridRows = a.cfg.GridRows
	}
	a.showFooter = a.cfg.ShowFooter
}

// startBrowseMode is the browse view a directory opens in.
func (a *App) startBrowseMode() mode {
	if a.cfg.View == viewList {
		return modeList
	}
	return modeGrid
}

// saveViewPrefs writes the current view state to config.json.
func (a *App) saveViewPrefs() {
	a.cfg.SortMode = a.sortMode
	a.cfg.GroupMode = a.groupMode
	a.cfg.View = viewGrid
	if a.mode == modeList {
		a.cfg.View = viewList
	}
	a.cfg.GridCols = a.gridCols
	a.cfg.GridRows = a.gridRows
	a.cfg.ShowFooter = a.showFooter
	config.Save(a.cfg)
	logger.Event("view_prefs_saved",
		logger.F("sort_mode", a.cfg.SortMode),
		logger.F("group_mode", a.cfg.GroupMode),
		logger.F("view", a.cfg.View),
		logger.F("grid_cols", a.cfg.GridCols),
		logger.F("grid_rows", a.cfg.GridRows),
		logger.F("show_footer", a.cfg.ShowFooter),
		logger.F("gif_enabled", a.cfg.GifEnabled),
	)
}

// resolveStartupDir returns the directory to open when rv starts
// without a directory argument, or "" to show the picker.
func resolveStartupDir(cfg config.AppConfig) string {
	dir := cfg.StartupDir
	switch dir {
	case config.StartupPicker, "":
		return ""
	case config.StartupLast:
		dirs := config.LoadLastDirs()
		if len(dirs) == 0 {
			return ""
		}
		dir = dirs[0]
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		logger.Logf("startup_dir %q not usable — showing the picker", dir)
		return ""
	}
	return dir
}
