package app

import (
	"os"
	"path/filepath"
	"strings"
	"sync"

	"randomvideo/internal/cache"
	"randomvideo/internal/hd"
	"randomvideo/internal/logger"
)

// kittyTileCache memoizes the kitty escape sequence per (thumbPath, cellCols,
// cellRows). thumbPath is the resolved bucket file, so two zoom levels do
// not collide.
var kittyTileCache sync.Map

type kittyTileKey struct {
	thumbPath string
	cellCols  uint32
	cellRows  uint32
}

// kittyTileFor returns the cached kitty image escape sequence for the
// thumbnail of path at the given bucket width and target cell box. Returns
// "" when the bucket thumbnail has not been generated yet — the caller is
// expected to have already requested generation through the genqueue Pool
// so a later render will pick it up.
func kittyTileFor(path string, bucket int, cellCols, cellRows uint32) string {
	if path == "" {
		return ""
	}
	thumbPath := cache.ThumbnailPath(path, bucket)
	if _, err := os.Stat(thumbPath); err != nil {
		return ""
	}

	key := kittyTileKey{thumbPath: thumbPath, cellCols: cellCols, cellRows: cellRows}
	if v, ok := kittyTileCache.Load(key); ok {
		return v.(string)
	}
	img, err := hd.LoadImage(thumbPath)
	if err != nil {
		logger.Logf("kitty tile load %s: %v", thumbPath, err)
		return ""
	}
	enc, err := hd.EncodeKitty(img, cellCols, cellRows)
	if err != nil {
		logger.Logf("kitty tile encode %s: %v", thumbPath, err)
		return ""
	}
	kittyTileCache.Store(key, enc)
	return enc
}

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
