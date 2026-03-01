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

	// Resize to a small thumbnail for the terminal
	// terminal cells are approx 2:1 height:width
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
		titleStyle = titleStyle.Copy().Foreground(lipgloss.Color("170"))
		descStyle = descStyle.Copy().Foreground(lipgloss.Color("170"))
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
}

type searchResultMsg []item
type errorMsg error
type thumbnailMsg struct {
	path  string
	thumb string
}
type clearErrorMsg struct{}

func searchCmd(root, term string) tea.Cmd {
	return func() tea.Msg {
		files := findFilesConcurrent(root, term)
		return searchResultMsg(files)
	}
}

func initialModel(rootPath string) model {
	ti := textinput.New()
	ti.Placeholder = "Search term..."
	ti.Focus()
	ti.CharLimit = 156
	ti.Width = 20

	return model{
		textInput: ti,
		searching: true,
		rootPath:  rootPath,
		list:      list.New(nil, newItemDelegate(), 0, 0),
		gridMode:  false,
		gridCols:  4,
	}
}

func (m model) Init() tea.Cmd {
	return textinput.Blink
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case clearErrorMsg:
		m.errorMessage = ""
		return m, nil

	case thumbnailMsg:
		for i, f := range m.files {
			if f.path == msg.path {
				m.files[i].thumbnailPath = msg.thumb
				m.list.SetItem(i, m.files[i])
				break
			}
		}
		return m, nil

	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c", "q":
			return m, tea.Quit

		case "enter":
			if m.searching {
				m.searching = false
				m.loading = true
				m.errorMessage = ""
				return m, searchCmd(m.rootPath, m.textInput.Value())
			} else {
				// Launch the selected file
				var f item
				if !m.gridMode {
					selectedItem := m.list.SelectedItem()
					if selectedItem != nil {
						f = selectedItem.(item)
					}
				} else {
					if m.cursor >= 0 && m.cursor < len(m.files) {
						f = m.files[m.cursor]
					}
				}
				if f.path != "" {
					err := openFile(f.path)
					if err != nil {
						m.errorMessage = fmt.Sprintf("Error opening file: %v", err)
					}
				}
			}

		case "esc":
			if !m.searching {
				m.searching = true
				m.loading = false
				m.textInput.Focus()
				return m, nil
			}

		case "f5":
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

		case "f6":
			if !m.searching && len(m.files) > 0 {
				randomIndex := rand.IntN(len(m.files))
				f := m.files[randomIndex]
				err := openFile(f.path)
				if err != nil {
					m.errorMessage = fmt.Sprintf("Error opening file: %v", err)
				}
			}

		case "f3":
			if !m.searching && len(m.files) > 0 {
				if m.gridCols > 1 {
					m.gridCols--
				}
			}

		case "f4":
			if !m.searching && len(m.files) > 0 {
				if m.gridCols < 12 {
					m.gridCols++
				}
			}

		case "tab":
			if !m.searching && len(m.files) > 0 {
				m.gridMode = !m.gridMode
				if !m.gridMode {
					items := make([]list.Item, len(m.files))
					for i, f := range m.files {
						items[i] = f
					}
					m.list = list.New(items, newItemDelegate(), m.width, m.height)
					m.list.Title = "Files containing: " + m.textInput.Value()
					m.list.Select(m.cursor)
				}
			}
		}

	case searchResultMsg:
		m.loading = false
		m.files = msg
		items := make([]list.Item, len(m.files))
		var cmds []tea.Cmd
		for i, f := range m.files {
			items[i] = f
			if f.thumbnailPath == "" {
				path := f.path
				cmds = append(cmds, func() tea.Msg {
					thumb, err := generateThumbnail(path)
					if err == nil {
						return thumbnailMsg{path: path, thumb: thumb}
					}
					return nil
				})
			}
		}

		w, h := m.list.Width(), m.list.Height()
		m.list = list.New(items, newItemDelegate(), w, h)
		m.list.Title = "Files containing: " + m.textInput.Value()
		return m, tea.Batch(cmds...)

	case errorMsg:
		m.loading = false
		m.errorMessage = msg.Error()
		return m, nil

	case tea.WindowSizeMsg:
		h, v := docStyle.GetFrameSize()
		m.width = msg.Width - h
		m.height = msg.Height - v
		if !m.searching {
			m.list.SetSize(m.width, m.height)
		} else {
			m.list.SetSize(m.width, m.height)
		}
	}

	var cmd tea.Cmd
	if m.searching {
		m.textInput, cmd = m.textInput.Update(msg)
	} else {
		if !m.gridMode {
			m.list, cmd = m.list.Update(msg)
			m.cursor = m.list.Index()
		} else {
			// Handle navigation in grid mode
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
				case "home":
					m.cursor = 0
				case "end":
					m.cursor = len(m.files) - 1
				case "pgup":
					itemsPerScreen := m.gridCols * ((m.height - 4) / 5)
					m.cursor -= itemsPerScreen
					if m.cursor < 0 {
						m.cursor = 0
					}
				case "pgdown":
					itemsPerScreen := m.gridCols * ((m.height - 4) / 5)
					m.cursor += itemsPerScreen
					if m.cursor >= len(m.files) {
						m.cursor = len(m.files) - 1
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
	b.WriteString(fmt.Sprintf("Grid: %d per row | [%d/%d] | Tab: list view | F3: fewer | F4: more\n\n",
		m.gridCols, m.cursor+1, len(m.files)))

	// Calculate how many items fit on screen
	itemHeight := 5 // 4 lines for thumb + 1 for filename
	maxRows := (m.height - 6) / itemHeight
	if maxRows < 1 {
		maxRows = 1
	}

	// Calculate scrolling position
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

	// Render grid
	for row := startRow; row < startRow+maxRows && row < totalRows; row++ {
		// Render thumbnail row
		for thumbLine := 0; thumbLine < 4; thumbLine++ {
			for col := 0; col < m.gridCols; col++ {
				idx := row*m.gridCols + col
				if idx >= len(m.files) {
					break
				}

				f := m.files[idx]

				// Get thumbnail
				var thumbStr string
				if f.thumbnailPath != "" {
					thumbStr = renderThumbnail(f.thumbnailPath, 12, 8)
				} else {
					thumbStr = "      \n      \n      \n      "
				}

				thumbLines := strings.Split(thumbStr, "\n")
				line := ""
				if thumbLine < len(thumbLines) {
					line = thumbLines[thumbLine]
				} else {
					line = "      "
				}

				b.WriteString(line)
				b.WriteString(" ")
			}
			b.WriteString("\n")
		}

		// Render filename row
		for col := 0; col < m.gridCols; col++ {
			idx := row*m.gridCols + col
			if idx >= len(m.files) {
				break
			}

			f := m.files[idx]
			isSelected := idx == m.cursor

			// Truncate filename to fit
			displayName := f.title
			maxLen := 14
			if len(displayName) > maxLen {
				displayName = displayName[:maxLen-2] + ".."
			} else {
				// Pad to maintain alignment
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

	// Show selected file full name at bottom
	selectedFile := ""
	if m.cursor >= 0 && m.cursor < len(m.files) {
		selectedFile = m.files[m.cursor].title
	}

	b.WriteString(fmt.Sprintf("\n%s\n", selectedFile))
	b.WriteString("Arrows: navigate | Enter: open | F5: shuffle | F6: random | Esc: search | q: quit")

	return b.String()
}

func findFilesConcurrent(root, term string) []item {
	var files []item
	term = strings.ToLower(term)

	// Try loading from cache first
	cache, err := loadCache(root)
	if err == nil && time.Since(cache.LastScan) < 24*time.Hour {
		for _, f := range cache.Files {
			name := filepath.Base(f)
			if strings.Contains(strings.ToLower(name), term) {
				thumbPath := getThumbnailPath(f)
				if _, err := os.Stat(thumbPath); err != nil {
					thumbPath = ""
				}

				files = append(files, item{
					title:         name,
					desc:          f,
					path:          f,
					thumbnailPath: thumbPath,
				})
			}
		}
		if len(files) > 0 || term == "" {
			return files
		}
	}

	var mu sync.Mutex
	var allFiles []string
	extensions := map[string]bool{
		".mp4": true, ".mkv": true, ".avi": true, ".mov": true, ".wmv": true, ".flv": true,
		".jpg": true, ".jpeg": true, ".png": true, ".bmp": true, ".webp": true,
	}

	var wg sync.WaitGroup
	sem := make(chan struct{}, runtime.NumCPU()*2)

	var walk func(string)
	walk = func(path string) {
		entries, err := os.ReadDir(path)
		if err != nil {
			return
		}

		for _, entry := range entries {
			fullPath := filepath.Join(path, entry.Name())
			if entry.IsDir() {
				wg.Add(1)
				go func(p string) {
					defer wg.Done()
					sem <- struct{}{}
					walk(p)
					<-sem
				}(fullPath)
			} else {
				ext := strings.ToLower(filepath.Ext(entry.Name()))
				if extensions[ext] {
					mu.Lock()
					allFiles = append(allFiles, fullPath)
					if strings.Contains(strings.ToLower(entry.Name()), term) {
						thumbPath := getThumbnailPath(fullPath)
						if _, err := os.Stat(thumbPath); err != nil {
							thumbPath = ""
						}

						files = append(files, item{
							title:         entry.Name(),
							desc:          fullPath,
							path:          fullPath,
							thumbnailPath: thumbPath,
						})
					}
					mu.Unlock()
				}
			}
		}
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		walk(root)
	}()

	wg.Wait()

	_ = saveCache(root, allFiles)

	return files
}

func openFile(path string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", path)
	case "darwin":
		cmd = exec.Command("open", path)
	default: // linux, freebsd, etc.
		cmd = exec.Command("xdg-open", path)
	}
	return cmd.Start()
}

func main() {
	if len(os.Args) < 2 {
		fmt.Println("Usage: randomvideo <path>")
		os.Exit(1)
	}

	rootPath := os.Args[1]
	if _, err := os.Stat(rootPath); os.IsNotExist(err) {
		fmt.Printf("Error: Path %s does not exist\n", rootPath)
		os.Exit(1)
	}

	p := tea.NewProgram(initialModel(rootPath), tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Printf("Alas, there's been an error: %v", err)
		os.Exit(1)
	}
}
