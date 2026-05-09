package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"randomvideo/internal/logger"
)

const (
	CacheDirName          = ".rv_cache"
	ThumbsDirName         = "thumbs"
	ConfigFilename        = "config.json"
	LastDirConfigFilename = "last_dirs.json"
	LogFilename           = "rv.log"

	DefaultMaxCPUPercent = 50
	MaxLastDirs          = 10
)

var DefaultVideoExtensions = []string{
	".mp4", ".mkv", ".avi", ".mov", ".wmv", ".flv", ".webm",
}

var DefaultImageExtensions = []string{
	".jpg", ".jpeg", ".png", ".bmp", ".webp", ".gif", ".tiff",
}

type AppConfig struct {
	VideoExtensions []string `json:"video_extensions"`
	ImageExtensions []string `json:"image_extensions"`
	MaxCPUPercent   int      `json:"max_cpu_percent"`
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

// CacheDir returns the (possibly newly created) cache directory path.
func CacheDir() string {
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, CacheDirName)
	_ = os.MkdirAll(dir, 0755)
	return dir
}

func ConfigPath() string   { return filepath.Join(CacheDir(), ConfigFilename) }
func LastDirsPath() string { return filepath.Join(CacheDir(), LastDirConfigFilename) }
func LogPath() string      { return filepath.Join(CacheDir(), LogFilename) }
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
	}
}

// Load reads ~/.rv_cache/config.json. On any failure (missing, invalid),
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
	if len(cfg.VideoExtensions) == 0 {
		cfg.VideoExtensions = DefaultVideoExtensions
	}
	if len(cfg.ImageExtensions) == 0 {
		cfg.ImageExtensions = DefaultImageExtensions
	}
	if cfg.MaxCPUPercent <= 0 || cfg.MaxCPUPercent > 100 {
		cfg.MaxCPUPercent = DefaultMaxCPUPercent
	}
	logger.Logf("config: loaded, video=%v image=%v cpu=%d%%", cfg.VideoExtensions, cfg.ImageExtensions, cfg.MaxCPUPercent)
	return cfg
}

func Save(cfg AppConfig) {
	data, _ := json.MarshalIndent(cfg, "", "  ")
	_ = os.WriteFile(ConfigPath(), data, 0644)
}
