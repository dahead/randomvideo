// Package logger writes structured NDJSON events to a single log file.
//
// Each call produces exactly one line of JSON terminated by '\n'; the
// format keeps fields stable across releases so external tooling (jq,
// grep) can rely on them. Init must be called before any logging; until
// then Event/Info/Warn/Error/Logf are no-ops.
package logger

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime/debug"
	"sync"
	"time"
)

// Field is a single structured key-value attached to an event.
type Field struct {
	Key   string
	Value any
}

// F is a shorthand for building a Field inline.
func F(key string, value any) Field { return Field{Key: key, Value: value} }

var (
	mu      sync.Mutex
	out     *os.File
	enabled bool
)

// Init opens logPath for append-only NDJSON logging. If the file cannot be
// opened (permission, full disk) the package falls back to silently
// dropping records — the app must never die because the log misbehaves.
func Init(logPath string) {
	mu.Lock()
	defer mu.Unlock()
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		out = nil
		enabled = false
		return
	}
	out = f
	enabled = true
}

// Close flushes and closes the underlying file. Safe to call multiple times.
func Close() {
	mu.Lock()
	defer mu.Unlock()
	if out != nil {
		_ = out.Close()
		out = nil
		enabled = false
	}
}

// Event writes a single NDJSON record with the given event name plus
// arbitrary structured fields. Reserved keys ts/level/event are always
// produced by the logger; if a Field collides with one of them the field
// silently wins (intentional — caller may want to override level for an
// "event with warning level" pattern).
func Event(name string, fields ...Field) {
	emit("info", name, "", fields)
}

// Info writes a free-form info-level event with a "msg" field.
func Info(msg string, fields ...Field) {
	emit("info", "log", msg, fields)
}

// Warn writes a warning-level event.
func Warn(msg string, fields ...Field) {
	emit("warn", "log", msg, fields)
}

// Error writes an error-level event with the err.Error() embedded as
// "error". Safe to call with err == nil.
func Error(msg string, err error, fields ...Field) {
	if err != nil {
		fields = append(fields, F("error", err.Error()))
	}
	emit("error", "log", msg, fields)
}

// Crash logs an "app_exit_crash" event with the panic value, error string
// and a stack trace, then flushes the file. Used by the top-level
// recover() so the post-mortem is on disk before the process dies.
func Crash(panicValue any) {
	fields := []Field{
		F("panic", fmt.Sprintf("%v", panicValue)),
		F("stack", string(debug.Stack())),
	}
	emit("error", "app_exit_crash", "", fields)
	mu.Lock()
	if out != nil {
		_ = out.Sync()
	}
	mu.Unlock()
}

// Logf is a printf-shim kept for the legacy call-sites. New code should
// use Event/Info/Error with structured fields instead. Records under the
// "log" event with level=info and msg=formatted-string.
func Logf(format string, args ...any) {
	emit("info", "log", fmt.Sprintf(format, args...), nil)
}

// emit serialises a single record to NDJSON and writes it under the
// package mutex so concurrent goroutines don't interleave bytes.
func emit(level, event, msg string, fields []Field) {
	mu.Lock()
	defer mu.Unlock()
	if !enabled || out == nil {
		return
	}
	rec := make(map[string]any, 4+len(fields))
	rec["ts"] = time.Now().UTC().Format(time.RFC3339Nano)
	rec["level"] = level
	rec["event"] = event
	if msg != "" {
		rec["msg"] = msg
	}
	for _, f := range fields {
		rec[f.Key] = f.Value
	}
	enc, err := json.Marshal(rec)
	if err != nil {
		return
	}
	enc = append(enc, '\n')
	_, _ = out.Write(enc)
}
