package logger

import (
	"io"
	"log"
	"os"
)

var l *log.Logger

// Init opens logPath for append-write logging. If the file cannot be opened,
// logging silently goes to io.Discard.
func Init(logPath string) {
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		l = log.New(io.Discard, "", 0)
		return
	}
	l = log.New(f, "", log.LstdFlags)
	l.Printf("=== rv started ===")
}

func Logf(format string, args ...any) {
	if l != nil {
		l.Printf(format, args...)
	}
}
