package app

import (
	"sync"

	"randomvideo/internal/hd"
	"randomvideo/internal/logger"
)

// kittyTileCache memoizes the kitty escape sequence per (path, cellCols,
// cellRows) so that grid scrolling doesn't re-encode every frame.
var kittyTileCache sync.Map

type kittyTileKey struct {
	path     string
	cellCols uint32
	cellRows uint32
}

// kittyTileFor returns the cached kitty image escape sequence for path
// constrained to (cellCols, cellRows). Returns "" if loading or encoding
// fails — caller should fall back to text-only tiles.
func kittyTileFor(path string, cellCols, cellRows uint32) string {
	if path == "" {
		return ""
	}
	key := kittyTileKey{path: path, cellCols: cellCols, cellRows: cellRows}
	if v, ok := kittyTileCache.Load(key); ok {
		return v.(string)
	}
	img, err := hd.LoadImage(path)
	if err != nil {
		logger.Logf("kitty tile load %s: %v", path, err)
		return ""
	}
	enc, err := hd.EncodeKitty(img, cellCols, cellRows)
	if err != nil {
		logger.Logf("kitty tile encode %s: %v", path, err)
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
