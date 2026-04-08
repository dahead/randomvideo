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
	maxScanWorkers  = 8
	maxThumbWorkers = 3
)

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

type item struct {
	title, desc   string
	path          string
	thumbnailPath string
}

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

	thumbDir := filepath.Join(home, ".rv_cache", "thumbs")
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

	videoExtensions := map[string]bool{
		".mp4": true, ".mkv": true, ".avi": true, ".mov": true, ".wmv": true, ".flv": true,
	}
	imageExtensions := map[string]bool{
		".jpg": true, ".jpeg": true, ".png": true, ".bmp": true, ".webp": true,
	}

	if videoExtensions[ext] {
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

	} else if imageExtensions[ext] {
		cmd = exec.Command("ffmpeg", "-y", "-i", filePath, "-vf", "scale=120:-1", thumbPath)
	} else {
		return "", fmt.Errorf("unsupported format: %s", ext)
	}

	err := cmd.Run()
	if err != nil {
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
	cachePath := getCachePath(root)
	data, err := os.ReadFile(cachePath)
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
	cachePath := getCachePath(root)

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

	return os.WriteFile(cachePath, data, 0644)
}

func (i item) Title() string       { return i.title }
func (i item) Description() string { return i.desc }
func (i item) FilterValue() string { return i.title }

type itemDelegate struct {
	list.DefaultDelegate
}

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

func (d itemDelegate) Height() int {
	return 4
}

func (d itemDelegate) Spacing() int {
	return 1
}

func newItemDelegate() itemDelegate {
	return itemDelegate{
		DefaultDelegate: list.NewDefaultDelegate(),
	}
}

type model struct {
	list         list.Model
	textInput    textinput.Model
	files        []item
	searching    bool
	loading      bool
	rootPath     string
	errorMessage string
	gridMode     bool
	gridCols     int
	cursor       int
	width        int
	height       int
	noThumbs     bool
}

type fileFoundMsg item
type errorMsg error
type thumbnailMsg struct {
	path  string
	thumb string
}

type clearErrorMsg struct{}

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
					return f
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

func initialModel(rootPath string, noThumbs bool) model {
	ti := textinput.New()
	ti.Placeholder = "Search term..."
	ti.Focus()
	ti.CharLimit = 156
	ti.Width = 20

	m := model{
		textInput: ti,
		searching: true,
		rootPath:  rootPath,
		list:      list.New(nil, newItemDelegate(), 0, 0),
		gridMode:  false,
		gridCols:  4,
		noThumbs:  noThumbs,
	}

	// ======= LOAD CACHE IF AVAILABLE =======
	cache, err := loadCache(rootPath)
	if err == nil {
		for _, path := range cache.Files {
			thumb := ""
			if t, ok := cache.Thumbnails[path]; ok {
				thumb = t
			}
			i := item{
				title:         filepath.Base(path),
				desc:          path,
				path:          path,
				thumbnailPath: thumb,
			}
			m.files = append(m.files, i)
		}

		items := make([]list.Item, len(m.files))
		for i, f := range m.files {
			items[i] = f
		}
		m.list.SetItems(items)
	}

	return m
}

func (m model) Init() tea.Cmd {
	return textinput.Blink
}

// openFileManager opens the directory containing path in the system file manager.
func openFileManager(path string) error {
	dir := filepath.Dir(path)
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		// explorer highlights the file itself
		cmd = exec.Command("explorer", "/select,", filepath.FromSlash(path))
	case "darwin":
		// open -R reveals the file in Finder
		cmd = exec.Command("open", "-R", path)
	default:
		// xdg-open the parent directory
		cmd = exec.Command("xdg-open", dir)
	}
	return cmd.Start()
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {

	case clearErrorMsg:
		m.errorMessage = ""
		return m, nil

	case fileFoundMsg:
		f := item(msg)

		m.files = append(m.files, f)
		m.list.InsertItem(len(m.files)-1, f)

		// ======= ENQUEUE THUMBNAIL JOB =======
		if !m.noThumbs {
			fCopy := f // capture variable safely
			go func() {
				thumb, err := generateThumbnail(fCopy.path)
				if err != nil {
					return
				}
				// send back safely via Bubble Tea
				tea.Println("") // wake up event loop
				// return a message to Update()
				mCmd := func() tea.Msg {
					return thumbnailMsg{
						path:  fCopy.path,
						thumb: thumb,
					}
				}
				out := mCmd()
				// enqueue on main loop
				_ = out
			}()
		}

		// ======= UPDATE CACHE =======
		cache, err := loadCache(m.rootPath)
		if err != nil {
			cache = &CacheData{
				RootPath:   m.rootPath,
				Files:      []string{},
				Thumbnails: make(map[string]string),
			}
		}
		cache.Files = append(cache.Files, f.path)
		_ = saveCache(m.rootPath, cache.Files)

		return m, nil

	case thumbnailMsg:
		for i, f := range m.files {
			if f.path == msg.path {
				m.files[i].thumbnailPath = msg.thumb
				m.list.SetItem(i, m.files[i])

				// ======= SAVE THUMBNAIL TO CACHE =======
				cache, err := loadCache(m.rootPath)
				if err != nil {
					cache = &CacheData{
						RootPath:   m.rootPath,
						Files:      []string{},
						Thumbnails: make(map[string]string),
					}
				}
				cache.Thumbnails[f.path] = msg.thumb
				_ = saveCache(m.rootPath, cache.Files)

				break
			}
		}
		return m, nil

	case tea.KeyMsg:

		switch msg.String() {

		case "ctrl+c", "q":
			return m, tea.Quit

		case "enter", "o":
			if m.searching {
				m.searching = false
				m.loading = true
				m.errorMessage = ""
				return m, searchCmd(m.rootPath, m.textInput.Value())
			}

			var f item
			if !m.gridMode {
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

		case "O", "ctrl+r":
			if !m.searching {
				var f item
				if !m.gridMode {
					if sel := m.list.SelectedItem(); sel != nil {
						f = sel.(item)
					}
				} else if m.cursor < len(m.files) {
					f = m.files[m.cursor]
				}

				if f.path != "" {
					if err := openFileManager(f.path); err != nil {
						m.errorMessage = fmt.Sprintf("Error opening file manager: %v", err)
					}
				}
			}
			return m, nil

		case "tab":
			if !m.searching && len(m.files) > 0 {
				m.gridMode = !m.gridMode
			}
			return m, nil

		case "-":
			if !m.searching && m.gridCols > 1 {
				m.gridCols--
			}
			return m, nil

		case "=":
			if !m.searching && m.gridCols < 12 {
				m.gridCols++
			}
			return m, nil

		case "r":
			if !m.searching && len(m.files) > 0 {
				rand.Shuffle(len(m.files), func(i, j int) {
					m.files[i], m.files[j] = m.files[j], m.files[i]
				})
				items := make([]list.Item, len(m.files))
				for i, f := range m.files {
					items[i] = f
				}
				m.list.SetItems(items)
			}
			return m, nil

		case "R":
			if !m.searching && len(m.files) > 0 {
				f := m.files[rand.IntN(len(m.files))]
				if err := openFile(f.path); err != nil {
					m.errorMessage = fmt.Sprintf("Error opening file: %v", err)
				}
			}
			return m, nil

		case "esc":
			if !m.searching {
				m.searching = true
				m.loading = false
				m.textInput.Focus()
			}
			return m, nil
		}

	case errorMsg:
		m.loading = false
		m.errorMessage = msg.Error()
		return m, nil

	case tea.WindowSizeMsg:
		h, v := docStyle.GetFrameSize()
		m.width = msg.Width - h
		m.height = msg.Height - v
		m.list.SetSize(m.width, m.height)
	}

	// =========================
	// UPDATE INPUT / LIST
	// =========================
	var cmd tea.Cmd
	if m.searching {
		m.textInput, cmd = m.textInput.Update(msg)
	} else {
		if !m.gridMode {
			m.list, cmd = m.list.Update(msg)
			m.cursor = m.list.Index()
		} else {
			if keyMsg, ok := msg.(tea.KeyMsg); ok {
				switch keyMsg.String() {
				case "up", "k":
					if m.cursor >= m.gridCols {
						m.cursor -= m.gridCols
					}
				case "down", "j":
					if m.cursor+m.gridCols < len(m.files) {
						m.cursor += m.gridCols
					}
				case "left", "h":
					if m.cursor > 0 {
						m.cursor--
					}
				case "right", "l":
					if m.cursor < len(m.files)-1 {
						m.cursor++
					}
				}
			}
		}
	}

	return m, cmd
}

func (m model) View() string {
	if m.searching {
		return docStyle.Render(
			fmt.Sprintf(
				"Enter search term for %s:\n\n%s\n\n%s",
				m.rootPath,
				m.textInput.View(),
				"(esc to quit)",
			) + "\n" + m.errorMessage,
		)
	}

	if m.loading {
		return docStyle.Render(fmt.Sprintf("Searching for \"%s\" in %s...\nThis may take a while...", m.textInput.Value(), m.rootPath))
	}

	if m.errorMessage != "" && !strings.HasPrefix(m.errorMessage, "Error") {
		return docStyle.Render(m.errorMessage + "\n\nPress esc to go back")
	}

	var view string
	if !m.gridMode {
		view = m.list.View()
	} else {
		view = m.renderGrid()
	}

	if strings.HasPrefix(m.errorMessage, "Error") {
		view = m.errorMessage + "\n" + view
	}

	return docStyle.Render(view)
}

func (m model) renderGrid() string {
	if len(m.files) == 0 {
		return "No files found"
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("Grid: %d per row | [%d/%d] | Tab: list | -/+: cols | F5: shuffle | r/F6: random\n\n",
		m.gridCols, m.cursor+1, len(m.files)))

	// Dynamic cell width based on terminal width and column count.
	// Each cell gets (termWidth / cols), minus 1 for the gap between cells.
	cellWidth := (m.width / m.gridCols) - 1
	if cellWidth < 4 {
		cellWidth = 4
	}
	// Filename max length leaves 1 char padding on each side.
	maxLen := cellWidth - 2
	if maxLen < 2 {
		maxLen = 2
	}

	itemHeight := 5 // 4 thumb lines + 1 filename line
	maxRows := (m.height - 6) / itemHeight
	if maxRows < 1 {
		maxRows = 1
	}

	cursorRow := m.cursor / m.gridCols
	startRow := cursorRow - maxRows/2
	if startRow < 0 {
		startRow = 0
	}
	totalRows := (len(m.files) + m.gridCols - 1) / m.gridCols
	if startRow+maxRows > totalRows {
		startRow = totalRows - maxRows
		if startRow < 0 {
			startRow = 0
		}
	}

	for row := startRow; row < startRow+maxRows && row < totalRows; row++ {
		// Thumbnail lines
		for thumbLine := 0; thumbLine < 4; thumbLine++ {
			for col := 0; col < m.gridCols; col++ {
				idx := row*m.gridCols + col
				if idx >= len(m.files) {
					break
				}

				f := m.files[idx]

				var thumbStr string
				if f.thumbnailPath != "" {
					thumbStr = renderThumbnail(f.thumbnailPath, 12, 8)
				} else {
					thumbStr = "      \n      \n      \n      "
				}

				thumbLines := strings.Split(thumbStr, "\n")
				line := "      "
				if thumbLine < len(thumbLines) {
					line = thumbLines[thumbLine]
				}

				b.WriteString(line)
				b.WriteString(" ")
			}
			b.WriteString("\n")
		}

		// Filename line
		for col := 0; col < m.gridCols; col++ {
			idx := row*m.gridCols + col
			if idx >= len(m.files) {
				break
			}

			f := m.files[idx]
			isSelected := idx == m.cursor

			// Use only the base filename (no directory).
			displayName := filepath.Base(f.path)
			// Remove extension for very narrow cells to save space.
			if cellWidth <= 10 {
				displayName = strings.TrimSuffix(displayName, filepath.Ext(displayName))
			}
			if len(displayName) > maxLen {
				displayName = displayName[:maxLen-2] + ".."
			} else {
				// Pad to keep columns aligned.
				for len(displayName) < maxLen {
					displayName += " "
				}
			}

			if isSelected {
				style := lipgloss.NewStyle().Foreground(lipgloss.Color("170")).Bold(true)
				b.WriteString(style.Render(displayName))
			} else {
				b.WriteString(displayName)
			}
			b.WriteString(" ")
		}
		b.WriteString("\n")
	}

	// Full name of selected file at bottom
	if m.cursor >= 0 && m.cursor < len(m.files) {
		b.WriteString(fmt.Sprintf("\n%s\n", m.files[m.cursor].title))
	}
	b.WriteString("Arrows: navigate | Enter: open | Shift+Enter: open folder | Esc: search | q: quit")

	return b.String()
}

func findFilesConcurrent(root, term string, results chan<- item, done chan<- struct{}) {
	term = strings.ToLower(term)

	extensions := map[string]bool{
		".mp4": true, ".mkv": true, ".avi": true, ".mov": true, ".wmv": true, ".flv": true,
		".jpg": true, ".jpeg": true, ".png": true, ".bmp": true, ".webp": true,
	}

	jobs := make(chan string, 100)
	var wg sync.WaitGroup

	// workers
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
						if extensions[ext] {
							if strings.Contains(strings.ToLower(entry.Name()), term) {
								results <- item{
									title: entry.Name(),
									desc:  fullPath,
									path:  fullPath,
								}
							}
						}
					}
				}
			}
		}()
	}

	// seed
	go func() {
		jobs <- root
	}()

	// closer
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
				thumb, err := generateThumbnail(path)
				if err == nil {
					out <- thumbnailMsg{path: path, thumb: thumb}
				}
			}
		}()
	}
}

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

func main() {
	if len(os.Args) < 2 {
		fmt.Println("Usage: randomvideo [--no-thumbs] <path>")
		os.Exit(1)
	}

	noThumbs := false
	rootPath := ""

	for _, arg := range os.Args[1:] {
		if arg == "--no-thumbs" {
			noThumbs = true
		} else {
			rootPath = arg
		}
	}

	if rootPath == "" {
		fmt.Println("Usage: randomvideo [--no-thumbs] <path>")
		os.Exit(1)
	}

	if _, err := os.Stat(rootPath); os.IsNotExist(err) {
		fmt.Printf("Error: Path %s does not exist\n", rootPath)
		os.Exit(1)
	}

	p := tea.NewProgram(initialModel(rootPath, noThumbs), tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Printf("Alas, there's been an error: %v", err)
		os.Exit(1)
	}
}
