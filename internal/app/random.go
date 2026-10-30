package app

import (
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"strings"

	"randomvideo/internal/config"
	"randomvideo/internal/hd"
	"randomvideo/internal/logger"
	"randomvideo/internal/osutil"
	"randomvideo/internal/term"
)

// inRandomPool reports whether path is eligible for random open under
// the configured random_pool.
func (a *App) inRandomPool(path string) bool {
	switch a.cfg.RandomPool {
	case config.RandomPoolAll:
		return true
	case config.RandomPoolImages:
		return a.cfg.ImageExtensionSet()[strings.ToLower(filepath.Ext(path))]
	default:
		return a.isVideo(path)
	}
}

// openRandom draws a file from the current view that has not been drawn
// in this round, opens it and moves the cursor onto it. When every
// eligible file has been drawn, a new round starts on its own.
func (a *App) openRandom() {
	candidates := a.randomCandidates()
	if len(candidates) == 0 && len(a.randomSeen) > 0 {
		a.resetRandomRound("exhausted")
		candidates = a.randomCandidates()
	}
	if len(candidates) == 0 {
		a.reportError("no %s to pick from", a.cfg.RandomPool)
		return
	}
	idx := candidates[rand.IntN(len(candidates))]
	p := a.files[idx].Path
	if a.randomSeen == nil {
		a.randomSeen = make(map[string]struct{})
	}
	a.randomSeen[p] = struct{}{}
	a.pushRandomHistory(p)
	logger.Logf("random open: %s", p)
	a.openAndSelect(p)
}

// randomCandidates returns the indexes into a.files that are eligible
// and not yet drawn in this round.
func (a *App) randomCandidates() []int {
	var out []int
	for i, f := range a.files {
		if _, seen := a.randomSeen[f.Path]; seen {
			continue
		}
		if a.inRandomPool(f.Path) {
			out = append(out, i)
		}
	}
	return out
}

// resetRandomRound makes every file eligible again.
func (a *App) resetRandomRound(reason string) {
	logger.Event("random_round_reset",
		logger.F("reason", reason),
		logger.F("drawn", len(a.randomSeen)),
	)
	a.randomSeen = nil
}

// pushRandomHistory records p as the most recent random draw, keeping
// random_history_len entries without duplicates.
func (a *App) pushRandomHistory(p string) {
	hist := []string{p}
	for _, h := range a.randomHistory {
		if h != p {
			hist = append(hist, h)
		}
	}
	if n := a.cfg.RandomHistoryLen; len(hist) > n {
		hist = hist[:n]
	}
	a.randomHistory = hist
}

// openAndSelect opens p and puts the cursor on it when it is part of
// the current view.
func (a *App) openAndSelect(p string) {
	for i, f := range a.files {
		if f.Path == p {
			a.cursor = i
			a.adjustListOffset()
			break
		}
	}
	if err := osutil.OpenFile(p); err != nil {
		a.reportError("open failed: %v", err)
	}
}

// repeatRandom reopens the most recent random draw.
func (a *App) repeatRandom() {
	if len(a.randomHistory) == 0 {
		a.reportError("no random file opened yet")
		return
	}
	logger.Logf("random repeat: %s", a.randomHistory[0])
	a.openAndSelect(a.randomHistory[0])
}

func (a *App) openRandomHistory() {
	if len(a.randomHistory) == 0 {
		a.reportError("no random file opened yet")
		return
	}
	a.randomHistoryCursor = 0
	a.prevMode = a.mode
	a.mode = modeRandomHistory
}

func (a *App) handleRandomHistoryKey(key string) {
	switch key {
	case "esc":
		a.mode = a.prevMode
	case "up":
		if a.randomHistoryCursor > 0 {
			a.randomHistoryCursor--
		}
	case "down":
		if a.randomHistoryCursor < len(a.randomHistory)-1 {
			a.randomHistoryCursor++
		}
	case "enter":
		p := a.randomHistory[a.randomHistoryCursor]
		a.mode = a.prevMode
		logger.Logf("random history open: %s", p)
		a.openAndSelect(p)
	}
}

// renderRandomHistory draws the popup of recent random draws, newest
// first, as a card over the browse view — same layout as the
// recent-directories popup.
func (a *App) renderRandomHistory(b *strings.Builder) {
	if a.inlineHDEnabled() && a.emittedLayout != "" {
		b.WriteString(hd.KittyDeletePlacements())
		a.emittedLayout = ""
		a.emittedCells = nil
		a.animState = nil
	}
	a.renderBackdrop(b)

	hint := hk("ENTR") + dimStyle(" open   ") +
		hk("↑") + dimStyle("/") + hk("↓") + dimStyle(" navigate   ") +
		hk("ESC") + dimStyle(" back")

	inner := a.cardInnerWidth()
	lines := []string{dimStyle(fmt.Sprintf("  Recently drawn  (%d)", len(a.randomHistory)))}
	for i, p := range a.randomHistory {
		prefix := fmt.Sprintf("  %2d. ", i+1)
		name := filepath.Base(p)
		if dir := relDir(a.rootPath, p); dir != "" {
			name = dir + "/" + name
		}
		row := prefix + shorten(name, inner-len(prefix)-1)
		if i == a.randomHistoryCursor {
			row = colYellow + "\x1b[7m" + term.PadRight(row, inner-1) + "\x1b[27m" + styleReset
		} else {
			row = dimStyle(row)
		}
		lines = append(lines, row)
	}
	a.drawCenteredCard(b, "RANDOM HISTORY", lines, hint, inner)
}
