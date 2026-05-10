package app

import (
	"path/filepath"
	"strings"

	"randomvideo/internal/hd"
)

// inlineHDEnabled reports whether the grid view should emit kitty images.
// Sixel/iTerm don't tile cleanly into a cell grid, so they fall back to
// text-only tiles.
func (a *App) inlineHDEnabled() bool {
	proto, _ := a.detectProtocol()
	return proto == hd.ProtoKitty
}

// isVideo reports whether path's extension is in the configured video set.
func (a *App) isVideo(path string) bool {
	return a.cfg.VideoExtensionSet()[strings.ToLower(filepath.Ext(path))]
}
