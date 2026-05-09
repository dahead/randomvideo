package app

import (
	"crypto/sha256"
	"encoding/binary"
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

// kittyAnimCache memoizes the full kitty animation escape stream (frames +
// start command) per (gifPath, cellCols, cellRows). Decoding+encoding a GIF
// is non-trivial so this avoids repeating the work each render.
var kittyAnimCache sync.Map

type kittyAnimKey struct {
	gifPath  string
	cellCols uint32
	cellRows uint32
}

// gifKittyID derives a stable kitty image id from a file path. The id is
// non-zero so kitty does not auto-allocate. Collisions across different
// paths are exceedingly rare; if they happen the second image overwrites
// the first — fine for our use because cells never share a path.
func gifKittyID(path string) uint32 {
	h := sha256.Sum256([]byte(path))
	id := binary.BigEndian.Uint32(h[:4])
	if id == 0 {
		id = 1
	}
	return id
}

// kittyAnimFor returns the kitty animation escape sequence to display the
// cached GIF for path at (cellCols, cellRows). Returns "" if no GIF is
// cached yet — caller should fall back to a static thumbnail.
//
// First call for a (gifPath, cellCols, cellRows) decodes the GIF and
// encodes the protocol stream; subsequent calls return the cached string.
func kittyAnimFor(path string, bucket int, cellCols, cellRows uint32) string {
	if path == "" {
		return ""
	}
	gifPath := cache.GifPath(path, bucket)
	if _, err := os.Stat(gifPath); err != nil {
		return ""
	}

	key := kittyAnimKey{gifPath: gifPath, cellCols: cellCols, cellRows: cellRows}
	if v, ok := kittyAnimCache.Load(key); ok {
		return v.(string)
	}

	g, err := hd.LoadGIF(gifPath)
	if err != nil {
		logger.Logf("kitty anim load %s: %v", gifPath, err)
		return ""
	}
	frames, delays := hd.ComposeFrames(g)
	if len(frames) == 0 {
		logger.Logf("kitty anim %s: no frames", gifPath)
		return ""
	}
	id := gifKittyID(path)
	enc, err := hd.EncodeKittyAnim(frames, delays, id, cellCols, cellRows)
	if err != nil {
		logger.Logf("kitty anim encode %s: %v", gifPath, err)
		return ""
	}
	kittyAnimCache.Store(key, enc)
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
