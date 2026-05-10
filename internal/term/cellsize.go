package term

import (
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// QueryKittyGraphics asks the terminal directly whether it supports the
// kitty graphics protocol by transmitting a 1×1 query-mode image and
// waiting up to 500 ms for the APC reply. Returns (ok, rawBytes) where
// rawBytes is the buffered terminal response (useful to log when ok is
// false so we can see whether the terminal answered at all).
//
// To avoid hanging when the terminal doesn't understand the kitty APC
// at all, the query is followed by a Device-Attributes-1 (`\x1b[c`)
// request. Every conformant terminal answers DA1 with `\x1b[?…c`, so
// catching that closing 'c' guarantees the read loop terminates well
// before the timeout. Any kitty-style `;OK` response would have arrived
// in the same window.
//
// Same TTY-direct-read constraint as QueryCellPixelSize: must run in
// raw mode and before the input pump starts.
func QueryKittyGraphics(in *os.File, w io.Writer) (bool, []byte) {
	// i=31 arbitrary id, a=q query (don't actually display), t=d direct
	// payload, f=24 RGB, s=1 v=1 one pixel, "AAAA" = 3 bytes of zero.
	if _, err := io.WriteString(w, "\x1b_Gi=31,a=q,t=d,f=24,s=1,v=1;AAAA\x1b\\\x1b[c"); err != nil {
		return false, nil
	}
	fd := int(in.Fd())
	deadline := time.Now().Add(500 * time.Millisecond)
	var resp []byte
	var b [1]byte
	sawDA1Closer := false

	for time.Now().Before(deadline) {
		ms := int(time.Until(deadline) / time.Millisecond)
		if ms < 0 {
			ms = 0
		}
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		n, err := unix.Poll(fds, ms)
		if err != nil || n <= 0 {
			continue
		}
		n2, err := in.Read(b[:])
		if err != nil || n2 == 0 {
			break
		}
		resp = append(resp, b[0])
		// DA1 reply ends with 'c' (`\x1b[?…c`); use that as the cutoff
		// instead of waiting for the timeout.
		if b[0] == 'c' && containsBytes(resp, []byte("\x1b[?")) {
			sawDA1Closer = true
			break
		}
		if len(resp) > 1024 {
			break
		}
	}
	_ = sawDA1Closer

	// Kitty answers with `\x1b_Gi=31;OK\x1b\\` (or a non-OK status). The
	// presence of an APC framed reply containing OK is the strict marker.
	s := string(resp)
	ok := strings.Contains(s, "\x1b_G") && strings.Contains(s, ";OK")
	return ok, resp
}

func containsBytes(haystack, needle []byte) bool {
	if len(needle) == 0 {
		return true
	}
	for i := 0; i+len(needle) <= len(haystack); i++ {
		match := true
		for j := 0; j < len(needle); j++ {
			if haystack[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// QueryCellPixelSize asks the terminal for its character cell pixel size via
// the CSI 16t escape and returns (pxCol, pxRow). Returns ok=false if the
// terminal does not respond within ~200ms.
//
// Must be called while the terminal is in raw mode and before any input
// pump goroutine starts reading from in — bytes are consumed directly.
func QueryCellPixelSize(in *os.File, w io.Writer) (pxCol, pxRow int, ok bool) {
	if _, err := io.WriteString(w, "\x1b[16t"); err != nil {
		return 0, 0, false
	}
	fd := int(in.Fd())
	deadline := time.Now().Add(200 * time.Millisecond)
	var resp []byte
	var oneByte [1]byte

	for time.Now().Before(deadline) {
		ms := int(time.Until(deadline) / time.Millisecond)
		if ms < 0 {
			ms = 0
		}
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		n, err := unix.Poll(fds, ms)
		if err != nil || n <= 0 {
			continue
		}
		n2, err := in.Read(oneByte[:])
		if err != nil || n2 == 0 {
			return 0, 0, false
		}
		resp = append(resp, oneByte[0])
		if oneByte[0] == 't' {
			break
		}
		if len(resp) > 64 {
			break
		}
	}

	s := string(resp)
	i := strings.Index(s, "\x1b[6;")
	if i < 0 {
		return 0, 0, false
	}
	body := s[i+4:]
	j := strings.Index(body, "t")
	if j < 0 {
		return 0, 0, false
	}
	parts := strings.Split(body[:j], ";")
	if len(parts) != 2 {
		return 0, 0, false
	}
	h, err1 := strconv.Atoi(parts[0])
	wpx, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || wpx <= 0 || h <= 0 {
		return 0, 0, false
	}
	return wpx, h, true
}
