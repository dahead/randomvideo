package term

import (
	"fmt"
	"strings"
)

// ANSI control sequence constants used by the renderer.
const (
	AltScreenEnable  = "\x1b[?1049h"
	AltScreenDisable = "\x1b[?1049l"
	CursorHide       = "\x1b[?25l"
	CursorShow       = "\x1b[?25h"
	MouseEnable      = "\x1b[?1006h\x1b[?1000h"
	MouseDisable     = "\x1b[?1000l\x1b[?1006l"
	ClearScreen      = "\x1b[2J"
	ClearLine        = "\x1b[2K"
	ClearToEnd       = "\x1b[J"
	CursorHome       = "\x1b[H"
	Reset            = "\x1b[0m"
)

// MoveTo returns the CSI sequence to move the cursor to (row, col), 1-based.
func MoveTo(row, col int) string {
	return fmt.Sprintf("\x1b[%d;%dH", row, col)
}

// FgRGB returns the SGR foreground color sequence for the given RGB triple.
func FgRGB(r, g, b uint8) string {
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", r, g, b)
}

// BgRGB returns the SGR background color sequence for the given RGB triple.
func BgRGB(r, g, b uint8) string {
	return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", r, g, b)
}

// VisibleWidth returns the number of terminal cells consumed by s, ignoring
// ANSI escape sequences. Treats every non-escape rune as one cell — fine for
// ASCII and most BMP chars; not correct for wide characters (CJK/emoji), which
// the app does not currently use in rendered text.
func VisibleWidth(s string) int {
	w := 0
	state := 0 // 0=ground, 1=afterEsc, 2=inCSIorSS3
	for _, r := range s {
		switch state {
		case 0:
			if r == 0x1b {
				state = 1
			} else {
				w++
			}
		case 1:
			if r == '[' || r == 'O' {
				state = 2
			} else {
				state = 0
			}
		case 2:
			if r >= 0x40 && r <= 0x7e {
				state = 0
			}
		}
	}
	return w
}

// PadRight pads s with spaces (or truncates with an ellipsis) so the visible
// width matches n.
func PadRight(s string, n int) string {
	w := VisibleWidth(s)
	if w == n {
		return s
	}
	if w < n {
		return s + strings.Repeat(" ", n-w)
	}
	return Truncate(s, n)
}

// Truncate cuts s so its visible width is at most n, appending ".." when the
// original was longer. ANSI escapes are preserved.
func Truncate(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if VisibleWidth(s) <= n {
		return s
	}
	if n <= 2 {
		return strings.Repeat(".", n)
	}
	limit := n - 2
	var b strings.Builder
	w := 0
	state := 0
	for _, r := range s {
		switch state {
		case 0:
			if r == 0x1b {
				state = 1
				b.WriteRune(r)
				continue
			}
			if w >= limit {
				continue
			}
			b.WriteRune(r)
			w++
		case 1:
			b.WriteRune(r)
			if r == '[' || r == 'O' {
				state = 2
			} else {
				state = 0
			}
		case 2:
			b.WriteRune(r)
			if r >= 0x40 && r <= 0x7e {
				state = 0
			}
		}
	}
	b.WriteString("..")
	return b.String()
}
