//go:build windows

package term

import (
	"io"
	"os"
)

// QueryCellPixelSize is a stub on Windows — terminals there generally do not
// reply to CSI 16t. Callers fall back to a default cell pixel size.
func QueryCellPixelSize(in *os.File, w io.Writer) (pxCol, pxRow int, ok bool) {
	return 0, 0, false
}
