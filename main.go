package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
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
	ConfigFilename        = "config.json"
	LogFilename           = "rv.log"

	maxScanWorkers = 4
	maxLastDirs    = 10

	modeHistory  = "history"
	modeDirInput = "dirInput"
	modeSearch   = "search"
	modeList     = "list"
	modeGrid     = "grid"
	modeHelp     = "help"
)

var DefaultVideoExtensions = []string{
	".mp4", ".mkv", ".avi", ".mov", ".wmv", ".flv", ".webm",
}

var DefaultImageExtensions = []string{
	".jpg", ".jpeg", ".png", ".bmp", ".webp", ".gif", ".tiff",
}

const DefaultMaxCPUPercent = 50

// ======= LOGGING =======

var logger *log.Logger

func initLogger() {
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.TempDir()
	}
	cacheDir := filepath.Join(home, CacheDir)
	_ = os.MkdirAll(cacheDir, 0755)
	logPath := filepath.Join(cacheDir, LogFilename)
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		logger = log.New(io.Discard, "", 0)
		return
	}
	logger = log.New(f, "", log.LstdFlags)
	logger.Printf("=== rv started ===")
}

func logf(format string, args ...any) {
	if logger != nil {
		logger.Printf(format, args...)
	}
}

// ======= CONFIG =======

type AppConfig struct {
	VideoExtensions []string `json:"video_extensions"`
	ImageExtensions []string `json:"image_extensions"`
	MaxCPUPercent   int      `json:"max_cpu_percent"`
}

func (c AppConfig) allExtensions() map[string]bool {
	m := make(map[string]bool, len(c.VideoExtensions)+len(c.ImageExtensions))
	for _, e := range c.VideoExtensions {
		m[strings.ToLower(e)] = true
	}
	for _, e := range c.ImageExtensions {
		m[strings.ToLower(e)] = true
	}
	return m
}

func (c AppConfig) videoExtensionSet() map[string]bool {
	m := make(map[string]bool, len(c.VideoExtensions))
	for _, e := range c.VideoExtensions {
		m[strings.ToLower(e)] = true
	}
	return m
}

func (c AppConfig) imageExtensionSet() map[string]bool {
	m := make(map[string]bool, len(c.ImageExtensions))
	for _, e := range c.ImageExtensions {
		m[strings.ToLower(e)] = true
	}
	return m
}

func getConfigPath() string {
	home, _ := os.UserHomeDir()
	cacheDir := filepath.Join(home, CacheDir)
	_ = os.MkdirAll(cacheDir, 0755)
	return filepath.Join(cacheDir, ConfigFilename)
}

func loadConfig() AppConfig {
	data, err := os.ReadFile(getConfigPath())
	if err != nil {
		cfg := AppConfig{
			VideoExtensions: DefaultVideoExtensions,
			ImageExtensions: DefaultImageExtensions,
			MaxCPUPercent:   DefaultMaxCPUPercent,
		}
		saveConfig(cfg)
		logf("config: created defaults at %s", getConfigPath())
		return cfg
	}
	var cfg AppConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		logf("config: parse error: %v — using defaults", err)
		return AppConfig{VideoExtensions: DefaultVideoExtensions, ImageExtensions: DefaultImageExtensions, MaxCPUPercent: DefaultMaxCPUPercent}
	}
	if len(cfg.VideoExtensions) == 0 {
		cfg.VideoExtensions = DefaultVideoExtensions
	}
	if len(cfg.ImageExtensions) == 0 {
		cfg.ImageExtensions = DefaultImageExtensions
	}
	if cfg.MaxCPUPercent <= 0 || cfg.MaxCPUPercent > 100 {
		cfg.MaxCPUPercent = DefaultMaxCPUPercent
	}
	logf("config: loaded, video=%v image=%v cpu=%d%%", cfg.VideoExtensions, cfg.ImageExtensions, cfg.MaxCPUPercent)
	return cfg
}

func saveConfig(cfg AppConfig) {
	data, _ := json.MarshalIndent(cfg, "", "  ")
	_ = os.WriteFile(getConfigPath(), data, 0644)
}

// ======= LAST DIRS =======

func getLastDirsPath() string {
	home, _ := os.UserHomeDir()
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
	key := fmt.Sprintf("%s\x00%d\x00%d", path, width, height)
	if v, ok := thumbRenderCache.Load(key); ok {
		return v.(string)
	}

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

	var sb strings.Builder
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
			sb.WriteString(style.Render("▀"))
		}
		if y+2 < h {
			sb.WriteString("\n")
		}
	}
	result := sb.String()
	thumbRenderCache.Store(key, result)
	return result
}

var docStyle = lipgloss.NewStyle().Margin(1, 2)

// thumbRenderCache caches rendered ANSI thumbnail strings by file path.
// Avoids re-decoding and re-rendering images on every View() call.
var thumbRenderCache sync.Map // map[string]string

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

func getCachePath(root string) string {
	absPath, _ := filepath.Abs(root)
	hash := sha256.Sum256([]byte(absPath))
	hashStr := hex.EncodeToString(hash[:8])
	home, _ := os.UserHomeDir()
	cacheDir := filepath.Join(home, CacheDir)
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

func getThumbnailPath(filePath string) string {
	hash := sha256.Sum256([]byte(filePath))
	hashStr := hex.EncodeToString(hash[:16])
	home, _ := os.UserHomeDir()
	thumbDir := filepath.Join(home, CacheDir, ThumbsDir)
	_ = os.MkdirAll(thumbDir, 0755)
	return filepath.Join(thumbDir, fmt.Sprintf("%s.jpg", hashStr))
}

func generateThumbnail(filePath string, cfg AppConfig) (string, error) {
	thumbPath := getThumbnailPath(filePath)
	if _, err := os.Stat(thumbPath); err == nil {
		return thumbPath, nil
	}

	ext := strings.ToLower(filepath.Ext(filePath))
	videoExts := cfg.videoExtensionSet()
	imageExts := cfg.imageExtensionSet()

	var cmd *exec.Cmd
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
	logf("thumbnail: %s", thumbPath)
	return thumbPath, nil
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
type scanDoneMsg struct{}
type thumbnailMsg struct {
	path  string
	thumb string
}

// ======= MODEL =======

type model struct {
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
	config        AppConfig
	historyDirs   []string
	historyCursor int
	prevMode      string
	// active scan channels — held in model so fileFoundMsg can drain the same scan
	scanResults <-chan item
	scanDone    <-chan struct{}
	scanCancel  context.CancelFunc // cancels the running scan goroutine
}

// cancelScan stops any running scan goroutine if one is active.
func cancelScan(cancel *context.CancelFunc) {
	if *cancel != nil {
		(*cancel)()
		*cancel = nil
	}
}
func (m *model) loadCachedFiles() {
	cache, err := loadCache(m.rootPath)
	if err != nil {
		logf("loadCachedFiles: no cache for %s: %v", m.rootPath, err)
		return
	}
	m.files = nil
	for _, path := range cache.Files {
		thumb := ""
		if !m.noThumbs {
			if t, ok := cache.Thumbnails[path]; ok {
				thumb = t
			}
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
	logf("loadCachedFiles: %d items from cache", len(m.files))
}

func newModel(rootPath string, noThumbs bool, startMode string, cfg AppConfig) model {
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

	m := model{
		mode:      startMode,
		textInput: ti,
		dirInput:  di,
		rootPath:  rootPath,
		list:      l,
		gridCols:  4,
		noThumbs:  noThumbs,
		config:    cfg,
	}

	if rootPath != "" {
		m.loadCachedFiles()
	}

	return m
}

func (m model) Init() tea.Cmd {
	return textinput.Blink
}

// ======= FILE SCAN =======

// findFilesConcurrent walks root recursively, sends matching items to results,
// throttles CPU via sleep-after-directory based on MaxCPUPercent.
// The scan stops early if ctx is cancelled.
func findFilesConcurrent(ctx context.Context, root, term string, results chan<- item, done chan<- struct{}, cfg AppConfig) {
	exts := cfg.allExtensions()
	termLower := strings.ToLower(term)

	pct := cfg.MaxCPUPercent
	if pct <= 0 || pct > 100 {
		pct = DefaultMaxCPUPercent
	}
	yieldRatio := float64(100-pct) / float64(pct)

	numCPU := runtime.NumCPU()
	workers := int(float64(numCPU) * float64(pct) / 100.0)
	if workers < 1 {
		workers = 1
	}
	if workers > maxScanWorkers {
		workers = maxScanWorkers
	}

	logf("scan start: root=%s term=%q workers=%d cpu=%d%%", root, term, workers, pct)

	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup

	var walk func(dir string)
	walk = func(dir string) {
		defer wg.Done()

		// Stop early if scan was cancelled
		select {
		case <-ctx.Done():
			return
		default:
		}

		t0 := time.Now()
		entries, err := os.ReadDir(dir)
		if err != nil {
			logf("scan ReadDir error %s: %v", dir, err)
			return
		}

		for _, e := range entries {
			fn := e.Name()

			// Skip hidden files and directories
			if strings.HasPrefix(fn, ".") {
				continue
			}

			fullPath := filepath.Join(dir, fn)
			if e.IsDir() {
				wg.Add(1)
				sem <- struct{}{}
				go func(p string) {
					defer func() { <-sem }()
					walk(p)
				}(fullPath)
				continue
			}

			// matches extension?
			ext := strings.ToLower(filepath.Ext(e.Name()))
			if !exts[ext] {
				continue
			}

			// matches searchterm?
			name := e.Name()
			if termLower != "" && !strings.Contains(strings.ToLower(name), termLower) {
				continue
			}

			// yes, add to result list
			select {
			case results <- item{title: name, desc: fullPath, path: fullPath}:
			case <-ctx.Done():
				return
			}
		}

		// Throttle: sleep proportional to work time, with 2ms minimum floor
		if yieldRatio > 0 {
			elapsed := time.Since(t0)
			sleep := time.Duration(float64(elapsed)*yieldRatio) + 2*time.Millisecond
			time.Sleep(sleep)
		}
	}

	wg.Add(1)
	go walk(root)
	go func() {
		wg.Wait()
		close(results)
		close(done)
		logf("scan complete")
	}()
}

// ======= COMMANDS =======

// startScan launches a scan goroutine and returns the first pump Cmd plus the
// raw channels so the model can keep draining them in subsequent fileFoundMsgs.
// The returned cancel func must be called when starting a new scan.
func startScan(root, term string, cfg AppConfig) (tea.Cmd, <-chan item, <-chan struct{}, context.CancelFunc) {
	results := make(chan item, 500)
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	go findFilesConcurrent(ctx, root, term, results, done, cfg)
	return nextScanCmd(results, done), results, done, cancel
}

// nextScanCmd reads exactly one message from the active scan channels.
// Called once per fileFoundMsg to keep results flowing without re-launching the scan.
func nextScanCmd(results <-chan item, done <-chan struct{}) tea.Cmd {
	return func() tea.Msg {
		select {
		case f, ok := <-results:
			if ok {
				return fileFoundMsg(f)
			}
			return scanDoneMsg{}
		case <-done:
			return scanDoneMsg{}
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

		// Thumbnail generation runs as a Cmd (not a raw goroutine) so the result
		// flows back through Update as a thumbnailMsg.
		var thumbCmd tea.Cmd
		if !m.noThumbs {
			fCopy := f
			cfgCopy := m.config
			thumbCmd = func() tea.Msg {
				thumb, err := generateThumbnail(fCopy.path, cfgCopy)
				if err != nil {
					return nil
				}
				return thumbnailMsg{path: fCopy.path, thumb: thumb}
			}
		}

		// Drain the SAME channels — never start a new scan here
		pump := nextScanCmd(m.scanResults, m.scanDone)
		return m, tea.Batch(pump, thumbCmd)

	case scanDoneMsg:
		m.loading = false
		logf("scan done: %d files", len(m.files))
		// Single cache write at the end of the scan
		paths := make([]string, len(m.files))
		thumbs := make(map[string]string)
		for i, f := range m.files {
			paths[i] = f.path
			if f.thumbnailPath != "" {
				thumbs[f.path] = f.thumbnailPath
			}
		}
		cache := CacheData{
			RootPath:   m.rootPath,
			Files:      paths,
			Thumbnails: thumbs,
			LastScan:   time.Now(),
		}
		data, _ := json.Marshal(cache)
		_ = os.WriteFile(getCachePath(m.rootPath), data, 0644)
		return m, nil

	case thumbnailMsg:
		for i, f := range m.files {
			if f.path == msg.path {
				if i >= len(m.list.Items()) {
					break
				}
				m.files[i].thumbnailPath = msg.thumb
				m.list.SetItem(i, m.files[i])
				// Invalidate any cached renders for the old/new thumb path
				thumbRenderCache.Delete(fmt.Sprintf("%s\x00%d\x00%d", msg.thumb, 12, 8))
				break
			}
		}
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)
	}

	// Delegate non-key messages to sub-components (e.g. cursor blink)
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

// selectedItem returns the currently focused item in list or grid mode.
func (m model) selectedItem() (item, bool) {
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

// openHistory switches to modeHistory, or sets an error if no history exists.
func (m *model) openHistory() {
	dirs := loadLastDirs()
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

func (m model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	if key == "ctrl+c" {
		return m, tea.Quit
	}

	// --- Help mode: any key closes ---
	if m.mode == modeHelp {
		m.mode = m.prevMode
		return m, nil
	}

	// --- History picker ---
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

	// --- Dir input ---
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

	// --- Global shortcuts available in search, list, AND grid ---
	switch key {
	case "?":
		m.prevMode = m.mode
		m.mode = modeHelp
		return m, nil
	// case "o":
	case "/":
		m.prevMode = m.mode
		m.mode = modeDirInput
		m.dirInput.SetValue("")
		m.dirInput.Focus()
		return m, nil
	// case "h", "f7":
	case "f7":
		m.openHistory()
		return m, nil
	}

	// --- Search mode ---
	if m.mode == modeSearch {
		switch key {
		// case "esc", "q":
		case "esc":
			return m, tea.Quit
		case "enter":
			m.mode = modeList
			m.loading = true
			m.errorMessage = ""
			m.files = nil
			m.list.SetItems(nil)
			addLastDir(m.rootPath)
			cancelScan(&m.scanCancel)
			logf("search: root=%s term=%q", m.rootPath, m.textInput.Value())
			cmd, results, done, cancel := startScan(m.rootPath, m.textInput.Value(), m.config)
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

	// --- List / Grid shared keys ---
	switch key {
	case "q":
		return m, tea.Quit

	case "esc":
		m.mode = modeSearch
		m.loading = false
		m.textInput.Focus()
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

	case "s", "S":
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
			logf("random open: %s", f.path)
			if err := openFile(f.path); err != nil {
				m.errorMessage = fmt.Sprintf("Error opening file: %v", err)
				logf("random open error: %v", err)
			}
		}
		return m, nil

	case "f5":
		m.files = nil
		m.list.SetItems(nil)
		m.loading = true
		m.errorMessage = ""
		m.textInput.SetValue("")
		cancelScan(&m.scanCancel)
		logf("f5 rescan: %s", m.rootPath)
		cmd, results, done, cancel := startScan(m.rootPath, "", m.config)
		m.scanResults = results
		m.scanDone = done
		m.scanCancel = cancel
		return m, cmd

	case "f6":
		if f, ok := m.selectedItem(); ok {
			logf("open file manager: %s", f.path)
			if err := openFileManager(f.path); err != nil {
				m.errorMessage = fmt.Sprintf("Error: %v", err)
			}
		}
		return m, nil

	// case "O", "enter":
	case "enter":
		if f, ok := m.selectedItem(); ok {
			logf("open file: %s", f.path)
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

	// --- List mode: pass remaining keys to bubbles list for paging, arrows, etc. ---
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
	cancelScan(&m.scanCancel) // m is a copy here; cancel the func if set
	m.scanCancel = nil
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
	logf("switchDir: %s", abs)
	m.loadCachedFiles()
	return m, nil
}

// ======= VIEW =======

func (m model) View() string {
	hlStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("170"))
	errStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("196"))

	// Global hint shown in search, list, and grid
	//globalHint := "  " + hlStyle.Render("o") + ":dir  " +
	//	hlStyle.Render("F7/h") + ":history  " +
	//	hlStyle.Render("?") + ":help  " +
	//	hlStyle.Render("q") + ":quit"

	globalHint := "  " + hlStyle.Render("/") + ":dir  " +
		hlStyle.Render("F7") + ":history  " +
		hlStyle.Render("?") + ":help  " +
		hlStyle.Render("esc") + ":quit"

	switch m.mode {

	case modeHelp:
		hl := lipgloss.NewStyle().Foreground(lipgloss.Color("170")).Bold(true)
		var b strings.Builder
		b.WriteString(lipgloss.NewStyle().Bold(true).Render("Keyboard shortcuts") + "\n\n")
		rows := [][2]string{
			{"Enter", "Open selected file"},
			{"R", "Open a random file"},
			{"S", "Shuffle file list"},
			{"F5", "Rescan directory (clear search)"},
			{"F6", "Open file manager at selected file"},
			{"F7 / h", "Show directory history"},
			{"Tab", "Toggle list / grid view"},
			{"F3 / F4, -/=", "Decrease / increase grid columns"},
			{"/", "Open a different directory"},
			{"Esc", "Back to search"},
			{"?", "This help screen (any key to close)"},
			{"esc / Ctrl+C", "Quit"},
		}
		for _, row := range rows {
			b.WriteString(fmt.Sprintf("  %-18s  %s\n", hl.Render(row[0]), row[1]))
		}
		b.WriteString("\nPress any key to close.")
		return docStyle.Render(b.String())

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
		b.WriteString("\n↑/↓: navigate | Enter: open | Esc/q: back")
		return docStyle.Render(b.String())

	case modeDirInput:
		return docStyle.Render(fmt.Sprintf(
			"Open directory:\n\n%s\n\nEnter: confirm | Esc: cancel",
			m.dirInput.View(),
		))

	case modeSearch:
		errLine := ""
		if m.errorMessage != "" {
			errLine = "\n" + errStyle.Render(m.errorMessage)
		}
		hint := "Enter: search" + globalHint
		return docStyle.Render(fmt.Sprintf(
			"Directory: %s\n\nSearch (empty = show all):\n%s\n\n%s%s",
			m.rootPath,
			m.textInput.View(),
			hint,
			errLine,
		))

	case modeList:
		status := ""
		if m.loading {
			status = fmt.Sprintf("Scanning %s... (%d found)\n\n", m.rootPath, len(m.files))
		}
		errLine := ""
		if m.errorMessage != "" {
			errLine = errStyle.Render(m.errorMessage) + "\n"
		}
		hint := hlStyle.Render("O/Enter") + ":open  " +
			hlStyle.Render("R") + ":random  " +
			hlStyle.Render("S") + ":shuffle  " +
			hlStyle.Render("Tab") + ":grid  " +
			hlStyle.Render("F5") + ":rescan  " +
			hlStyle.Render("F6") + ":filemgr  " +
			hlStyle.Render("Esc") + ":search" +
			globalHint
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

	cellWidth := thumbCellWidth
	available := m.width - m.gridCols
	if available > 0 {
		if w := available / m.gridCols; w > cellWidth {
			cellWidth = w
		}
	}

	// Build border/blank only after cellWidth is final
	borderTop := hlStyle.Render("┌" + strings.Repeat("─", cellWidth) + "┐")
	borderBot := hlStyle.Render("└" + strings.Repeat("─", cellWidth) + "┘")
	blankThumb := strings.Repeat(" ", cellWidth)

	maxNameLen := cellWidth - 2
	if maxNameLen < 2 {
		maxNameLen = 2
	}

	itemHeight := 7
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
	b.WriteString(fmt.Sprintf(
		"Grid %d×  [%d/%d]  Tab:list  -/+:cols  S:shuffle  R:random  O/Enter:open  F5:rescan  F6:filemgr  F7/h:history  o:dir  ?:help  q:quit\n\n",
		m.gridCols, m.cursor+1, len(m.files),
	))

	for row := startRow; row < startRow+maxRows && row < totalRows; row++ {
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

		for thumbLine := 0; thumbLine < 4; thumbLine++ {
			for col := 0; col < m.gridCols; col++ {
				idx := row*m.gridCols + col
				if idx >= len(m.files) {
					break
				}
				f := m.files[idx]
				var thumbLines []string
				if f.thumbnailPath != "" {
					thumbLines = strings.Split(renderThumbnail(f.thumbnailPath, uint(cellWidth), 8), "\n")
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
	initLogger()

	noThumbs := false
	rootPath := "."

	for _, arg := range os.Args[1:] {
		if arg == "--no-thumbs" {
			noThumbs = true
		} else {
			rootPath = arg
		}
	}

	cfg := loadConfig()

	if rootPath != "" {
		if _, err := os.Stat(rootPath); os.IsNotExist(err) {
			fmt.Fprintf(os.Stderr, "Error: path does not exist: %s\n", rootPath)
			os.Exit(1)
		}
		abs, _ := filepath.Abs(rootPath)
		rootPath = abs
	} else {
		cwd, err := os.Getwd()
		if err != nil {
			cwd = "."
		}
		rootPath = cwd
	}

	addLastDir(rootPath)
	logf("main: rootPath=%s noThumbs=%v", rootPath, noThumbs)

	m := newModel(rootPath, noThumbs, modeSearch, cfg)

	p := tea.NewProgram(m, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		logf("fatal: %v", err)
		os.Exit(1)
	}
}
