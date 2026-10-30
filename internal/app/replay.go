package app

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"randomvideo/internal/config"
	"randomvideo/internal/genqueue"
	"randomvideo/internal/hd"
	"randomvideo/internal/logger"
	"randomvideo/internal/term"
)

// RunReplay drives the real App.loop without touching the user's TTY.
// stdin is replaced by a pipe that a script-feeder goroutine writes into;
// stdout is redirected to /dev/null. The kitty-graphics protocol is
// pinned to ProtoKitty so the renderer takes the inline-HD code path
// just like a real kitty session would.
//
// Use this to reproduce UI bugs — missed events, stuck loading flags,
// race conditions in the dispatch loop — without needing a kitty window
// open. Combined with the loop_heartbeat NDJSON events, the replay log
// captures the entire state evolution of a session for offline triage.
//
// Script grammar (one command per line; lines starting with '#' or empty
// are ignored):
//
//	wait <duration>      # e.g. wait 500ms, wait 3s
//	text <chars>         # type plain characters into the input
//	key <name>           # press a named key (enter, esc, tab, f1-f12,
//	                     # up, down, left, right, pgup, pgdn, home, end,
//	                     # delete, backspace)
//	quit                 # close the input pipe; pump emits EOF
//	                     # → loop exits cleanly
//
// Returns 0 on clean exit, 2 on script parse error or timeout.
func RunReplay(rootPath, scriptPath string, timeout time.Duration, cfg config.AppConfig) int {
	if scriptPath == "" {
		fmt.Fprintln(os.Stderr, "replay: --script <path> required")
		return 2
	}
	scriptBytes, err := os.ReadFile(scriptPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "replay: read script: %v\n", err)
		return 2
	}
	if rootPath == "" {
		rootPath = resolveStartupDir(cfg)
	}
	if rootPath != "" {
		if abs, aerr := filepath.Abs(rootPath); aerr == nil {
			rootPath = abs
		}
	}

	// Virtual TTY: stdin from a pipe (script writes here), stdout to
	// /dev/null. No raw mode, no alt screen.
	inR, inW, err := os.Pipe()
	if err != nil {
		fmt.Fprintf(os.Stderr, "replay: pipe: %v\n", err)
		return 2
	}
	defer inR.Close()
	defer inW.Close()

	// Output sink. By default the rendered byte stream is thrown away —
	// the replay exercises the loop, not a screen. Set RV_REPLAY_OUT to
	// a file path to capture it instead: that is the only way to verify
	// from here what the renderer actually emitted (which cells got
	// image data, whether a modal round-trip re-transmitted them),
	// since there is no terminal to look at.
	outPath := os.Getenv("RV_REPLAY_OUT")
	if outPath == "" {
		outPath = os.DevNull
	}
	out, err := os.OpenFile(outPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0644)
	if err != nil {
		fmt.Fprintf(os.Stderr, "replay: open %s: %v\n", outPath, err)
		return 2
	}
	defer out.Close()

	t := term.NewVirtual(inR, out)
	// Not deferring Restore — virtual term has nothing to restore.

	// Pin protocol to kitty; replay tests the loop, not detection. The
	// real Detect path is exercised by hd_detect logging in Run().
	hdSt.protocol = hd.ProtoKitty
	hdSt.detectErr = nil
	hdSt.detected = true
	logger.Event("replay_start",
		logger.F("script", scriptPath),
		logger.F("root", rootPath),
		logger.F("out", outPath),
		logger.F("timeout_sec", int(timeout.Seconds())),
	)

	// Match the user's actual ghostty layout so the replay exercises
	// the same code paths as a real session: bigger cell pixels, wider
	// terminal, optimal-bucket = 960. cellPxH > cellPxW reflects how
	// kitty/ghostty report cells — the encoder picks an optimal
	// thumbnail bucket from cellPxW × (cellW-1).
	a := &App{
		cfg:       cfg,
		rootPath:  rootPath,
		t:         t,
		events:    make(chan term.Event, 128),
		redraw:    make(chan struct{}, 1),
		cols:      161,
		rows:      60,
		gridCols:  defaultGridCols,
		gridRows:  defaultGridRows,
		gridZoom:  cfg.GridZoom,
		cellPxW:   19,
		cellPxH:   46,
		sortMode:  sortNameAsc,
		startedAt: time.Now(),
	}
	a.loadViewPrefs()
	loadTheme(configuredTheme(cfg))
	a.pool = genqueue.New(cfg, a.requestRedraw, a.imageReady)
	a.pool.SetCellPixels(a.cellPxW, a.cellPxH)

	go term.Pump(inR, int(inR.Fd()), a.events)

	if rootPath != "" {
		a.loadCachedFiles()
		a.mode = a.startBrowseMode()
		a.startScan("")
	} else {
		a.mode = modeDirInput
		a.initialPicker = true
	}
	a.render()

	// Run the real loop in a goroutine so we can wrap it with a hard
	// timeout — a stuck loop must not hang the test process.
	loopDone := make(chan error, 1)
	go func() {
		loopDone <- a.loop()
	}()

	// Run the script feeder synchronously — when it finishes, we close
	// the input pipe so the pump emits EOF and the loop exits cleanly.
	feedDone := make(chan error, 1)
	go func() {
		feedDone <- runScript(scriptBytes, inW)
	}()

	deadline := time.After(timeout)

	exitCode := 0
	select {
	case err := <-feedDone:
		if err != nil {
			logger.Error("replay script error", err)
			exitCode = 2
		}
		// Closing the input side makes Pump return EOFEvent → loop quits.
		_ = inW.Close()
		select {
		case <-loopDone:
		case <-time.After(5 * time.Second):
			logger.Warn("replay loop didn't return after EOF",
				logger.F("timeout_after_eof_ms", 5000),
			)
			exitCode = 2
		}
	case err := <-loopDone:
		if err != nil {
			logger.Error("replay loop error", err)
			exitCode = 2
		}
	case <-deadline:
		logger.Warn("replay hard timeout",
			logger.F("timeout_sec", int(timeout.Seconds())),
		)
		_ = inW.Close()
		exitCode = 2
	}

	logger.Event("replay_end", logger.F("exit_code", exitCode))
	return exitCode
}

// runScript parses and executes the replay script: each non-empty,
// non-comment line is a command. Returns nil on clean end (file
// exhausted or `quit`), an error on a malformed line.
func runScript(scriptBytes []byte, inW *os.File) error {
	scanner := bufio.NewScanner(strings.NewReader(string(scriptBytes)))
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		head := line
		rest := ""
		if i := strings.IndexByte(line, ' '); i >= 0 {
			head = line[:i]
			rest = strings.TrimSpace(line[i+1:])
		}
		switch head {
		case "wait":
			d, err := time.ParseDuration(rest)
			if err != nil {
				return fmt.Errorf("line %d: bad wait duration %q: %w", lineNo, rest, err)
			}
			logger.Event("replay_cmd",
				logger.F("line", lineNo),
				logger.F("cmd", "wait"),
				logger.F("duration_ms", d.Milliseconds()),
			)
			time.Sleep(d)
		case "text":
			logger.Event("replay_cmd",
				logger.F("line", lineNo),
				logger.F("cmd", "text"),
				logger.F("chars", rest),
			)
			if _, err := inW.Write([]byte(rest)); err != nil {
				return fmt.Errorf("line %d: write text: %w", lineNo, err)
			}
		case "key":
			seq, ok := keySequence(rest)
			if !ok {
				return fmt.Errorf("line %d: unknown key %q", lineNo, rest)
			}
			logger.Event("replay_cmd",
				logger.F("line", lineNo),
				logger.F("cmd", "key"),
				logger.F("name", rest),
			)
			if _, err := inW.Write([]byte(seq)); err != nil {
				return fmt.Errorf("line %d: write key: %w", lineNo, err)
			}
		case "quit":
			logger.Event("replay_cmd",
				logger.F("line", lineNo),
				logger.F("cmd", "quit"),
			)
			return nil
		default:
			return fmt.Errorf("line %d: unknown command %q", lineNo, head)
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("script scan: %w", err)
	}
	return nil
}

// keySequence maps a friendly key name to the raw escape bytes that
// term.Pump's parser turns into a KeyEvent of the same name. Mirrors
// internal/term/input.go's parser tables.
func keySequence(name string) (string, bool) {
	switch strings.ToLower(name) {
	case "enter", "return":
		return "\r", true
	case "esc", "escape":
		return "\x1b", true
	case "tab":
		return "\t", true
	case "space":
		return " ", true
	case "backspace":
		return "\x7f", true
	case "insert":
		return "\x1b[2~", true
	case "delete":
		return "\x1b[3~", true
	case "shift+delete":
		return "\x1b[3;2~", true
	case "up":
		return "\x1b[A", true
	case "down":
		return "\x1b[B", true
	case "right":
		return "\x1b[C", true
	case "left":
		return "\x1b[D", true
	case "home":
		return "\x1b[H", true
	case "end":
		return "\x1b[F", true
	case "pgup":
		return "\x1b[5~", true
	case "pgdn":
		return "\x1b[6~", true
	case "ctrl+up":
		return "\x1b[1;5A", true
	case "ctrl+down":
		return "\x1b[1;5B", true
	case "ctrl+right":
		return "\x1b[1;5C", true
	case "ctrl+left":
		return "\x1b[1;5D", true
	case "shift+up":
		return "\x1b[1;2A", true
	case "shift+down":
		return "\x1b[1;2B", true
	case "shift+right":
		return "\x1b[1;2C", true
	case "shift+left":
		return "\x1b[1;2D", true
	case "f1":
		return "\x1bOP", true
	case "f2":
		return "\x1bOQ", true
	case "f3":
		return "\x1bOR", true
	case "f4":
		return "\x1bOS", true
	case "f5":
		return "\x1b[15~", true
	case "f6":
		return "\x1b[17~", true
	case "f7":
		return "\x1b[18~", true
	case "f8":
		return "\x1b[19~", true
	case "f9":
		return "\x1b[20~", true
	case "f10":
		return "\x1b[21~", true
	case "f11":
		return "\x1b[23~", true
	case "f12":
		return "\x1b[24~", true
	}
	return "", false
}
