package tui

import (
	"context"
	"path/filepath"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"randomvideo/internal/cache"
	"randomvideo/internal/config"
	"randomvideo/internal/logger"
	"randomvideo/internal/scan"
)

var docStyle = lipgloss.NewStyle().Margin(1, 2)

// Model holds the full TUI state. It is exported so main can construct it.
type Model struct {
	mode          string
	list          list.Model
	textInput     textinput.Model
	dirInput      textinput.Model
	files         []item
	loading       bool
	rootPath      string
	errorMessage  string
	gridCols      int
	cursor        int
	width         int
	height        int
	noThumbs      bool
	config        config.AppConfig
	historyDirs   []string
	historyCursor int
	prevMode      string

	// Sort + delete-confirmation state.
	sortMode         string
	deleteTarget     string
	deletePermanent  bool

	// Active scan channels, kept on the model so subsequent fileFoundMsgs
	// drain the same scan that started them.
	scanResults <-chan scan.Result
	scanDone    <-chan struct{}
	scanCancel  context.CancelFunc
}

// New constructs a fresh Model rooted at rootPath. If a cache exists for that
// root, its files are pre-loaded so the user sees immediate results.
func New(rootPath string, noThumbs bool, cfg config.AppConfig) Model {
	ti := textinput.New()
	ti.Placeholder = "Search term (empty = show all)..."
	ti.Focus()
	ti.CharLimit = 256
	ti.Width = 50

	di := textinput.New()
	di.Placeholder = "Directory path..."
	di.CharLimit = 512
	di.Width = 60

	l := list.New(nil, newItemDelegate(), 0, 0)
	l.SetFilteringEnabled(false)
	l.SetShowHelp(false)

	m := Model{
		mode:      modeSearch,
		textInput: ti,
		dirInput:  di,
		rootPath:  rootPath,
		list:      l,
		gridCols:  defaultGridCols,
		noThumbs:  noThumbs,
		config:    cfg,
		sortMode:  sortNameAsc,
	}

	if rootPath != "" {
		m.loadCachedFiles()
	}
	return m
}

func (m Model) Init() tea.Cmd {
	return textinput.Blink
}

// loadCachedFiles populates the list from the on-disk scan cache for m.rootPath.
// Used at startup and after a directory switch.
func (m *Model) loadCachedFiles() {
	c, err := cache.Load(m.rootPath)
	if err != nil {
		logger.Logf("loadCachedFiles: no cache for %s: %v", m.rootPath, err)
		return
	}
	m.files = nil
	for _, path := range c.Files {
		thumbPath := ""
		if !m.noThumbs {
			if t, ok := c.Thumbnails[path]; ok {
				thumbPath = t
			}
		}
		mt := c.ModTimes[path]
		m.files = append(m.files, item{
			title:         filepath.Base(path),
			desc:          path,
			path:          path,
			thumbnailPath: thumbPath,
			modTime:       mt,
		})
	}
	items := make([]list.Item, len(m.files))
	for i, f := range m.files {
		items[i] = f
	}
	m.list.SetItems(items)
	logger.Logf("loadCachedFiles: %d items from cache", len(m.files))
}

// cancelScan stops any running scan goroutine, if one is active.
func (m *Model) cancelScan() {
	if m.scanCancel != nil {
		m.scanCancel()
		m.scanCancel = nil
	}
}

// selectedItem returns the currently focused item in list or grid mode.
func (m Model) selectedItem() (item, bool) {
	if m.mode == modeList {
		if sel := m.list.SelectedItem(); sel != nil {
			return sel.(item), true
		}
		return item{}, false
	}
	if m.cursor >= 0 && m.cursor < len(m.files) {
		return m.files[m.cursor], true
	}
	return item{}, false
}
