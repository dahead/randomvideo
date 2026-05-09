package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

var (
	hlStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("170"))
	errStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("196"))
	hlBold   = lipgloss.NewStyle().Foreground(lipgloss.Color("170")).Bold(true)
	bold     = lipgloss.NewStyle().Bold(true)
)

func (m Model) View() string {
	globalHint := "  " + hlStyle.Render("/") + ":dir  " +
		hlStyle.Render("F7") + ":history  " +
		hlStyle.Render("?") + ":help  " +
		hlStyle.Render("esc") + ":quit"

	switch m.mode {
	case modeHelp:
		return m.viewHelp()
	case modeHistory:
		return m.viewHistory()
	case modeDirInput:
		return m.viewDirInput()
	case modeSearch:
		return m.viewSearch(globalHint)
	case modeList:
		return m.viewList(globalHint)
	case modeGrid:
		return m.viewGrid()
	case modeConfirmDelete:
		return m.viewConfirmDelete()
	case modeOverlay:
		return m.viewOverlay(globalHint)
	}
	return ""
}

func (m Model) viewHelp() string {
	return docStyle.Render(shortcutHelpText() + "\nPress any key to close.")
}

// shortcutRows is the canonical shortcut table, used by both the full help
// screen ("?") and the floating overlay ("i").
func shortcutRows() [][2]string {
	return [][2]string{
		{"Enter", "Open selected file"},
		{"R", "Open a random file"},
		{"S", "Shuffle file list"},
		{"O", "Cycle sort: name ↑/↓, modified ↑/↓"},
		{"Del", "Move selected file to trash (with confirm)"},
		{"Shift+Del", "Permanently delete selected file (with confirm)"},
		{"F5", "Rescan directory (clear search)"},
		{"F6", "Open file manager at selected file"},
		{"F7", "Show directory history"},
		{"Tab", "Toggle list / grid view"},
		{"-/=", "Decrease / increase grid columns"},
		{"/", "Open a different directory"},
		{"i", "Toggle shortcut overlay"},
		{"?", "Full help screen"},
		{"Esc", "Back to search"},
		{"Esc / Ctrl+C", "Quit"},
	}
}

func shortcutHelpText() string {
	var b strings.Builder
	b.WriteString(bold.Render("Keyboard shortcuts") + "\n\n")
	for _, row := range shortcutRows() {
		b.WriteString(fmt.Sprintf("  %-18s  %s\n", hlBold.Render(row[0]), row[1]))
	}
	return b.String()
}

func (m Model) viewHistory() string {
	var b strings.Builder
	b.WriteString(bold.Render("Recent directories:"))
	b.WriteString("\n\n")
	for i, dir := range m.historyDirs {
		if i == m.historyCursor {
			b.WriteString(hlBold.Render(fmt.Sprintf(" > %s", dir)))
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
}

func (m Model) viewDirInput() string {
	return docStyle.Render(fmt.Sprintf(
		"Open directory:\n\n%s\n\nEnter: confirm | Esc: cancel",
		m.dirInput.View(),
	))
}

func (m Model) viewSearch(globalHint string) string {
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
}

func (m Model) viewList(globalHint string) string {
	status := ""
	if m.loading {
		status = fmt.Sprintf("Scanning %s... (%d found)\n\n", m.rootPath, len(m.files))
	}
	errLine := ""
	if m.errorMessage != "" {
		errLine = errStyle.Render(m.errorMessage) + "\n"
	}
	sortLine := fmt.Sprintf("Sort: %s   (%s to cycle)\n",
		hlBold.Render(sortLabel(m.sortMode)), hlStyle.Render("o"))
	hint := hlStyle.Render("Enter") + ":open  " +
		hlStyle.Render("R") + ":random  " +
		hlStyle.Render("S") + ":shuffle  " +
		hlStyle.Render("O") + ":sort  " +
		hlStyle.Render("Del") + ":trash  " +
		hlStyle.Render("Tab") + ":grid  " +
		hlStyle.Render("F5") + ":rescan  " +
		hlStyle.Render("F6") + ":filemgr  " +
		hlStyle.Render("i") + ":overlay  " +
		hlStyle.Render("Esc") + ":search" +
		globalHint
	return docStyle.Render(status + errLine + sortLine + m.list.View() + "\n" + hint)
}

func (m Model) viewGrid() string {
	errLine := ""
	if m.errorMessage != "" {
		errLine = errStyle.Render(m.errorMessage) + "\n"
	}
	return docStyle.Render(errLine + m.renderGrid())
}

func (m Model) viewConfirmDelete() string {
	target := m.deleteTarget
	var b strings.Builder
	if m.deletePermanent {
		b.WriteString(errStyle.Render("Permanently delete this file?") + "\n\n")
	} else {
		b.WriteString(bold.Render("Move this file to trash?") + "\n\n")
	}
	b.WriteString("  " + target + "\n\n")
	if m.deletePermanent {
		b.WriteString(errStyle.Render("This cannot be undone.") + "\n\n")
	}
	b.WriteString(hlBold.Render("Y") + "/" + hlBold.Render("Enter") + ": confirm   " +
		hlBold.Render("N") + "/" + hlBold.Render("Esc") + ": cancel")
	return docStyle.Render(b.String())
}

// viewOverlay renders the underlying list/grid view dimmed and centers the
// shortcut card on top of it via lipgloss line splicing.
func (m Model) viewOverlay(globalHint string) string {
	var base string
	switch m.prevMode {
	case modeGrid:
		base = m.viewGrid()
	default:
		base = m.viewList(globalHint)
	}

	cardStyle := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("170")).
		Padding(1, 2)
	card := cardStyle.Render(shortcutHelpText() + "\nPress any key to close.")

	return overlayCenter(base, card)
}

// overlayCenter splices `top` over `base` line-by-line, centered. Both inputs
// are expected to be already rendered with ANSI styling; lipgloss.Width is
// used so styling escapes are not counted as visible columns.
func overlayCenter(base, top string) string {
	baseLines := strings.Split(base, "\n")
	topLines := strings.Split(top, "\n")

	baseW := 0
	for _, l := range baseLines {
		if w := lipgloss.Width(l); w > baseW {
			baseW = w
		}
	}
	topW := 0
	for _, l := range topLines {
		if w := lipgloss.Width(l); w > topW {
			topW = w
		}
	}

	startRow := (len(baseLines) - len(topLines)) / 2
	if startRow < 0 {
		startRow = 0
	}
	leftPad := (baseW - topW) / 2
	if leftPad < 0 {
		leftPad = 0
	}
	pad := strings.Repeat(" ", leftPad)

	out := make([]string, len(baseLines))
	copy(out, baseLines)
	for i, tl := range topLines {
		row := startRow + i
		if row >= len(out) {
			break
		}
		out[row] = pad + tl
	}
	return strings.Join(out, "\n")
}
