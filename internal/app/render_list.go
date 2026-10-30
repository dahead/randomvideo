package app

import (
	"fmt"
	"strings"
)

func (a *App) renderList(b *strings.Builder) {
	header := fmt.Sprintf("%s  %s  %s%s",
		accentB("LIST"),
		fmt.Sprintf("[%d/%d]", a.cursor+1, max(len(a.files), 0)),
		section("sort"), dimStyle(" ")+cyanS(a.sortHeaderLabel()),
	)
	if a.loading {
		header += "  " + scanPulse(a.scanFound())
	}
	a.writeLineReserveRight(b, 1, header, indicatorReservedCols)
	a.writeLineAt(b, 2, section("source")+" "+dimStyle(a.rootPath))

	visible := a.listVisibleRows()
	startRow := 4
	l := a.layout()
	for i := 0; i < visible; i++ {
		line := a.listOffset + i
		if line >= len(l.lines) {
			a.writeLineAt(b, startRow+i, "")
			continue
		}
		idx := l.lines[line]
		if idx == noFile {
			a.writeLineAt(b, startRow+i, folderHeading(l.lineDir[line], a.cols-1))
			continue
		}
		f := a.files[idx]
		marker := "    "
		row := f.Title
		if a.isMarked(f.Path) {
			marker = styleBold + colGreen + "[" + strings.TrimSpace(markGlyph) + "] " + styleReset
		}
		if idx == a.cursor {
			if !a.isMarked(f.Path) {
				marker = accent("[>] ")
			}
			row = accentB(f.Title)
		} else if c := subdirColor(f.Dir); c != "" && a.cfg.ColorSubdirNames {
			row = c + f.Title + styleReset
		}
		modStr := ""
		if !f.ModTime.IsZero() {
			modStr = "  " + dimStyle(f.ModTime.Format("2006-01-02 15:04"))
		}
		a.writeLineAt(b, startRow+i, marker+row+modStr)
	}

	// Reserved bottom rows: a.rows = identity strip,
	// a.rows-1 = errorMessage, a.rows-2 = footer hint, a.rows-3 = activity.
	a.writeLineAt(b, a.rows-2, a.footerHint())
	if a.errorMessage != "" {
		a.writeLineAt(b, a.rows-1, errStyle(summarizeError(a.errorMessage)))
	}
}

// footerHint shows the handful of keys worth having on screen, or
// nothing while the footer is hidden (i toggles it). The full table is
// one keypress away via F1.
func (a *App) footerHint() string {
	if !a.showFooter {
		return ""
	}
	return hk("SPC") + dimStyle(":random  ") +
		hk("ENTR") + dimStyle(":open  ") +
		hk("/") + dimStyle(":filter  ") +
		hk("o") + dimStyle(":dir  ") +
		hk("+") + dimStyle("/") + hk("-") + dimStyle(":zoom  ") +
		hk("TAB") + dimStyle(":view  ") +
		hk("F1") + dimStyle(":help  ") +
		hk("i") + dimStyle(":hide  ") +
		hk("q") + dimStyle(":quit")
}
