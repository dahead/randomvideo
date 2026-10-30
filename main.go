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
	"randomvideo/internal/theme"
)

const usageBanner = `rv — randomvideo: terminal video / image browser with kitty inline previews.

Usage:
  rv [flags] <path>

Flags:
  --config <path>      use <path> instead of ~/.config/rv/config.json
  --theme <name>       use ~/.config/rv/themes/<name>.json and remember it
  --builtin-theme <name>  use the built-in theme <name> and remember it
  --clear-history      delete the last-directory history and exit
  --headless           run without TUI: scan and exit (for self-tests)
  --replay --script <f>  run TUI loop in replay mode (virtual TTY,
                       scriptable keystrokes from <f>)
  --filter <text>      headless: filter substring applied during scan
  --wait-cache         headless: also schedule encoder pool until it drains
  --visible <n>        headless: leading-N files to pre-cache when --wait-cache
  --timeout <dur>      headless / replay: hard timeout (e.g. 5m)

Config:
  Default location is ~/.config/rv/config.json ($XDG_CONFIG_HOME/rv).
  Override with --config. Thumbnails live in ~/.cache/rv
  ($XDG_CACHE_HOME/rv) and can be deleted at any time.
  Edit it to change cache caps (thumb_cache_gb, gif_cache_gb), the
  first-paint thumbnail bucket (first_preview_w), GIF settings
  (gif_enabled, gif_max_frames), and CPU budget (max_cpu_percent).

Logs:
  NDJSON to /tmp/randomvideo.log (override via env RV_LOG).
  Set RV_REPLAY_OUT=<file> to capture the replay harness's output.
  Inspect a session with: jq -c . /tmp/randomvideo.log
`

func main() {
	flag.Usage = func() { fmt.Fprint(os.Stderr, usageBanner) }

	var (
		configPath   = flag.String("config", "", "use <path> instead of the default ~/.config/rv/config.json")
		clearHistory = flag.Bool("clear-history", false, "delete the last-directory history (~/.config/rv/last_dirs.json) and exit")
		themeFile    = flag.String("theme", "", "use ~/.config/rv/themes/<name>.json and remember it")
		themeBuiltin = flag.String("builtin-theme", "", "use the built-in theme <name> and remember it")
		headless     = flag.Bool("headless", false, "run without TUI: scan and exit (for self-tests)")
		replay       = flag.Bool("replay", false, "run TUI loop in replay mode: virtual TTY, scriptable keystrokes (--script <path>)")
		scriptFile   = flag.String("script", "", "replay: path to script file (key/text/wait/quit commands)")
		filterFlag   = flag.String("filter", "", "headless: filter substring applied during scan")
		waitCache    = flag.Bool("wait-cache", false, "headless: also schedule encoder pool and wait until it drains")
		hlTimeout    = flag.Duration("timeout", 5*time.Minute, "headless / replay: hard timeout")
		hlVisible    = flag.Int("visible", 80, "headless: how many leading files to pre-cache when --wait-cache is set")
	)
	flag.Parse()

	if *configPath != "" {
		config.SetConfigPath(*configPath)
	}

	logger.Init(config.LogPath())
	defer logger.Close()

	if *clearHistory {
		if err := config.ClearLastDirs(); err != nil {
			fmt.Fprintf(os.Stderr, "clear-history: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("history cleared")
		logger.Event("history_cleared")
		os.Exit(0)
	}

	cfg := config.Load()
	if *themeFile != "" && *themeBuiltin != "" {
		fmt.Fprintln(os.Stderr, "Error: --theme and --builtin-theme are mutually exclusive")
		os.Exit(1)
	}
	if *themeFile != "" {
		selectTheme(&cfg, theme.Ref{Name: *themeFile})
	}
	if *themeBuiltin != "" {
		selectTheme(&cfg, theme.Ref{Name: *themeBuiltin, Builtin: true})
	}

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
		logger.F("config_path", config.ConfigPath()),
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

// selectTheme stores ref in the config, or exits listing the available
// themes when it does not exist.
func selectTheme(cfg *config.AppConfig, ref theme.Ref) {
	if !theme.Exists(ref) {
		fmt.Fprintf(os.Stderr, "Error: unknown theme %q. Available themes:\n", ref.Label())
		for _, r := range theme.List() {
			fmt.Fprintf(os.Stderr, "  %s\n", r.Label())
		}
		logger.Event("app_exit_normal", logger.F("code", 1))
		os.Exit(1)
	}
	cfg.Theme = ref.Name
	cfg.ThemeBuiltin = ref.Builtin
	config.Save(*cfg)
	logger.Event("theme_selected", logger.F("theme", ref.Name), logger.F("builtin", ref.Builtin))
}
