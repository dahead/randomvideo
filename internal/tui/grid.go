package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	"randomvideo/internal/thumb"
)

const (
	thumbCellWidth = 12
	gridItemHeight = 7
	gridThumbLines = 4
	gridThumbHeight = 8
)

// renderGrid lays out the file thumbnails as a scrollable grid centered on
// the current cursor row. Each cell shows a thumbnail with a border around
// the selected item and the truncated file name underneath.
func (m Model) renderGrid() string {
	if len(m.files) == 0 {
		return "No files found"
	}

	cellWidth := thumbCellWidth
	available := m.width - m.gridCols
	if available > 0 {
		if w := available / m.gridCols; w > cellWidth {
			cellWidth = w
		}
	}

	borderTop := hlStyle.Render("┌" + strings.Repeat("─", cellWidth) + "┐")
	borderBot := hlStyle.Render("└" + strings.Repeat("─", cellWidth) + "┘")
	blankThumb := strings.Repeat(" ", cellWidth)

	maxNameLen := cellWidth - 2
	if maxNameLen < 2 {
		maxNameLen = 2
	}

	maxRows := (m.height - 4) / gridItemHeight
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
		"Grid %d×  [%d/%d]  sort:%s  Tab:list  -/+:cols  S:shuffle  O:sort  Del:trash  R:random  Enter:open  F5:rescan  F6:filemgr  F7:history  /:dir  i:overlay  ?:help  q:quit\n\n",
		m.gridCols, m.cursor+1, len(m.files), sortLabel(m.sortMode),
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
				b.WriteString(strings.Repeat(" ", cellWidth+2))
			}
			b.WriteString(" ")
		}
		b.WriteString("\n")

		for thumbLine := 0; thumbLine < gridThumbLines; thumbLine++ {
			for col := 0; col < m.gridCols; col++ {
				idx := row*m.gridCols + col
				if idx >= len(m.files) {
					break
				}
				f := m.files[idx]
				var thumbLines []string
				if f.thumbnailPath != "" {
					thumbLines = strings.Split(thumb.Render(f.thumbnailPath, uint(cellWidth), gridThumbHeight), "\n")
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
				b.WriteString(strings.Repeat(" ", cellWidth+2))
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
			if maxNameLen < 16 {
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
				b.WriteString(hlBold.Render(cell))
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
