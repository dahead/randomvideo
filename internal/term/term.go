package term

import (
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"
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
//
// Important: term.MakeRaw also clears ISIG, which means a subsequent
// Ctrl+C arrives as the byte 0x03 in the input stream and the kernel
// stops sending SIGINT. If our event loop ever blocks (TTY back-pressure,
// busy worker, anything), the user has no way to escape — they'd have to
// kill the terminal emulator. To avoid that we re-enable ISIG with VINTR
// pinned to 0x03 (Ctrl+C → SIGINT) while explicitly disabling VSUSP and
// VQUIT so that Ctrl+Z and Ctrl+\ stay neutralised (Ctrl+Z would
// suspend the app with the alt screen still active, leaving the user's
// terminal scrambled).
func Init(in, out *os.File) (*Term, error) {
	fd := int(in.Fd())
	if !term.IsTerminal(fd) {
		return nil, fmt.Errorf("stdin is not a terminal")
	}
	old, err := term.MakeRaw(fd)
	if err != nil {
		return nil, fmt.Errorf("raw mode: %w", err)
	}
	if err := enableSigInt(fd); err != nil {
		// Best-effort: if termios re-tweak fails the app still works,
		// just without the Ctrl+C escape hatch.
		_ = err
	}
	t := &Term{in: in, out: out, fd: fd, oldState: old}
	t.WriteString(AltScreenEnable + CursorHide + MouseEnable + ClearScreen + CursorHome)
	return t, nil
}

// enableSigInt re-enables ISIG on the raw-mode TTY so that Ctrl+C still
// reaches the process as SIGINT. Ctrl+Z (suspend) and Ctrl+\ (quit core)
// are explicitly disabled because they would corrupt the alt-screen state.
func enableSigInt(fd int) error {
	t, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return err
	}
	t.Lflag |= unix.ISIG
	t.Cc[unix.VINTR] = 0x03 // Ctrl+C → SIGINT
	t.Cc[unix.VSUSP] = 0    // disable Ctrl+Z (alt screen would stay broken)
	t.Cc[unix.VQUIT] = 0    // disable Ctrl+\
	return unix.IoctlSetTermios(fd, unix.TCSETS, t)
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

// NewVirtual builds a Term backed by an arbitrary in/out pair without
// touching the real TTY (no raw mode, no alt screen, no mouse tracking).
// Used by --replay for scripted, headless runs of the real UI loop.
//
// Cols/rows are fixed at construction; QueryCellPixelSize and any
// other terminal-roundtrip helpers should be skipped by callers.
func NewVirtual(in, out *os.File) *Term {
	return &Term{in: in, out: out, fd: int(in.Fd()), oldState: nil}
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
