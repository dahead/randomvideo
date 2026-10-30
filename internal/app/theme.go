package app

import (
	"fmt"
	"strings"

	"randomvideo/internal/config"
	"randomvideo/internal/hd"
	"randomvideo/internal/logger"
	"randomvideo/internal/term"
	"randomvideo/internal/theme"
)

// The renderer must have colours even before a theme is loaded (tests,
// early error paths).
func init() { applyTheme(theme.Default()) }

func fg(c theme.RGB) string { return term.FgRGB(c.R, c.G, c.B) }

// applyTheme sets the colour variables every style helper reads.
func applyTheme(t theme.Theme) {
	colAccent = fg(t.Accent)
	colSecondary = fg(t.Secondary)
	colMuted = fg(t.Muted)
	colError = fg(t.Error)
	colDone = fg(t.Done)
	colPending = fg(t.Pending)
	palette := make([]string, len(t.Folders))
	for i, c := range t.Folders {
		palette[i] = fg(c)
	}
	subdirPalette = palette
}

// configuredTheme is the theme selected in the config.
func configuredTheme(cfg config.AppConfig) theme.Ref {
	return theme.Ref{Name: cfg.Theme, Builtin: cfg.ThemeBuiltin}
}

// loadTheme loads and applies ref. Broken fields keep the default and
// are logged; an unusable theme falls back to the default entirely.
func loadTheme(ref theme.Ref) {
	t, warnings, err := theme.Load(ref)
	for _, w := range warnings {
		logger.Event("theme_field_invalid",
			logger.F("theme", ref.Label()),
			logger.F("problem", w),
		)
	}
	if err != nil {
		logger.Error("theme load failed — using default", err, logger.F("theme", ref.Label()))
	}
	applyTheme(t)
	logger.Event("theme_loaded",
		logger.F("theme", ref.Name),
		logger.F("builtin", ref.Builtin),
		logger.F("warnings", len(warnings)),
		logger.F("ok", err == nil),
	)
}

// openThemePicker shows the theme popup with the current theme selected.
func (a *App) openThemePicker() {
	a.themeRefs = theme.List()
	current := configuredTheme(a.cfg)
	a.themeCursor = 0
	for i, r := range a.themeRefs {
		if r == current {
			a.themeCursor = i
			break
		}
	}
	a.prevMode = a.mode
	a.mode = modeThemePicker
}

// handleThemePickerKey previews the selected theme on every move; Enter
// keeps it and saves it, Esc restores the configured one.
func (a *App) handleThemePickerKey(key string) {
	switch key {
	case "esc":
		loadTheme(configuredTheme(a.cfg))
		a.mode = a.prevMode
	case "up":
		if a.themeCursor > 0 {
			a.themeCursor--
			loadTheme(a.themeRefs[a.themeCursor])
		}
	case "down":
		if a.themeCursor < len(a.themeRefs)-1 {
			a.themeCursor++
			loadTheme(a.themeRefs[a.themeCursor])
		}
	case "enter":
		ref := a.themeRefs[a.themeCursor]
		a.cfg.Theme = ref.Name
		a.cfg.ThemeBuiltin = ref.Builtin
		config.Save(a.cfg)
		logger.Event("theme_selected",
			logger.F("theme", ref.Name),
			logger.F("builtin", ref.Builtin),
		)
		a.mode = a.prevMode
	}
}

// renderThemePicker draws the theme list as a card over the browse view
// — same layout as the random history popup.
func (a *App) renderThemePicker(b *strings.Builder) {
	if a.inlineHDEnabled() && a.emittedLayout != "" {
		b.WriteString(hd.KittyDeletePlacements())
		a.emittedLayout = ""
		a.emittedCells = nil
		a.animState = nil
	}
	a.renderBackdrop(b)

	hint := hk("ENTR") + dimStyle(" apply   ") +
		hk("↑") + dimStyle("/") + hk("↓") + dimStyle(" preview   ") +
		hk("ESC") + dimStyle(" cancel")

	inner := a.cardInnerWidth()
	lines := []string{dimStyle(fmt.Sprintf("  Themes  (%d)", len(a.themeRefs)))}
	for i, r := range a.themeRefs {
		row := "  " + shorten(r.Label(), inner-3)
		if i == a.themeCursor {
			row = colAccent + "\x1b[7m" + term.PadRight(row, inner-1) + "\x1b[27m" + styleReset
		} else {
			row = dimStyle(row)
		}
		lines = append(lines, row)
	}
	a.drawCenteredCard(b, "THEME", lines, hint, inner)
}
