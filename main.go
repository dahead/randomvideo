package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"randomvideo/internal/app"
	"randomvideo/internal/config"
	"randomvideo/internal/logger"
)

func main() {
	var (
		headless   = flag.Bool("headless", false, "run without TUI: scan and exit (for self-tests)")
		selftest   = flag.Bool("selftest", false, "run full pipeline self-test (scan + cache + kitty encode), reports PASS/FAIL")
		replay     = flag.Bool("replay", false, "run TUI loop in replay mode: virtual TTY, scriptable keystrokes (--script <path>)")
		scriptFile = flag.String("script", "", "replay: path to script file (key/text/wait/quit commands)")
		filterFlag = flag.String("filter", "", "headless: filter substring applied during scan")
		waitCache  = flag.Bool("wait-cache", false, "headless: also schedule encoder pool and wait until it drains")
		hlTimeout  = flag.Duration("timeout", 5*time.Minute, "headless / selftest / replay: hard timeout")
		hlVisible  = flag.Int("visible", 80, "headless: how many leading files to pre-cache when --wait-cache is set")
		stSample   = flag.Int("sample", 10, "selftest: how many files to schedule + verify")
	)
	flag.Parse()

	logger.Init(config.LogPath())
	defer logger.Close()

	cfg := config.Load()

	defer func() {
		if r := recover(); r != nil {
			logger.Crash(r)
			fmt.Fprintf(os.Stderr, "rv crashed: %v\n", r)
			os.Exit(2)
		}
	}()

	logger.Event("app_start",
		logger.F("pid", os.Getpid()),
		logger.F("headless", *headless),
		logger.F("go", runtime.Version()),
		logger.F("cpu_count", runtime.NumCPU()),
		logger.F("max_cpu_percent", cfg.MaxCPUPercent),
		logger.F("log_path", config.LogPath()),
	)

	var rootPath string
	if flag.NArg() > 0 {
		rootPath = flag.Arg(0)
		if _, err := os.Stat(rootPath); os.IsNotExist(err) {
			logger.Error("root path missing", err, logger.F("root", rootPath))
			fmt.Fprintf(os.Stderr, "Error: path does not exist: %s\n", rootPath)
			logger.Event("app_exit_normal", logger.F("code", 1))
			os.Exit(1)
		}
		if abs, err := filepath.Abs(rootPath); err == nil {
			rootPath = abs
		}
		if !*headless {
			config.AddLastDir(rootPath)
		}
	}

	if *selftest {
		code := app.RunSelfTest(rootPath, *stSample, *hlTimeout, cfg)
		logger.Event("app_exit_normal", logger.F("code", code))
		os.Exit(code)
	}

	if *replay {
		code := app.RunReplay(rootPath, *scriptFile, *hlTimeout, cfg)
		logger.Event("app_exit_normal", logger.F("code", code))
		os.Exit(code)
	}

	if *headless {
		code := app.RunHeadless(rootPath, *filterFlag, *waitCache, *hlVisible, *hlTimeout, cfg)
		logger.Event("app_exit_normal", logger.F("code", code))
		os.Exit(code)
	}

	if err := app.Run(rootPath, cfg); err != nil {
		logger.Error("app fatal", err)
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		logger.Event("app_exit_normal", logger.F("code", 1))
		os.Exit(1)
	}
	logger.Event("app_exit_normal", logger.F("code", 0))
}
