package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"randomvideo/internal/logger"
)

const (
	AppDirName            = "rv"
	ThumbsDirName         = "thumbs"
	ThemesDirName         = "themes"
	ConfigFilename        = "config.json"
	LastDirConfigFilename = "last_dirs.json"

	DefaultMaxCPUPercent = 50
	MaxLastDirs          = 10
	DefaultGridZoom      = 6

	// First-paint preview width: small = fast.
	DefaultFirstPreviewW = 240

	// GIF preview frame count. Two stages: lo gives the user a fast
	// first paint (5 frames) at PriVisible, hi adds the smoother
	// upgrade (10 frames) at PriUpgrade — both queued for visible
	// cells, lo always finishes first because it's queued first and
	// the encoder finishes 5 frames before 10. Caches keep both so
	// re-opening a directory shows the smooth version immediately.
	DefaultGifMaxFrames   = 5
	DefaultGifMaxFramesHi = 10
	DefaultGifEnabled     = true
	DefaultGifHiEnabled   = true

	// Random open: which files Space draws from, and how many draws the
	// session history (p / P) keeps.
	DefaultRandomPool       = RandomPoolVideos
	DefaultRandomHistoryLen = 20

	// Disk cache caps — total bytes for thumbnail / gif files in
	// ~/.cache/rv/thumbs. When a cap is exceeded after a write, the
	// oldest files of that kind are deleted. Configurable, can be set
	// to 0 to disable eviction.
	DefaultThumbCacheGB = 2
	DefaultGifCacheGB   = 5

	// DefaultTheme is the built-in theme used when none is configured.
	DefaultTheme = "default"
)

// configPathOverride is the optional --config <path> flag. Empty means
// "use the default ~/.config/rv/config.json". Set once at startup by
// main(); ConfigPath() respects it.
var configPathOverride string

// SetConfigPath records the user-supplied --config path so subsequent
// Load()/Save() round-trips hit the right file.
func SetConfigPath(p string) { configPathOverride = p }

// GridZoomSteps lists the discrete cell-row heights selectable via the
// zoom shortcut. Values double as kitty cell-row counts and as a coarse
// driver for the thumbnail bucket size picker.
var GridZoomSteps = []int{4, 6, 8, 10, 12, 16}

// ThumbBuckets is the discrete set of thumbnail widths produced by the
// generator. The renderer rounds up to the smallest bucket that fully
// covers the visible cell pixel width, so cache reuse stays high while
// images stay sharp.
var ThumbBuckets = []int{240, 360, 480, 640, 960, 1280}

// PickThumbBucket returns the smallest bucket >= targetPxW. If targetPxW
// exceeds the largest bucket, the largest is returned.
func PickThumbBucket(targetPxW int) int {
	for _, b := range ThumbBuckets {
		if b >= targetPxW {
			return b
		}
	}
	return ThumbBuckets[len(ThumbBuckets)-1]
}

// ClampGridZoom snaps z to the nearest valid GridZoomStep.
func ClampGridZoom(z int) int {
	if z <= GridZoomSteps[0] {
		return GridZoomSteps[0]
	}
	for i, s := range GridZoomSteps {
		if z == s {
			return s
		}
		if z < s {
			// Round to nearest neighbor.
			prev := GridZoomSteps[i-1]
			if s-z < z-prev {
				return s
			}
			return prev
		}
	}
	return GridZoomSteps[len(GridZoomSteps)-1]
}

var DefaultVideoExtensions = []string{
	".mp4", ".mkv", ".avi", ".mov", ".wmv", ".flv", ".webm",
}

var DefaultImageExtensions = []string{
	".jpg", ".jpeg", ".png", ".bmp", ".webp", ".gif", ".tiff",
}

// random_pool values.
const (
	RandomPoolVideos = "videos"
	RandomPoolImages = "images"
	RandomPoolAll    = "all"
)

// startup_dir special values; anything else is a directory path.
const (
	StartupPicker = "picker"
	StartupLast   = "last"
)

type AppConfig struct {
	VideoExtensions []string `json:"video_extensions"`
	ImageExtensions []string `json:"image_extensions"`
	MaxCPUPercent   int      `json:"max_cpu_percent"`
	GridZoom        int      `json:"grid_zoom"`
	MaxLastDirs     int      `json:"max_last_dirs"`

	// FirstPreviewW is the width (px) of the fast first-paint
	// thumbnail bucket. Smaller = faster first paint, less sharp.
	// 240 is a good default; 360 trades a bit of speed for
	// visibility on big terminals.
	FirstPreviewW int `json:"first_preview_w"`

	// Final preview quality is intentionally NOT a config knob — the
	// renderer derives the optimal bucket from the cell pixel size on
	// every paint, so it scales with terminal + zoom automatically.

	// GifEnabled toggles GIF preview generation entirely. When false,
	// scheduleVisibleAndAhead skips KindGif and never probes
	// KittyAnim — saves ffmpeg cycles + disk on a slow box. Can also
	// be flipped at runtime with F6.
	GifEnabled bool `json:"gif_enabled"`

	// GifMaxFrames is the lo-quality (first-paint) gif frame count —
	// what the user sees within the first second after the viewport
	// settles. Default 5: enough for the "lebendig" effect, cheap to
	// transcode and serialize.
	GifMaxFrames int `json:"gif_max_frames"`

	// GifHiEnabled gates the second-stage hi-quality gif encode. When
	// true (default), every visible video also gets a 10-frame upgrade
	// scheduled at PriUpgrade — runs after viewport lo gifs drain and
	// in-place-replaces the lo animation via shared kitty image id.
	// When false, only lo gifs are produced (saves cache + ffmpeg).
	GifHiEnabled bool `json:"gif_hi_enabled"`

	// GifMaxFramesHi is the hi-quality upgrade frame count. Default 10:
	// noticeably smoother than lo without doubling TTY bandwidth on
	// every frame switch (per-frame APC payload is the same kilobyte
	// range as lo since the bucket is identical — only the count
	// changes).
	GifMaxFramesHi int `json:"gif_max_frames_hi"`

	// ColorSubdirNames tints file names in the list view with the
	// colour of their subdirectory. Grid frames are always tinted.
	ColorSubdirNames bool `json:"color_subdir_names"`

	// RandomPool selects what random open draws from: "videos",
	// "images" or "all".
	RandomPool string `json:"random_pool"`

	// RandomHistoryLen is how many random draws the session keeps.
	RandomHistoryLen int `json:"random_history_len"`

	// View state, saved whenever the user changes it so the next start
	// looks the same. Empty / zero values mean "built-in default"; the
	// app validates them against its own mode names.
	SortMode   string `json:"sort_mode"`
	GroupMode  string `json:"group_mode"`
	View       string `json:"view"`
	GridCols   int    `json:"grid_cols"`
	GridRows   int    `json:"grid_rows"`
	ShowFooter bool   `json:"show_footer"`

	// StartupDir decides what rv opens when started without a
	// directory argument: "picker" (recent-directories list), "last"
	// (the most recent directory) or an absolute path.
	StartupDir string `json:"startup_dir"`

	// FolderSeparators starts every folder block on a new grid row with
	// the folder name above it (and a header line in the list) while
	// folder grouping is on.
	FolderSeparators bool `json:"folder_separators"`

	// Disk caches: total bytes for thumbnail / gif files in
	// ~/.cache/rv/thumbs. When a cap is exceeded after a write, the
	// oldest files (mtime) are evicted by cache.EnforceLimits. Set
	// to 0 to disable eviction for that kind.
	ThumbCacheGB int `json:"thumb_cache_gb"`
	GifCacheGB   int `json:"gif_cache_gb"`

	// Theme names the colour theme; ThemeBuiltin selects the built-in
	// theme of that name instead of ~/.config/rv/themes/<name>.json.
	Theme        string `json:"theme"`
	ThemeBuiltin bool   `json:"theme_builtin"`
}

func (c AppConfig) AllExtensions() map[string]bool {
	m := c.VideoExtensionSet()
	for k, v := range c.ImageExtensionSet() {
		m[k] = v
	}
	return m
}

func (c AppConfig) VideoExtensionSet() map[string]bool {
	m := make(map[string]bool, len(c.VideoExtensions))
	for _, e := range c.VideoExtensions {
		m[strings.ToLower(e)] = true
	}
	return m
}

func (c AppConfig) ImageExtensionSet() map[string]bool {
	m := make(map[string]bool, len(c.ImageExtensions))
	for _, e := range c.ImageExtensions {
		m[strings.ToLower(e)] = true
	}
	return m
}

// xdgDir returns $<env>/rv, or ~/<fallback>/rv when the variable is
// unset or not absolute (the XDG spec says to ignore relative paths).
// The directory is created if missing.
func xdgDir(env, fallback string) string {
	base := os.Getenv(env)
	if !filepath.IsAbs(base) {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, fallback)
	}
	dir := filepath.Join(base, AppDirName)
	_ = os.MkdirAll(dir, 0755)
	return dir
}

// ConfigDir holds config.json, last_dirs.json and themes/.
func ConfigDir() string { return xdgDir("XDG_CONFIG_HOME", ".config") }

// CacheDir holds the thumbnails and the per-directory scan cache; it is
// safe to delete at any time.
func CacheDir() string { return xdgDir("XDG_CACHE_HOME", ".cache") }

func ConfigPath() string {
	if configPathOverride != "" {
		return configPathOverride
	}
	return filepath.Join(ConfigDir(), ConfigFilename)
}
func LastDirsPath() string { return filepath.Join(ConfigDir(), LastDirConfigFilename) }

// ThemesDir returns the (possibly newly created) user theme directory.
func ThemesDir() string {
	dir := filepath.Join(ConfigDir(), ThemesDirName)
	_ = os.MkdirAll(dir, 0755)
	return dir
}

// LogPath returns the NDJSON log destination. Default is /tmp/randomvideo.log
// (Arch convention: /var/log requires root; /tmp is the right scratch
// location for an unprivileged user app). Override via env RV_LOG.
func LogPath() string {
	if p := os.Getenv("RV_LOG"); p != "" {
		return p
	}
	return "/tmp/randomvideo.log"
}
func ThumbsDir() string {
	dir := filepath.Join(CacheDir(), ThumbsDirName)
	_ = os.MkdirAll(dir, 0755)
	return dir
}

func defaultConfig() AppConfig {
	return AppConfig{
		VideoExtensions: DefaultVideoExtensions,
		ImageExtensions: DefaultImageExtensions,
		MaxCPUPercent:   DefaultMaxCPUPercent,
		GridZoom:        DefaultGridZoom,
		MaxLastDirs:     MaxLastDirs,
		FirstPreviewW:   DefaultFirstPreviewW,
		GifEnabled:      DefaultGifEnabled,
		GifMaxFrames:    DefaultGifMaxFrames,
		GifHiEnabled:    DefaultGifHiEnabled,
		GifMaxFramesHi:  DefaultGifMaxFramesHi,
		ThumbCacheGB:    DefaultThumbCacheGB,
		GifCacheGB:      DefaultGifCacheGB,

		RandomPool:       DefaultRandomPool,
		RandomHistoryLen: DefaultRandomHistoryLen,
		StartupDir:       StartupPicker,
		FolderSeparators: true,
		Theme:            DefaultTheme,
		ThemeBuiltin:     true,
	}
}

// ClampMaxLastDirs returns n bounded to a sane range; falls back to the
// default when the input is non-positive or absurdly large.
func ClampMaxLastDirs(n int) int {
	if n <= 0 {
		return MaxLastDirs
	}
	if n > 100 {
		return 100
	}
	return n
}

// Load reads ~/.config/rv/config.json. On any failure (missing, invalid),
// it returns sensible defaults and writes them to disk on first run.
func Load() AppConfig {
	data, err := os.ReadFile(ConfigPath())
	if err != nil {
		cfg := defaultConfig()
		Save(cfg)
		logger.Logf("config: created defaults at %s", ConfigPath())
		return cfg
	}
	var cfg AppConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		logger.Logf("config: parse error: %v — using defaults", err)
		return defaultConfig()
	}

	// Forward-migration: a config file written by an older build is
	// missing newly-introduced fields. JSON unmarshal silently leaves
	// them at the zero value, which for `bool` means GifEnabled=false
	// even though the user never opted out. Re-decode into a raw map
	// to detect "key absent" vs "key explicitly set", and fall back to
	// the documented default for the absent ones.
	var raw map[string]json.RawMessage
	_ = json.Unmarshal(data, &raw)
	if _, ok := raw["gif_enabled"]; !ok {
		cfg.GifEnabled = DefaultGifEnabled
	}
	if _, ok := raw["gif_hi_enabled"]; !ok {
		cfg.GifHiEnabled = DefaultGifHiEnabled
	}
	if _, ok := raw["first_preview_w"]; !ok {
		cfg.FirstPreviewW = DefaultFirstPreviewW
	}
	if _, ok := raw["thumb_cache_gb"]; !ok {
		cfg.ThumbCacheGB = DefaultThumbCacheGB
	}
	if _, ok := raw["folder_separators"]; !ok {
		cfg.FolderSeparators = true
	}
	if _, ok := raw["gif_cache_gb"]; !ok {
		cfg.GifCacheGB = DefaultGifCacheGB
	}
	if len(cfg.VideoExtensions) == 0 {
		cfg.VideoExtensions = DefaultVideoExtensions
	}
	if len(cfg.ImageExtensions) == 0 {
		cfg.ImageExtensions = DefaultImageExtensions
	}
	if cfg.MaxCPUPercent <= 0 || cfg.MaxCPUPercent > 100 {
		cfg.MaxCPUPercent = DefaultMaxCPUPercent
	}
	cfg.GridZoom = ClampGridZoom(cfg.GridZoom)
	cfg.MaxLastDirs = ClampMaxLastDirs(cfg.MaxLastDirs)
	if cfg.FirstPreviewW <= 0 {
		cfg.FirstPreviewW = DefaultFirstPreviewW
	}
	if cfg.GifMaxFrames <= 0 {
		cfg.GifMaxFrames = DefaultGifMaxFrames
	}
	if cfg.GifMaxFramesHi <= 0 {
		cfg.GifMaxFramesHi = DefaultGifMaxFramesHi
	}
	if cfg.ThumbCacheGB < 0 {
		cfg.ThumbCacheGB = DefaultThumbCacheGB
	}
	if cfg.GifCacheGB < 0 {
		cfg.GifCacheGB = DefaultGifCacheGB
	}
	switch cfg.RandomPool {
	case RandomPoolVideos, RandomPoolImages, RandomPoolAll:
	default:
		cfg.RandomPool = DefaultRandomPool
	}
	if cfg.RandomHistoryLen <= 0 {
		cfg.RandomHistoryLen = DefaultRandomHistoryLen
	}
	if cfg.StartupDir == "" {
		cfg.StartupDir = StartupPicker
	}
	if cfg.Theme == "" {
		cfg.Theme = DefaultTheme
		cfg.ThemeBuiltin = true
	}
	SetMaxLastDirsLimit(cfg.MaxLastDirs)

	// Re-persist so the on-disk file gains any newly-added fields
	// next time it's read. Idempotent — a config file already at the
	// current schema is rewritten byte-identical.
	Save(cfg)

	logger.Event("config_loaded",
		logger.F("path", ConfigPath()),
		logger.F("max_cpu_percent", cfg.MaxCPUPercent),
		logger.F("grid_zoom", cfg.GridZoom),
		logger.F("max_last_dirs", cfg.MaxLastDirs),
		logger.F("first_preview_w", cfg.FirstPreviewW),
		logger.F("gif_enabled", cfg.GifEnabled),
		logger.F("gif_max_frames", cfg.GifMaxFrames),
		logger.F("gif_hi_enabled", cfg.GifHiEnabled),
		logger.F("gif_max_frames_hi", cfg.GifMaxFramesHi),
		logger.F("color_subdir_names", cfg.ColorSubdirNames),
		logger.F("random_pool", cfg.RandomPool),
		logger.F("random_history_len", cfg.RandomHistoryLen),
		logger.F("startup_dir", cfg.StartupDir),
		logger.F("folder_separators", cfg.FolderSeparators),
		logger.F("theme", cfg.Theme),
		logger.F("theme_builtin", cfg.ThemeBuiltin),
		logger.F("thumb_cache_gb", cfg.ThumbCacheGB),
		logger.F("gif_cache_gb", cfg.GifCacheGB),
		logger.F("video_extensions", cfg.VideoExtensions),
		logger.F("image_extensions", cfg.ImageExtensions),
	)
	return cfg
}

func Save(cfg AppConfig) {
	data, _ := json.MarshalIndent(cfg, "", "  ")
	_ = os.WriteFile(ConfigPath(), data, 0644)
}
