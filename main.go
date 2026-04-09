package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"image"
	_ "image/jpeg"
	_ "image/png"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/nfnt/resize"
)

const (
	CacheDir              = ".rv_cache"
	ThumbsDir             = "thumbs"
	LastDirConfigFilename = "last_dirs.json"

	maxScanWorkers  = 8
	maxThumbWorkers = 3
	maxLastDirs     = 10

	// UI modes
	modeHistory  = "history"  // showing last-dirs picker
	modeDirInput = "dirInput" // typing a new directory path
	modeSearch   = "search"   // typing search term
	modeList     = "list"     // browsing results in list view
	modeGrid     = "grid"     // browsing results in grid view
)

// ======= LAST DIRS =======

func getLastDirsPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.TempDir()
	}
	cacheDir := filepath.Join(home, CacheDir)
	_ = os.MkdirAll(cacheDir, 0755)
	return filepath.Join(cacheDir, LastDirConfigFilename)
}

func loadLastDirs() []string {
	data, err := os.ReadFile(getLastDirsPath())
	if err != nil {
		return nil
	}
	var dirs []string
	if err := json.Unmarshal(data, &dirs); err != nil {
		return nil
	}
	return dirs
}

func saveLastDirs(dirs []string) {
	data, _ := json.Marshal(dirs)
	_ = os.WriteFile(getLastDirsPath(), data, 0644)
}

func addLastDir(dir string) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	dirs := loadLastDirs()
	var filtered []string
	for _, d := range dirs {
		if d != abs {
			filtered = append(filtered, d)
		}
	}
	filtered = append([]string{abs}, filtered...)
	if len(filtered) > maxLastDirs {
		filtered = filtered[:maxLastDirs]
	}
	saveLastDirs(filtered)
}

func removeLastDir(dir string) {
	dirs := loadLastDirs()
	var filtered []string
	for _, d := range dirs {
		if d != dir {
			filtered = append(filtered, d)
		}
	}
	saveLastDirs(filtered)
}

// ======= THUMBNAIL =======

func renderThumbnail(path string, width, height uint) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()

	img, _, err := image.Decode(f)
	if err != nil {
		return ""
	}

	img = resize.Thumbnail(width, height, img, resize.Lanczos3)
	bounds := img.Bounds()
	w := bounds.Max.X
	h := bounds.Max.Y

	var b strings.Builder
	for y := 0; y < h; y += 2 {
		for x := 0; x < w; x++ {
			c1 := img.At(x, y)
			r1, g1, b1, _ := c1.RGBA()
			var r2, g2, b2 uint32
			if y+1 < h {
				c2 := img.At(x, y+1)
				r2, g2, b2, _ = c2.RGBA()
			}
			style := lipgloss.NewStyle().
				Foreground(lipgloss.Color(fmt.Sprintf("#%02x%02x%02x", r1>>8, g1>>8, b1>>8))).
				Background(lipgloss.Color(fmt.Sprintf("#%02x%02x%02x", r2>>8, g2>>8, b2>>8)))
			b.WriteString(style.Render("▀"))
		}
		if y+2 < h {
			b.WriteString("\n")
		}
	}
	return b.String()
}

var docStyle = lipgloss.NewStyle().Margin(1, 2)

// ======= FILE ITEM =======

type item struct {
	title, desc   string
	path          string
	thumbnailPath string
}

func (i item) Title() string       { return i.title }
func (i item) Description() string { return i.desc }
func (i item) FilterValue() string { return i.title }

// ======= CACHE =======

type CacheData struct {
	RootPath   string            `json:"root_path"`
	Files      []string          `json:"files"`
	Thumbnails map[string]string `json:"thumbnails"`
	LastScan   time.Time         `json:"last_scan"`
}

func getThumbnailPath(filePath string) string {
	hash := sha256.Sum256([]byte(filePath))
	hashStr := hex.EncodeToString(hash[:16])
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.TempDir()
	}
	thumbDir := filepath.Join(home, CacheDir, ThumbsDir)
	_ = os.MkdirAll(thumbDir, 0755)
	return filepath.Join(thumbDir, fmt.Sprintf("%s.jpg", hashStr))
}

func generateThumbnail(filePath string) (string, error) {
	thumbPath := getThumbnailPath(filePath)
	if _, err := os.Stat(thumbPath); err == nil {
		return thumbPath, nil
	}

	ext := strings.ToLower(filepath.Ext(filePath))
	var cmd *exec.Cmd

	// Todo: put into consts and map here
	videoExts := map[string]bool{".mp4": true, ".mkv": true, ".avi": true, ".mov": true, ".wmv": true, ".flv": true}

	// Todo: put into consts and map here
	imageExts := map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".bmp": true, ".webp": true}

	if videoExts[ext] {
		probe := exec.Command("ffprobe", "-v", "quiet", "-print_format", "json", "-show_format", filePath)
		out, err := probe.Output()
		if err != nil {
			return "", fmt.Errorf("ffprobe failed: %w", err)
		}
		var result struct {
			Format struct {
				Duration string `json:"duration"`
			} `json:"format"`
		}
		if err := json.Unmarshal(out, &result); err != nil {
			return "", fmt.Errorf("ffprobe parse failed: %w", err)
		}
		duration, err := strconv.ParseFloat(result.Format.Duration, 64)
		if err != nil {
			return "", fmt.Errorf("duration parse failed: %w", err)
		}
		ss := fmt.Sprintf("%.2f", duration*0.1)
		cmd = exec.Command("ffmpeg", "-y", "-ss", ss, "-i", filePath, "-vframes", "1", "-vf", "scale=120:-1", thumbPath)
	} else if imageExts[ext] {
		cmd = exec.Command("ffmpeg", "-y", "-i", filePath, "-vf", "scale=120:-1", thumbPath)
	} else {
		return "", fmt.Errorf("unsupported format: %s", ext)
	}

	if err := cmd.Run(); err != nil {
		return "", err
	}
	return thumbPath, nil
}

func getCachePath(root string) string {
	absPath, _ := filepath.Abs(root)
	hash := sha256.Sum256([]byte(absPath))
	hashStr := hex.EncodeToString(hash[:8])
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.TempDir()
	}
	cacheDir := filepath.Join(home, ".rv_cache")
	_ = os.MkdirAll(cacheDir, 0755)
	return filepath.Join(cacheDir, fmt.Sprintf("cache_%s.json", hashStr))
}

func loadCache(root string) (*CacheData, error) {
	data, err := os.ReadFile(getCachePath(root))
	if err != nil {
		return nil, err
	}
	var cache CacheData
	if err := json.Unmarshal(data, &cache); err != nil {
		return nil, err
	}
	return &cache, nil
}

func saveCache(root string, files []string) error {
	cache := CacheData{
		RootPath:   root,
		Files:      files,
		Thumbnails: make(map[string]string),
		LastScan:   time.Now(),
	}
	data, err := json.Marshal(cache)
	if err != nil {
		return err
	}
	return os.WriteFile(getCachePath(root), data, 0644)
}

// ======= ITEM DELEGATE =======

type itemDelegate struct{ list.DefaultDelegate }

func (d itemDelegate) Render(w io.Writer, m list.Model, index int, listItem list.Item) {
	i, ok := listItem.(item)
	if !ok {
		return
	}

	titleStyle := lipgloss.NewStyle().Bold(true)
	descStyle := lipgloss.NewStyle()
	selectedStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("170"))

	if index == m.Index() {
		titleStyle = titleStyle.Foreground(lipgloss.Color("170"))
		descStyle = descStyle.Foreground(lipgloss.Color("170"))
	}

	var thumbStr string
	if i.thumbnailPath != "" {
		thumbStr = renderThumbnail(i.thumbnailPath, 12, 8)
	} else {
		thumbStr = "        \n        \n        \n        "
	}

	lines := strings.Split(thumbStr, "\n")
	title := titleStyle.Render(i.title)
	desc := descStyle.Render(i.desc)

	var out strings.Builder
	for idx, line := range lines {
		out.WriteString(line)
		out.WriteString("  ")
		if idx == 0 {
			if index == m.Index() {
				out.WriteString(selectedStyle.Render("> "))
			} else {
				out.WriteString("  ")
			}
			out.WriteString(title)
		} else if idx == 1 {
			out.WriteString("    ")
			out.WriteString(desc)
		}
		out.WriteString("\n")
	}
	fmt.Fprintf(w, "%s", out.String())
}

func (d itemDelegate) Height() int  { return 4 }
func (d itemDelegate) Spacing() int { return 1 }
func newItemDelegate() itemDelegate { return itemDelegate{list.NewDefaultDelegate()} }

// ======= MESSAGES =======

type fileFoundMsg item
type errorMsg error
type thumbnailMsg struct {
	path  string
	thumb string
}

// ======= MODEL =======

type model struct {
	mode         string
	list         list.Model
	textInput    textinput.Model // search term
	dirInput     textinput.Model // open-dir prompt
	files        []item
	loading      bool
	rootPath     string
	errorMessage string
	gridCols     int
	cursor       int
	width        int
	height       int
	noThumbs     bool
	// history picker state
	historyDirs   []string
	historyCursor int
	prevMode      string // mode to return to when closing history
}

func newModel(rootPath string, noThumbs bool, startMode string) model {
	ti := textinput.New()
	ti.Placeholder = "Search term (empty = show all)..."
	ti.Focus()
	ti.CharLimit = 256
	ti.Width = 50

	di := textinput.New()
	di.Placeholder = "Directory path..."
	di.CharLimit = 512
	di.Width = 60

	m := model{
		mode:      startMode,
		textInput: ti,
		dirInput:  di,
		rootPath:  rootPath,
		list:      list.New(nil, newItemDelegate(), 0, 0),
		gridCols:  4,
		noThumbs:  noThumbs,
	}

	if rootPath != "" {
		cache, err := loadCache(rootPath)
		if err == nil {
			for _, path := range cache.Files {
				thumb := ""
				if t, ok := cache.Thumbnails[path]; ok {
					thumb = t
				}
				fi := item{
					title:         filepath.Base(path),
					desc:          path,
					path:          path,
					thumbnailPath: thumb,
				}
				m.files = append(m.files, fi)
			}
			items := make([]list.Item, len(m.files))
			for i, f := range m.files {
				items[i] = f
			}
			m.list.SetItems(items)
		}
	}

	return m
}

func (m model) Init() tea.Cmd {
	return textinput.Blink
}

// ======= COMMANDS =======

func searchCmd(root, term string) tea.Cmd {
	return func() tea.Msg {
		results := make(chan item, 100)
		done := make(chan struct{})
		thumbJobs := make(chan string, 100)
		thumbOut := make(chan thumbnailMsg, 100)

		go findFilesConcurrent(root, term, results, done)
		startThumbnailWorkers(thumbJobs, thumbOut)

		return func() tea.Msg {
			select {
			case f, ok := <-results:
				if ok {
					return fileFoundMsg(f)
				}
			case t := <-thumbOut:
				return t
			case <-done:
				return nil
			}
			return nil
		}
	}
}

// ======= UPDATE =======

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {

	case tea.WindowSizeMsg:
		h, v := docStyle.GetFrameSize()
		m.width = msg.Width - h
		m.height = msg.Height - v
		m.list.SetSize(m.width, m.height)
		return m, nil

	case fileFoundMsg:
		f := item(msg)
		m.files = append(m.files, f)
		m.list.InsertItem(len(m.files)-1, f)

		if !m.noThumbs {
			fCopy := f
			go func() {
				thumb, err := generateThumbnail(fCopy.path)
				if err != nil {
					return
				}
				_ = func() tea.Msg {
					return thumbnailMsg{path: fCopy.path, thumb: thumb}
				}()
			}()
		}

		cache, err := loadCache(m.rootPath)
		if err != nil {
			cache = &CacheData{RootPath: m.rootPath, Files: []string{}, Thumbnails: make(map[string]string)}
		}
		cache.Files = append(cache.Files, f.path)
		_ = saveCache(m.rootPath, cache.Files)
		return m, nil

	case thumbnailMsg:
		for i, f := range m.files {
			if f.path == msg.path {
				m.files[i].thumbnailPath = msg.thumb
				m.list.SetItem(i, m.files[i])
				cache, err := loadCache(m.rootPath)
				if err != nil {
					cache = &CacheData{RootPath: m.rootPath, Files: []string{}, Thumbnails: make(map[string]string)}
				}
				cache.Thumbnails[f.path] = msg.thumb
				_ = saveCache(m.rootPath, cache.Files)
				break
			}
		}
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)
	}

	// delegate to sub-components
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

func (m model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	// --- Global quit ---
	if key == "ctrl+c" {
		return m, tea.Quit
	}

	// --- History picker mode ---
	if m.mode == modeHistory {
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
					removeLastDir(chosen)
					// refresh list
					m.historyDirs = loadLastDirs()
					m.historyCursor = 0
					m.errorMessage = fmt.Sprintf("Removed (not found): %s", chosen)
					return m, nil
				}
				return m.switchDir(chosen)
			}
		}
		return m, nil
	}

	// --- Dir input mode ---
	if m.mode == modeDirInput {
		switch key {
		case "esc":
			m.mode = m.prevMode
			m.dirInput.SetValue("")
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
		return m, nil
	}

	// --- Search mode ---
	if m.mode == modeSearch {
		switch key {
		case "esc", "q":
			return m, tea.Quit
		case "enter":
			m.mode = modeList
			m.loading = true
			m.errorMessage = ""
			addLastDir(m.rootPath)
			return m, searchCmd(m.rootPath, m.textInput.Value())
		default:
			var cmd tea.Cmd
			m.textInput, cmd = m.textInput.Update(msg)
			return m, cmd
		}
	}

	// --- List / Grid shared keys ---
	switch key {
	case "q":
		return m, tea.Quit

	case "esc":
		// back to search
		m.mode = modeSearch
		m.loading = false
		m.textInput.Focus()
		return m, nil

	case "o":
		// open dir prompt
		m.prevMode = m.mode
		m.mode = modeDirInput
		m.dirInput.SetValue("")
		m.dirInput.Focus()
		return m, nil

	case "h":
		// show history
		dirs := loadLastDirs()
		if len(dirs) == 0 {
			m.errorMessage = "No history yet."
			return m, nil
		}
		m.historyDirs = dirs
		m.historyCursor = 0
		m.prevMode = m.mode
		m.mode = modeHistory
		m.errorMessage = ""
		return m, nil

	case "tab":
		if m.mode == modeList {
			m.mode = modeGrid
			m.cursor = m.list.Index()
		} else {
			m.mode = modeList
		}
		return m, nil

	case "-":
		if m.gridCols > 1 {
			m.gridCols--
		}
		return m, nil

	case "=":
		if m.gridCols < 12 {
			m.gridCols++
		}
		return m, nil

	case "r":
		rand.Shuffle(len(m.files), func(i, j int) {
			m.files[i], m.files[j] = m.files[j], m.files[i]
		})
		items := make([]list.Item, len(m.files))
		for i, f := range m.files {
			items[i] = f
		}
		m.list.SetItems(items)
		return m, nil

	case "R":
		if len(m.files) > 0 {
			f := m.files[rand.IntN(len(m.files))]
			if err := openFile(f.path); err != nil {
				m.errorMessage = fmt.Sprintf("Error opening file: %v", err)
			}
		}
		return m, nil

	case "O":
		// open file manager for selected item
		var f item
		if m.mode == modeList {
			if sel := m.list.SelectedItem(); sel != nil {
				f = sel.(item)
			}
		} else if m.cursor < len(m.files) {
			f = m.files[m.cursor]
		}
		if f.path != "" {
			if err := openFileManager(f.path); err != nil {
				m.errorMessage = fmt.Sprintf("Error: %v", err)
			}
		}
		return m, nil

	case "enter":
		var f item
		if m.mode == modeList {
			if sel := m.list.SelectedItem(); sel != nil {
				f = sel.(item)
			}
		} else if m.cursor < len(m.files) {
			f = m.files[m.cursor]
		}
		if f.path != "" {
			if err := openFile(f.path); err != nil {
				m.errorMessage = fmt.Sprintf("Error opening file: %v", err)
			}
		}
		return m, nil
	}

	// --- Grid navigation ---
	if m.mode == modeGrid {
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

	// --- List mode: delegate to bubbles list ---
	if m.mode == modeList {
		var cmd tea.Cmd
		m.list, cmd = m.list.Update(msg)
		m.cursor = m.list.Index()
		return m, cmd
	}

	return m, nil
}

// switchDir resets state and transitions to modeSearch for the new directory.
func (m model) switchDir(dir string) (tea.Model, tea.Cmd) {
	abs, _ := filepath.Abs(dir)
	m.rootPath = abs
	m.files = nil
	m.list.SetItems(nil)
	m.cursor = 0
	m.errorMessage = ""
	m.loading = false
	m.mode = modeSearch
	m.textInput.SetValue("")
	m.textInput.Focus()
	addLastDir(abs)

	// reload cache for new dir
	cache, err := loadCache(abs)
	if err == nil {
		for _, path := range cache.Files {
			thumb := ""
			if t, ok := cache.Thumbnails[path]; ok {
				thumb = t
			}
			fi := item{title: filepath.Base(path), desc: path, path: path, thumbnailPath: thumb}
			m.files = append(m.files, fi)
		}
		items := make([]list.Item, len(m.files))
		for i, f := range m.files {
			items[i] = f
		}
		m.list.SetItems(items)
	}

	return m, nil
}

// ======= VIEW =======

func (m model) View() string {
	hlStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("170"))
	errStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("196"))

	switch m.mode {

	case modeHistory:
		var b strings.Builder
		b.WriteString(lipgloss.NewStyle().Bold(true).Render("Recent directories:"))
		b.WriteString("\n\n")
		for i, dir := range m.historyDirs {
			if i == m.historyCursor {
				b.WriteString(hlStyle.Bold(true).Render(fmt.Sprintf(" > %s", dir)))
			} else {
				b.WriteString(fmt.Sprintf("   %s", dir))
			}
			b.WriteString("\n")
		}
		if m.errorMessage != "" {
			b.WriteString("\n" + errStyle.Render(m.errorMessage) + "\n")
		}
		b.WriteString("\n↑/↓: navigate | Enter: open | Esc: back | q: quit")
		return docStyle.Render(b.String())

	case modeDirInput:
		return docStyle.Render(fmt.Sprintf(
			"Open directory:\n\n%s\n\n%s",
			m.dirInput.View(),
			"Enter: confirm | Esc: cancel",
		))

	case modeSearch:
		errLine := ""
		if m.errorMessage != "" {
			errLine = "\n" + errStyle.Render(m.errorMessage)
		}
		return docStyle.Render(fmt.Sprintf(
			"Directory: %s\n\nSearch (empty = all):\n%s\n\n%s%s",
			m.rootPath,
			m.textInput.View(),
			"Enter: search | o: open dir | h: history | q: quit",
			errLine,
		))

	case modeList:
		status := ""
		if m.loading {
			status = fmt.Sprintf("Scanning %s...\n\n", m.rootPath)
		}
		errLine := ""
		if m.errorMessage != "" {
			errLine = errStyle.Render(m.errorMessage) + "\n"
		}
		hint := hlStyle.Render("Enter") + ":open  " +
			hlStyle.Render("Tab") + ":grid  " +
			hlStyle.Render("o") + ":dir  " +
			hlStyle.Render("h") + ":history  " +
			hlStyle.Render("O") + ":filemanager  " +
			hlStyle.Render("R") + ":random  " +
			hlStyle.Render("Esc") + ":search  " +
			hlStyle.Render("q") + ":quit"
		return docStyle.Render(status + errLine + m.list.View() + "\n" + hint)

	case modeGrid:
		errLine := ""
		if m.errorMessage != "" {
			errLine = errStyle.Render(m.errorMessage) + "\n"
		}
		return docStyle.Render(errLine + m.renderGrid())
	}

	return ""
}

// ======= GRID =======

const thumbCellWidth = 12

func (m model) renderGrid() string {
	if len(m.files) == 0 {
		return "No files found"
	}

	hlStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("170"))
	borderTop := hlStyle.Render("┌" + strings.Repeat("─", thumbCellWidth) + "┐")
	borderBot := hlStyle.Render("└" + strings.Repeat("─", thumbCellWidth) + "┘")
	blankThumb := strings.Repeat(" ", thumbCellWidth)

	cellWidth := thumbCellWidth
	available := m.width - m.gridCols
	if available > 0 {
		if w := available / m.gridCols; w > cellWidth {
			cellWidth = w
		}
	}
	maxNameLen := cellWidth - 2
	if maxNameLen < 2 {
		maxNameLen = 2
	}

	itemHeight := 7 // top-border + 4 thumb + bot-border + name
	maxRows := (m.height - 4) / itemHeight
	if maxRows < 1 {
		maxRows = 1
	}

	cursorRow := m.cursor / m.gridCols
	totalRows := (len(m.files) + m.gridCols - 1) / m.gridCols
	startRow := cursorRow - maxRows/2
	if startRow < 0 {
		startRow = 0
	}
	if startRow+maxRows > totalRows {
		startRow = totalRows - maxRows
		if startRow < 0 {
			startRow = 0
		}
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("Grid %d×  [%d/%d]  Tab:list  -/+:cols  r:shuffle  R:random  o:dir  h:history  q:quit\n\n",
		m.gridCols, m.cursor+1, len(m.files)))

	for row := startRow; row < startRow+maxRows && row < totalRows; row++ {
		// top border row
		for col := 0; col < m.gridCols; col++ {
			idx := row*m.gridCols + col
			if idx >= len(m.files) {
				break
			}
			if idx == m.cursor {
				b.WriteString(borderTop)
			} else {
				b.WriteString(strings.Repeat(" ", thumbCellWidth+2))
			}
			b.WriteString(" ")
		}
		b.WriteString("\n")

		// thumbnail lines
		for thumbLine := 0; thumbLine < 4; thumbLine++ {
			for col := 0; col < m.gridCols; col++ {
				idx := row*m.gridCols + col
				if idx >= len(m.files) {
					break
				}
				f := m.files[idx]
				var thumbLines []string
				if f.thumbnailPath != "" {
					thumbLines = strings.Split(renderThumbnail(f.thumbnailPath, thumbCellWidth, 8), "\n")
				}
				line := blankThumb
				if thumbLine < len(thumbLines) && thumbLines[thumbLine] != "" {
					line = thumbLines[thumbLine]
				}
				if idx == m.cursor {
					b.WriteString(hlStyle.Render("│"))
					b.WriteString(line)
					b.WriteString(hlStyle.Render("│"))
				} else {
					b.WriteString(" ")
					b.WriteString(line)
					b.WriteString(" ")
				}
				b.WriteString(" ")
			}
			b.WriteString("\n")
		}

		// bottom border row
		for col := 0; col < m.gridCols; col++ {
			idx := row*m.gridCols + col
			if idx >= len(m.files) {
				break
			}
			if idx == m.cursor {
				b.WriteString(borderBot)
			} else {
				b.WriteString(strings.Repeat(" ", thumbCellWidth+2))
			}
			b.WriteString(" ")
		}
		b.WriteString("\n")

		// filename row
		for col := 0; col < m.gridCols; col++ {
			idx := row*m.gridCols + col
			if idx >= len(m.files) {
				break
			}
			f := m.files[idx]
			name := filepath.Base(f.path)
			if cellWidth <= 10 {
				name = strings.TrimSuffix(name, filepath.Ext(name))
			}
			if len(name) > maxNameLen {
				name = name[:maxNameLen-2] + ".."
			}
			for len(name) < maxNameLen {
				name += " "
			}
			cell := " " + name + " "
			if idx == m.cursor {
				b.WriteString(hlStyle.Bold(true).Render(cell))
			} else {
				b.WriteString(cell)
			}
			b.WriteString(" ")
		}
		b.WriteString("\n")
	}

	if m.cursor >= 0 && m.cursor < len(m.files) {
		b.WriteString(fmt.Sprintf("\n%s\n", m.files[m.cursor].title))
	}
	return b.String()
}

// ======= FILE SCAN =======

func findFilesConcurrent(root, term string, results chan<- item, done chan<- struct{}) {
	term = strings.ToLower(term)
	extensions := map[string]bool{
		".mp4": true, ".mkv": true, ".avi": true, ".mov": true, ".wmv": true, ".flv": true,
		".jpg": true, ".jpeg": true, ".png": true, ".bmp": true, ".webp": true,
	}
	jobs := make(chan string, 100)
	var wg sync.WaitGroup

	for i := 0; i < maxScanWorkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for path := range jobs {
				entries, err := os.ReadDir(path)
				if err != nil {
					continue
				}
				for _, entry := range entries {
					fullPath := filepath.Join(path, entry.Name())
					if entry.IsDir() {
						jobs <- fullPath
					} else {
						ext := strings.ToLower(filepath.Ext(entry.Name()))
						if extensions[ext] && strings.Contains(strings.ToLower(entry.Name()), term) {
							results <- item{
								title: entry.Name(),
								desc:  fullPath,
								path:  fullPath,
							}
						}
					}
				}
			}
		}()
	}

	go func() { jobs <- root }()
	go func() {
		wg.Wait()
		close(results)
		done <- struct{}{}
	}()
}

func startThumbnailWorkers(files <-chan string, out chan<- thumbnailMsg) {
	for i := 0; i < maxThumbWorkers; i++ {
		go func() {
			for path := range files {
				if thumb, err := generateThumbnail(path); err == nil {
					out <- thumbnailMsg{path: path, thumb: thumb}
				}
			}
		}()
	}
}

// ======= OPEN =======

func openFile(path string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", path)
	case "darwin":
		cmd = exec.Command("open", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}
	return cmd.Start()
}

func openFileManager(path string) error {
	dir := filepath.Dir(path)
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("explorer", "/select,", filepath.FromSlash(path))
	case "darwin":
		cmd = exec.Command("open", "-R", path)
	default:
		cmd = exec.Command("xdg-open", dir)
	}
	return cmd.Start()
}

// ======= MAIN =======

func main() {
	noThumbs := false
	rootPath := ""

	for _, arg := range os.Args[1:] {
		if arg == "--no-thumbs" {
			noThumbs = true
		} else {
			rootPath = arg
		}
	}

	var startMode string

	if rootPath != "" {
		// Path given: validate, save, start at search screen
		if _, err := os.Stat(rootPath); os.IsNotExist(err) {
			fmt.Fprintf(os.Stderr, "Error: path does not exist: %s\n", rootPath)
			os.Exit(1)
		}
		abs, _ := filepath.Abs(rootPath)
		rootPath = abs
		addLastDir(rootPath)
		startMode = modeSearch
	} else {
		// No path: check history
		dirs := loadLastDirs()
		if len(dirs) == 0 {
			fmt.Fprintln(os.Stderr, "Usage: randomvideo [--no-thumbs] <path>")
			os.Exit(1)
		}
		// Start directly in history picker
		startMode = modeHistory
	}

	m := newModel(rootPath, noThumbs, startMode)
	if startMode == modeHistory {
		m.historyDirs = loadLastDirs()
		m.historyCursor = 0
		m.prevMode = "" // quitting history with no prevMode = exit
	}

	p := tea.NewProgram(m, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}
