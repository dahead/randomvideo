package tui

import (
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"

	"randomvideo/internal/cache"
	"randomvideo/internal/logger"
	"randomvideo/internal/scan"
	"randomvideo/internal/thumb"
)

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {

	case tea.WindowSizeMsg:
		h, v := docStyle.GetFrameSize()
		m.width = msg.Width - h
		m.height = msg.Height - v
		m.list.SetSize(m.width, m.height)
		return m, nil

	case scan.FileFoundMsg:
		return m.handleFileFound(msg)

	case scan.DoneMsg:
		return m.handleScanDone()

	case thumb.RenderedMsg:
		return m.handleThumbRendered(msg)

	case tea.MouseMsg:
		return m.handleMouse(msg)

	case tea.KeyMsg:
		return m.handleKey(msg)
	}

	// Forward non-key messages (e.g. cursor blink) to active sub-components.
	var cmd tea.Cmd
	switch m.mode {
	case modeDirInput:
		m.dirInput, cmd = m.dirInput.Update(msg)
	case modeSearch:
		m.textInput, cmd = m.textInput.Update(msg)
	case modeList:
		m.list, cmd = m.list.Update(msg)
		m.cursor = m.list.Index()
	}
	return m, cmd
}

func (m Model) handleFileFound(msg scan.FileFoundMsg) (tea.Model, tea.Cmd) {
	f := item{
		title:   msg.Title,
		desc:    msg.Path,
		path:    msg.Path,
		modTime: msg.ModTime,
	}
	m.files = append(m.files, f)
	m.list.InsertItem(len(m.files)-1, f)

	// Thumbnail generation runs as a Cmd (not a raw goroutine) so the
	// result flows back through Update as a thumb.RenderedMsg.
	var thumbCmd tea.Cmd
	if !m.noThumbs {
		fCopy := f
		cfgCopy := m.config
		thumbCmd = func() tea.Msg {
			t, err := thumb.Generate(fCopy.path, cfgCopy)
			if err != nil {
				return nil
			}
			return thumb.RenderedMsg{Path: fCopy.path, Thumb: t}
		}
	}

	// Drain the SAME channels — never start a new scan here.
	pump := scan.NextCmd(m.scanResults, m.scanDone)
	return m, tea.Batch(pump, thumbCmd)
}

func (m Model) handleScanDone() (tea.Model, tea.Cmd) {
	m.loading = false
	logger.Logf("scan done: %d files", len(m.files))

	paths := make([]string, len(m.files))
	thumbs := make(map[string]string)
	mtimes := make(map[string]time.Time)
	for i, f := range m.files {
		paths[i] = f.path
		if f.thumbnailPath != "" {
			thumbs[f.path] = f.thumbnailPath
		}
		if !f.modTime.IsZero() {
			mtimes[f.path] = f.modTime
		}
	}
	c := &cache.Data{
		RootPath:   m.rootPath,
		Files:      paths,
		Thumbnails: thumbs,
		ModTimes:   mtimes,
		LastScan:   time.Now(),
	}
	_ = cache.Save(c)
	return m, nil
}

func (m Model) handleThumbRendered(msg thumb.RenderedMsg) (tea.Model, tea.Cmd) {
	for i, f := range m.files {
		if f.path != msg.Path {
			continue
		}
		if i >= len(m.list.Items()) {
			break
		}
		m.files[i].thumbnailPath = msg.Thumb
		m.list.SetItem(i, m.files[i])
		thumb.InvalidateRender(msg.Thumb, listThumbWidth, listThumbHeight)
		break
	}
	return m, nil
}

// handleMouse intercepts wheel events so the list scrolls one item per tick
// instead of the multi-line jump bubbles.list applies by default.
func (m Model) handleMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		if m.mode == modeList {
			if idx := m.list.Index(); idx > 0 {
				m.list.Select(idx - 1)
				m.cursor = m.list.Index()
			}
			return m, nil
		}
		if m.mode == modeGrid {
			if m.cursor >= m.gridCols {
				m.cursor -= m.gridCols
			} else if m.cursor > 0 {
				m.cursor--
			}
			return m, nil
		}
	case tea.MouseButtonWheelDown:
		if m.mode == modeList {
			if idx := m.list.Index(); idx < len(m.list.Items())-1 {
				m.list.Select(idx + 1)
				m.cursor = m.list.Index()
			}
			return m, nil
		}
		if m.mode == modeGrid {
			if m.cursor+m.gridCols < len(m.files) {
				m.cursor += m.gridCols
			} else if m.cursor < len(m.files)-1 {
				m.cursor++
			}
			return m, nil
		}
	}
	return m, nil
}

// applySort reorders m.files according to m.sortMode and refreshes the list.
func (m *Model) applySort() {
	if len(m.files) == 0 {
		return
	}
	sort.SliceStable(m.files, func(i, j int) bool {
		a, b := m.files[i], m.files[j]
		switch m.sortMode {
		case sortNameAsc:
			return strings.ToLower(a.title) < strings.ToLower(b.title)
		case sortNameDesc:
			return strings.ToLower(a.title) > strings.ToLower(b.title)
		case sortDateAsc:
			return a.modTime.Before(b.modTime)
		case sortDateDesc:
			return a.modTime.After(b.modTime)
		}
		return false
	})
	items := make([]list.Item, len(m.files))
	for i, f := range m.files {
		items[i] = f
	}
	m.list.SetItems(items)
	if m.cursor >= len(m.files) {
		m.cursor = len(m.files) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
}

// removeFileAt drops the item at idx from the model state and the list view,
// then clamps cursors so they remain valid.
func (m *Model) removeFileAt(idx int) {
	if idx < 0 || idx >= len(m.files) {
		return
	}
	m.files = append(m.files[:idx], m.files[idx+1:]...)
	items := make([]list.Item, len(m.files))
	for i, f := range m.files {
		items[i] = f
	}
	m.list.SetItems(items)
	if m.cursor >= len(m.files) {
		m.cursor = len(m.files) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	if li := m.list.Index(); li >= len(m.files) && len(m.files) > 0 {
		m.list.Select(len(m.files) - 1)
	}
}

// switchDir resets state and transitions to modeSearch for the new directory.
func (m Model) switchDir(dir string) (tea.Model, tea.Cmd) {
	abs, _ := filepath.Abs(dir)
	m.cancelScan()
	m.rootPath = abs
	m.files = nil
	m.list.SetItems(nil)
	m.cursor = 0
	m.errorMessage = ""
	m.loading = false
	m.mode = modeSearch
	m.textInput.SetValue("")
	m.textInput.Focus()
	logger.Logf("switchDir: %s", abs)
	m.loadCachedFiles()
	return m, nil
}
