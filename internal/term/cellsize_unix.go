//go:build !windows

package term

import (
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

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
