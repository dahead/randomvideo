package tui

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/lipgloss"

	"randomvideo/internal/thumb"
)

// item is the list/grid row for a single media file. It satisfies list.Item.
type item struct {
	title, desc   string
	path          string
	thumbnailPath string
	modTime       time.Time
}

func (i item) Title() string       { return i.title }
func (i item) Description() string { return i.desc }
func (i item) FilterValue() string { return i.title }

type itemDelegate struct{ list.DefaultDelegate }

func newItemDelegate() itemDelegate { return itemDelegate{list.NewDefaultDelegate()} }

func (d itemDelegate) Height() int  { return 4 }
func (d itemDelegate) Spacing() int { return 1 }

var (
	delegateTitle    = lipgloss.NewStyle().Bold(true)
	delegateTitleSel = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("170"))
	delegateDesc     = lipgloss.NewStyle()
	delegateDescSel  = lipgloss.NewStyle().Foreground(lipgloss.Color("170"))
	delegateMarker   = lipgloss.NewStyle().Foreground(lipgloss.Color("170"))
)

func (d itemDelegate) Render(w io.Writer, m list.Model, index int, listItem list.Item) {
	i, ok := listItem.(item)
	if !ok {
		return
	}

	titleStyle := delegateTitle
	descStyle := delegateDesc
	if index == m.Index() {
		titleStyle = delegateTitleSel
		descStyle = delegateDescSel
	}

	var thumbStr string
	if i.thumbnailPath != "" {
		thumbStr = thumb.Render(i.thumbnailPath, listThumbWidth, listThumbHeight)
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
				out.WriteString(delegateMarker.Render("> "))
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
