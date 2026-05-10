package term

import (
	"reflect"
	"testing"
)

// feedAll drives the parser with the entire byte string and returns every
// event emitted, plus a final flush() to drain any pending lone-ESC.
func feedAll(b string) []Event {
	p := newParser()
	var out []Event
	for i := 0; i < len(b); i++ {
		out = append(out, p.feed(b[i])...)
	}
	out = append(out, p.flush()...)
	return out
}

func TestParserPrintable(t *testing.T) {
	got := feedAll("ab")
	want := []Event{
		KeyEvent{Key: "a", Rune: 'a'},
		KeyEvent{Key: "b", Rune: 'b'},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
}

func TestParserEnterTabBackspace(t *testing.T) {
	got := feedAll("\r\t\x7f")
	want := []Event{
		KeyEvent{Key: "enter"},
		KeyEvent{Key: "tab"},
		KeyEvent{Key: "backspace"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
}

func TestParserCtrlC(t *testing.T) {
	got := feedAll("\x03")
	want := []Event{KeyEvent{Key: "ctrl+c"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
}

func TestParserLoneEscapeFlushed(t *testing.T) {
	got := feedAll("\x1b")
	want := []Event{KeyEvent{Key: "esc"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
}

func TestParserArrows(t *testing.T) {
	got := feedAll("\x1b[A\x1b[B\x1b[C\x1b[D")
	want := []Event{
		KeyEvent{Key: "up"},
		KeyEvent{Key: "down"},
		KeyEvent{Key: "right"},
		KeyEvent{Key: "left"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
}

func TestParserDelete(t *testing.T) {
	got := feedAll("\x1b[3~")
	want := []Event{KeyEvent{Key: "delete"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
}

func TestParserShiftDelete(t *testing.T) {
	got := feedAll("\x1b[3;2~")
	want := []Event{KeyEvent{Key: "shift+delete"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
}

func TestParserFunctionKeys(t *testing.T) {
	got := feedAll("\x1b[15~\x1b[17~\x1b[18~")
	want := []Event{
		KeyEvent{Key: "f5"},
		KeyEvent{Key: "f6"},
		KeyEvent{Key: "f7"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
}

func TestParserMouseWheel(t *testing.T) {
	got := feedAll("\x1b[<64;10;5M")
	want := []Event{MouseEvent{Button: "wheel-up", Action: "press", X: 10, Y: 5}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
}

func TestParserMouseLeftPressRelease(t *testing.T) {
	got := feedAll("\x1b[<0;3;7M\x1b[<0;3;7m")
	want := []Event{
		MouseEvent{Button: "left", Action: "press", X: 3, Y: 7},
		MouseEvent{Button: "left", Action: "release", X: 3, Y: 7},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
}

func TestParserUTF8(t *testing.T) {
	got := feedAll("ö")
	want := []Event{KeyEvent{Key: "ö", Rune: 'ö'}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
}

func TestParserAltKey(t *testing.T) {
	got := feedAll("\x1ba")
	want := []Event{KeyEvent{Key: "alt+a"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
}

func TestVisibleWidthIgnoresAnsi(t *testing.T) {
	if got := VisibleWidth("\x1b[31mabc\x1b[0m"); got != 3 {
		t.Fatalf("got %d, want 3", got)
	}
}

func TestPadRightAndTruncate(t *testing.T) {
	if got := PadRight("ab", 5); got != "ab   " {
		t.Fatalf("PadRight=%q", got)
	}
	if got := Truncate("abcdef", 4); got != "ab.." {
		t.Fatalf("Truncate=%q", got)
	}
}

// TestParserAPCResponseSwallowed regresses the live bug where a kitty
// graphics OK reply ("\x1b_Gi=29832813;OK\x1b\\") was being parsed as
// a stream of fake key events ('=' == zoom in, 'O' == sort cycle, …).
// The parser must consume the entire APC body and emit nothing.
func TestParserAPCResponseSwallowed(t *testing.T) {
	got := feedAll("\x1b_Gi=29832813;OK\x1b\\")
	if len(got) != 0 {
		t.Fatalf("APC reply leaked %d events: %#v", len(got), got)
	}
}

func TestParserOSCSwallowedBEL(t *testing.T) {
	got := feedAll("\x1b]10;rgb:ffff/ffff/ffff\x07")
	if len(got) != 0 {
		t.Fatalf("OSC reply leaked %d events: %#v", len(got), got)
	}
}

func TestParserDCSSwallowed(t *testing.T) {
	got := feedAll("\x1bP1$rabc\x1b\\")
	if len(got) != 0 {
		t.Fatalf("DCS reply leaked %d events: %#v", len(got), got)
	}
}

// After consuming an APC the parser must be back in stateGround so a
// real keypress that follows still reaches the app.
func TestParserResumesAfterAPC(t *testing.T) {
	got := feedAll("\x1b_Gi=1;OK\x1b\\X")
	want := []Event{KeyEvent{Key: "X", Rune: 'X'}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v want %#v", got, want)
	}
}
