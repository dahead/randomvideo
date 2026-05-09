package term

import (
	"fmt"
	"io"
	"os"

	"golang.org/x/term"
)

// Term wraps the controlling TTY: raw mode, alt screen, mouse tracking, cursor
// hiding. Restore() must be called before exit.
type Term struct {
	in       *os.File
	out      *os.File
	fd       int
	oldState *term.State
}

// Init switches the terminal into raw mode + alt screen with mouse tracking
// enabled. Stdin must be a TTY.
func Init(in, out *os.File) (*Term, error) {
	fd := int(in.Fd())
	if !term.IsTerminal(fd) {
		return nil, fmt.Errorf("stdin is not a terminal")
	}
	old, err := term.MakeRaw(fd)
	if err != nil {
		return nil, fmt.Errorf("raw mode: %w", err)
	}
	t := &Term{in: in, out: out, fd: fd, oldState: old}
	t.WriteString(AltScreenEnable + CursorHide + MouseEnable + ClearScreen + CursorHome)
	return t, nil
}

// Restore returns the terminal to its prior state. Safe to call multiple times.
func (t *Term) Restore() {
	if t == nil || t.oldState == nil {
		return
	}
	t.WriteString(MouseDisable + CursorShow + AltScreenDisable + Reset)
	_ = term.Restore(t.fd, t.oldState)
	t.oldState = nil
}

// Size returns the current terminal dimensions.
func (t *Term) Size() (cols, rows int, err error) {
	return term.GetSize(t.fd)
}

// Write writes raw bytes to the controlling TTY.
func (t *Term) Write(p []byte) (int, error) { return t.out.Write(p) }

// WriteString is a convenience for Write([]byte(s)).
func (t *Term) WriteString(s string) (int, error) { return io.WriteString(t.out, s) }

// In returns the input *os.File for the parser to read raw bytes from.
func (t *Term) In() *os.File { return t.in }
