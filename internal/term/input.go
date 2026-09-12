package term

import (
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// Event is the union of all input events the app can receive.
type Event interface{ isEvent() }

// KeyEvent is a logical key press (e.g. "enter", "esc", "f5", "shift+delete",
// "ctrl+c"). Single printable runes set both Key (the rune as string) and Rune.
type KeyEvent struct {
	Key  string
	Rune rune
}

func (KeyEvent) isEvent() {}

// MouseEvent is a single mouse action. Button is "left", "right", "middle",
// "wheel-up", "wheel-down", or "" for motion. Action is "press", "release",
// "motion".
type MouseEvent struct {
	Button string
	Action string
	X, Y   int
}

func (MouseEvent) isEvent() {}

// ResizeEvent fires when the terminal window changed size.
type ResizeEvent struct {
	Cols, Rows int
}

func (ResizeEvent) isEvent() {}

// EOFEvent is emitted once when stdin is closed; the app should quit.
type EOFEvent struct{}

func (EOFEvent) isEvent() {}

// escTimeout is how long the parser waits after a lone ESC byte before
// declaring it a standalone Esc keypress (vs. the start of a CSI sequence).
const escTimeout = 50 * time.Millisecond

// Pump reads bytes from r, parses input events, watches SIGWINCH for resizes,
// and pushes everything as Event values onto out. It returns when r closes.
func Pump(r io.Reader, fd int, out chan<- Event) {
	bytes := make(chan byte, 64)

	go func() {
		buf := make([]byte, 1)
		for {
			n, err := r.Read(buf)
			if err != nil || n == 0 {
				close(bytes)
				return
			}
			bytes <- buf[0]
		}
	}()

	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	defer signal.Stop(winch)

	go func() {
		for range winch {
			cols, rows, err := getSize(fd)
			if err == nil {
				out <- ResizeEvent{Cols: cols, Rows: rows}
			}
		}
	}()

	p := newParser()

	for {
		if p.escPending() {
			select {
			case b, ok := <-bytes:
				if !ok {
					out <- EOFEvent{}
					return
				}
				for _, ev := range p.feed(b) {
					out <- ev
				}
			case <-time.After(escTimeout):
				for _, ev := range p.flush() {
					out <- ev
				}
			}
			continue
		}

		b, ok := <-bytes
		if !ok {
			out <- EOFEvent{}
			return
		}
		for _, ev := range p.feed(b) {
			out <- ev
		}
	}
}

// parser is the state machine that turns raw byte stream into Events.
type parser struct {
	state    parserState
	buf      []byte
	utf8Buf  []byte
	utf8Need int
}

type parserState int

const (
	stateGround parserState = iota
	stateEsc
	stateCSI
	stateSS3
	// stateString covers the body of an APC (ESC _), DCS (ESC P), or
	// OSC (ESC ]) string. We don't expose any of these to the app —
	// they're terminal-protocol replies (kitty graphics OK responses,
	// xterm OSC color queries, …) and emitting their bytes as fake
	// keystrokes is what made the grid "zoom by itself": the kitty
	// reply contained `=`, which the browse-mode handler treated as a
	// zoom-in keypress.
	stateString
	// stateStringEsc is the in-string state after seeing ESC; the
	// terminator is ESC \ (ST). A non-\ byte means it was a stray ESC
	// inside the body — fall back to stateString.
	stateStringEsc
)

func newParser() *parser { return &parser{} }

func (p *parser) escPending() bool {
	return p.state == stateEsc
}

func (p *parser) flush() []Event {
	if p.state == stateEsc {
		p.state = stateGround
		return []Event{KeyEvent{Key: "esc"}}
	}
	return nil
}

func (p *parser) feed(b byte) []Event {
	switch p.state {
	case stateGround:
		return p.feedGround(b)
	case stateEsc:
		return p.feedEsc(b)
	case stateCSI:
		return p.feedCSI(b)
	case stateSS3:
		return p.feedSS3(b)
	case stateString:
		return p.feedString(b)
	case stateStringEsc:
		return p.feedStringEsc(b)
	}
	return nil
}

// feedString consumes the body of an APC/DCS/OSC sequence and emits
// nothing. ST (ESC \) terminates; BEL (0x07) is the OSC alternative
// terminator and is also accepted.
func (p *parser) feedString(b byte) []Event {
	switch b {
	case 0x1b:
		p.state = stateStringEsc
	case 0x07:
		p.state = stateGround
	}
	return nil
}

func (p *parser) feedStringEsc(b byte) []Event {
	if b == '\\' {
		p.state = stateGround
	} else {
		// Stray ESC inside the string body — re-enter the body. Don't
		// emit, the byte is still part of the terminal's reply.
		p.state = stateString
	}
	return nil
}

func (p *parser) feedGround(b byte) []Event {
	if p.utf8Need > 0 {
		p.utf8Buf = append(p.utf8Buf, b)
		p.utf8Need--
		if p.utf8Need == 0 {
			r, _ := utf8.DecodeRune(p.utf8Buf)
			p.utf8Buf = nil
			if r == utf8.RuneError {
				return nil
			}
			return []Event{KeyEvent{Rune: r, Key: string(r)}}
		}
		return nil
	}

	switch {
	case b == 0x1b:
		p.state = stateEsc
		return nil
	case b == 0x03:
		return []Event{KeyEvent{Key: "ctrl+c"}}
	case b == 0x0d || b == 0x0a:
		return []Event{KeyEvent{Key: "enter"}}
	case b == 0x09:
		return []Event{KeyEvent{Key: "tab"}}
	case b == 0x7f || b == 0x08:
		return []Event{KeyEvent{Key: "backspace"}}
	case b == 0x20:
		return []Event{KeyEvent{Key: " ", Rune: ' '}}
	case b < 0x20:
		// Ctrl + letter (a=1).
		return []Event{KeyEvent{Key: "ctrl+" + string(rune(b+'a'-1))}}
	case b < 0x80:
		return []Event{KeyEvent{Rune: rune(b), Key: string(rune(b))}}
	default:
		switch {
		case b&0xE0 == 0xC0:
			p.utf8Need = 1
		case b&0xF0 == 0xE0:
			p.utf8Need = 2
		case b&0xF8 == 0xF0:
			p.utf8Need = 3
		default:
			return nil
		}
		p.utf8Buf = []byte{b}
		return nil
	}
}

func (p *parser) feedEsc(b byte) []Event {
	switch b {
	case '[':
		p.state = stateCSI
		p.buf = p.buf[:0]
		return nil
	case 'O':
		p.state = stateSS3
		return nil
	case '_', 'P', ']':
		// APC (ESC _), DCS (ESC P), OSC (ESC ]). Body must be
		// silently consumed until ST or BEL — the terminal is replying
		// to one of our protocol queries (kitty graphics, OSC color),
		// the user did not press any key.
		p.state = stateString
		return nil
	default:
		p.state = stateGround
		if b >= 0x20 && b < 0x7f {
			return []Event{KeyEvent{Key: "alt+" + string(rune(b))}}
		}
		return []Event{KeyEvent{Key: "esc"}}
	}
}

func (p *parser) feedCSI(b byte) []Event {
	if (b >= 0x40 && b <= 0x7e) || b == '~' {
		body := string(p.buf)
		p.buf = p.buf[:0]
		p.state = stateGround
		return decodeCSI(body, b)
	}
	p.buf = append(p.buf, b)
	return nil
}

func (p *parser) feedSS3(b byte) []Event {
	p.state = stateGround
	switch b {
	case 'P':
		return []Event{KeyEvent{Key: "f1"}}
	case 'Q':
		return []Event{KeyEvent{Key: "f2"}}
	case 'R':
		return []Event{KeyEvent{Key: "f3"}}
	case 'S':
		return []Event{KeyEvent{Key: "f4"}}
	}
	return nil
}

// decodeCSI turns a CSI body (the bytes between "ESC [" and the final byte)
// plus the final byte into one or more events.
func decodeCSI(body string, final byte) []Event {
	if strings.HasPrefix(body, "<") && (final == 'M' || final == 'm') {
		return decodeSGRMouse(body[1:], final == 'M')
	}

	mod := 1
	num := 0
	if body != "" {
		parts := strings.Split(body, ";")
		num, _ = strconv.Atoi(parts[0])
		if len(parts) > 1 {
			mod, _ = strconv.Atoi(parts[1])
		}
	}
	prefix := modPrefix(mod)

	if final == '~' {
		switch num {
		case 2:
			return []Event{KeyEvent{Key: prefix + "insert"}}
		case 3:
			return []Event{KeyEvent{Key: prefix + "delete"}}
		case 5:
			return []Event{KeyEvent{Key: prefix + "pgup"}}
		case 6:
			return []Event{KeyEvent{Key: prefix + "pgdn"}}
		case 15:
			return []Event{KeyEvent{Key: prefix + "f5"}}
		case 17:
			return []Event{KeyEvent{Key: prefix + "f6"}}
		case 18:
			return []Event{KeyEvent{Key: prefix + "f7"}}
		case 19:
			return []Event{KeyEvent{Key: prefix + "f8"}}
		case 20:
			return []Event{KeyEvent{Key: prefix + "f9"}}
		case 21:
			return []Event{KeyEvent{Key: prefix + "f10"}}
		case 23:
			return []Event{KeyEvent{Key: prefix + "f11"}}
		case 24:
			return []Event{KeyEvent{Key: prefix + "f12"}}
		}
		return nil
	}

	switch final {
	case 'A':
		return []Event{KeyEvent{Key: prefix + "up"}}
	case 'B':
		return []Event{KeyEvent{Key: prefix + "down"}}
	case 'C':
		return []Event{KeyEvent{Key: prefix + "right"}}
	case 'D':
		return []Event{KeyEvent{Key: prefix + "left"}}
	case 'H':
		return []Event{KeyEvent{Key: prefix + "home"}}
	case 'F':
		return []Event{KeyEvent{Key: prefix + "end"}}
	case 'Z':
		return []Event{KeyEvent{Key: "shift+tab"}}
	}
	return nil
}

func modPrefix(mod int) string {
	switch mod {
	case 2:
		return "shift+"
	case 3:
		return "alt+"
	case 4:
		return "shift+alt+"
	case 5:
		return "ctrl+"
	case 6:
		return "ctrl+shift+"
	case 7:
		return "ctrl+alt+"
	case 8:
		return "ctrl+shift+alt+"
	}
	return ""
}

func decodeSGRMouse(body string, press bool) []Event {
	parts := strings.Split(body, ";")
	if len(parts) != 3 {
		return nil
	}
	code, _ := strconv.Atoi(parts[0])
	x, _ := strconv.Atoi(parts[1])
	y, _ := strconv.Atoi(parts[2])

	ev := MouseEvent{X: x, Y: y}
	if press {
		ev.Action = "press"
	} else {
		ev.Action = "release"
	}

	switch {
	case code&64 != 0:
		// Wheel events report only as "press".
		switch code & 3 {
		case 0:
			ev.Button = "wheel-up"
		case 1:
			ev.Button = "wheel-down"
		}
	case code&32 != 0:
		ev.Action = "motion"
		switch code & 3 {
		case 0:
			ev.Button = "left"
		case 1:
			ev.Button = "middle"
		case 2:
			ev.Button = "right"
		}
	default:
		switch code & 3 {
		case 0:
			ev.Button = "left"
		case 1:
			ev.Button = "middle"
		case 2:
			ev.Button = "right"
		}
	}
	return []Event{ev}
}
