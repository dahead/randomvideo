package tui

import (
	"fmt"
	"math/rand/v2"
	"os"
	"strings"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"

	"randomvideo/internal/config"
	"randomvideo/internal/logger"
	"randomvideo/internal/osutil"
	"randomvideo/internal/scan"
)

// handleKey is the top-level key dispatcher. It applies a few global shortcuts
// (Ctrl+C, ?, /, F7) before delegating to per-mode handlers.
func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	if key == "ctrl+c" {
		return m, tea.Quit
	}

	// Help mode: any key closes.
	if m.mode == modeHelp {
		m.mode = m.prevMode
		return m, nil
	}

	if m.mode == modeOverlay {
		// Any key closes the shortcut overlay.
		m.mode = m.prevMode
		return m, nil
	}

	if m.mode == modeConfirmDelete {
		return m.handleConfirmDeleteKey(key)
	}

	if m.mode == modeHistory {
		return m.handleHistoryKey(key)
	}
	if m.mode == modeDirInput {
		return m.handleDirInputKey(msg, key)
	}

	// Global shortcuts available in search, list, and grid.
	switch key {
	case "?":
		m.prevMode = m.mode
		m.mode = modeHelp
		return m, nil
	case "/":
		m.prevMode = m.mode
		m.mode = modeDirInput
		m.dirInput.SetValue("")
		m.dirInput.Focus()
		return m, nil
	case "f7":
		m.openHistory()
		return m, nil
	case "i":
		if m.mode == modeList || m.mode == modeGrid {
			m.prevMode = m.mode
			m.mode = modeOverlay
			return m, nil
		}
	}

	if m.mode == modeSearch {
		return m.handleSearchKey(msg, key)
	}

	// List/Grid shared keys.
	if cmd, handled, model := m.handleListGridShared(key); handled {
		return model, cmd
	}

	if m.mode == modeGrid {
		return m.handleGridNav(key)
	}
	if m.mode == modeList {
		var cmd tea.Cmd
		m.list, cmd = m.list.Update(msg)
		m.cursor = m.list.Index()
		return m, cmd
	}
	return m, nil
}

func (m *Model) openHistory() {
	dirs := config.LoadLastDirs()
	if len(dirs) == 0 {
		m.errorMessage = "No history yet."
		return
	}
	m.historyDirs = dirs
	m.historyCursor = 0
	m.prevMode = m.mode
	m.mode = modeHistory
	m.errorMessage = ""
}

func (m Model) handleHistoryKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "q", "esc":
		if m.prevMode == "" {
			return m, tea.Quit
		}
		m.mode = m.prevMode
	case "up", "k":
		if m.historyCursor > 0 {
			m.historyCursor--
		}
	case "down", "j":
		if m.historyCursor < len(m.historyDirs)-1 {
			m.historyCursor++
		}
	case "enter":
		if m.historyCursor < len(m.historyDirs) {
			chosen := m.historyDirs[m.historyCursor]
			if _, err := os.Stat(chosen); os.IsNotExist(err) {
				config.RemoveLastDir(chosen)
				m.historyDirs = config.LoadLastDirs()
				m.historyCursor = 0
				m.errorMessage = fmt.Sprintf("Removed (not found): %s", chosen)
				return m, nil
			}
			return m.switchDir(chosen)
		}
	}
	return m, nil
}

func (m Model) handleDirInputKey(msg tea.KeyMsg, key string) (tea.Model, tea.Cmd) {
	switch key {
	case "esc":
		m.mode = m.prevMode
		m.dirInput.SetValue("")
		return m, nil
	case "enter":
		newDir := strings.TrimSpace(m.dirInput.Value())
		m.dirInput.SetValue("")
		if newDir == "" {
			m.mode = m.prevMode
			return m, nil
		}
		if _, err := os.Stat(newDir); os.IsNotExist(err) {
			m.errorMessage = fmt.Sprintf("Path not found: %s", newDir)
			m.mode = m.prevMode
			return m, nil
		}
		return m.switchDir(newDir)
	default:
		var cmd tea.Cmd
		m.dirInput, cmd = m.dirInput.Update(msg)
		return m, cmd
	}
}

func (m Model) handleSearchKey(msg tea.KeyMsg, key string) (tea.Model, tea.Cmd) {
	switch key {
	case "esc":
		return m, tea.Quit
	case "enter":
		m.mode = modeList
		m.loading = true
		m.errorMessage = ""
		m.files = nil
		m.list.SetItems(nil)
		config.AddLastDir(m.rootPath)
		m.cancelScan()
		logger.Logf("search: root=%s term=%q", m.rootPath, m.textInput.Value())
		cmd, results, done, cancel := scan.Start(m.rootPath, m.textInput.Value(), m.config)
		m.scanResults = results
		m.scanDone = done
		m.scanCancel = cancel
		return m, cmd
	default:
		var cmd tea.Cmd
		m.textInput, cmd = m.textInput.Update(msg)
		return m, cmd
	}
}

// handleListGridShared returns (cmd, true, model) when it handled the key.
// If false, the caller should continue dispatching for mode-specific keys.
func (m Model) handleListGridShared(key string) (tea.Cmd, bool, tea.Model) {
	switch key {
	case "q":
		return tea.Quit, true, m

	case "esc":
		m.mode = modeSearch
		m.loading = false
		m.textInput.Focus()
		return nil, true, m

	case "tab":
		if m.mode == modeList {
			m.mode = modeGrid
			m.cursor = m.list.Index()
		} else {
			m.mode = modeList
		}
		return nil, true, m

	case "-":
		if m.gridCols > minGridCols {
			m.gridCols--
		}
		return nil, true, m

	case "=":
		if m.gridCols < maxGridCols {
			m.gridCols++
		}
		return nil, true, m

	case "s", "S":
		rand.Shuffle(len(m.files), func(i, j int) {
			m.files[i], m.files[j] = m.files[j], m.files[i]
		})
		items := make([]list.Item, len(m.files))
		for i, f := range m.files {
			items[i] = f
		}
		m.list.SetItems(items)
		return nil, true, m

	case "o", "O":
		m.sortMode = nextSortMode(m.sortMode)
		m.applySort()
		logger.Logf("sort: %s", m.sortMode)
		return nil, true, m

	case "delete":
		if f, ok := m.selectedItem(); ok {
			m.deleteTarget = f.path
			m.deletePermanent = false
			m.prevMode = m.mode
			m.mode = modeConfirmDelete
		}
		return nil, true, m

	case "shift+delete":
		if f, ok := m.selectedItem(); ok {
			m.deleteTarget = f.path
			m.deletePermanent = true
			m.prevMode = m.mode
			m.mode = modeConfirmDelete
		}
		return nil, true, m

	case "R":
		if len(m.files) > 0 {
			f := m.files[rand.IntN(len(m.files))]
			logger.Logf("random open: %s", f.path)
			if err := osutil.OpenFile(f.path); err != nil {
				m.errorMessage = fmt.Sprintf("Error opening file: %v", err)
				logger.Logf("random open error: %v", err)
			}
		}
		return nil, true, m

	case "f5":
		m.files = nil
		m.list.SetItems(nil)
		m.loading = true
		m.errorMessage = ""
		m.textInput.SetValue("")
		m.cancelScan()
		logger.Logf("f5 rescan: %s", m.rootPath)
		cmd, results, done, cancel := scan.Start(m.rootPath, "", m.config)
		m.scanResults = results
		m.scanDone = done
		m.scanCancel = cancel
		return cmd, true, m

	case "f6":
		if f, ok := m.selectedItem(); ok {
			logger.Logf("open file manager: %s", f.path)
			if err := osutil.OpenManager(f.path); err != nil {
				m.errorMessage = fmt.Sprintf("Error: %v", err)
			}
		}
		return nil, true, m

	case "enter":
		if f, ok := m.selectedItem(); ok {
			logger.Logf("open file: %s", f.path)
			if err := osutil.OpenFile(f.path); err != nil {
				m.errorMessage = fmt.Sprintf("Error opening file: %v", err)
			}
		}
		return nil, true, m
	}
	return nil, false, m
}

func (m Model) handleConfirmDeleteKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "y", "Y", "enter":
		path := m.deleteTarget
		permanent := m.deletePermanent
		m.deleteTarget = ""
		m.mode = m.prevMode

		var err error
		if permanent {
			err = osutil.DeletePermanently(path)
		} else {
			err = osutil.MoveToTrash(path)
		}
		if err != nil {
			m.errorMessage = fmt.Sprintf("Delete failed: %v", err)
			logger.Logf("delete error: %s permanent=%v err=%v", path, permanent, err)
			return m, nil
		}
		logger.Logf("deleted: %s permanent=%v", path, permanent)
		for i, f := range m.files {
			if f.path == path {
				m.removeFileAt(i)
				break
			}
		}
		return m, nil
	case "n", "N", "esc", "q":
		m.deleteTarget = ""
		m.deletePermanent = false
		m.mode = m.prevMode
		return m, nil
	}
	return m, nil
}

func (m Model) handleGridNav(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "up", "k":
		if m.cursor >= m.gridCols {
			m.cursor -= m.gridCols
		}
	case "down", "j":
		if m.cursor+m.gridCols < len(m.files) {
			m.cursor += m.gridCols
		}
	case "left":
		if m.cursor > 0 {
			m.cursor--
		}
	case "right", "l":
		if m.cursor < len(m.files)-1 {
			m.cursor++
		}
	}
	return m, nil
}
