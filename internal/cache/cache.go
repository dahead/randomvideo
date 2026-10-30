package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"randomvideo/internal/config"
)

// Data is the per-root scan cache: which files were found and the last-known
// modification times. Thumbnail paths are derived from filePath+bucket at
// render time (see ThumbnailPath/GifPath), so the cache only persists the
// list itself. The Thumbnails field is retained for legacy on-disk caches
// and is no longer written.
type Data struct {
	RootPath   string               `json:"root_path"`
	Files      []string             `json:"files"`
	Thumbnails map[string]string    `json:"thumbnails,omitempty"`
	ModTimes   map[string]time.Time `json:"mod_times,omitempty"`
	Created    map[string]time.Time `json:"created,omitempty"`
	Sizes      map[string]int64     `json:"sizes,omitempty"`
	LastScan   time.Time            `json:"last_scan"`
}

// Path returns the per-root cache file path. The root is hashed so that two
// roots with the same basename do not collide.
func Path(root string) string {
	absPath, _ := filepath.Abs(root)
	hash := sha256.Sum256([]byte(absPath))
	hashStr := hex.EncodeToString(hash[:8])
	return filepath.Join(config.CacheDir(), fmt.Sprintf("cache_%s.json", hashStr))
}

func Load(root string) (*Data, error) {
	data, err := os.ReadFile(Path(root))
	if err != nil {
		return nil, err
	}
	var c Data
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

func Save(d *Data) error {
	data, err := json.Marshal(d)
	if err != nil {
		return err
	}
	return os.WriteFile(Path(d.RootPath), data, 0644)
}

// ThumbnailPath returns the on-disk thumbnail path for a given source file
// at the requested bucket width. The path is derived from a hash of filePath
// so it remains stable across runs; the bucket suffix lets multiple sizes
// coexist in the cache.
func ThumbnailPath(filePath string, bucketW int) string {
	hash := sha256.Sum256([]byte(filePath))
	hashStr := hex.EncodeToString(hash[:16])
	return filepath.Join(config.ThumbsDir(), fmt.Sprintf("%s_w%d.jpg", hashStr, bucketW))
}

// GifPath returns the on-disk GIF preview path for a video at the requested
// bucket width and frame count. Stored alongside thumbnails. The frame
// count is part of the path so the lo (5-frame "fast first paint") and hi
// (10-frame "background upgrade") gifs of the same source video coexist
// without overwriting each other.
func GifPath(filePath string, bucketW, frames int) string {
	hash := sha256.Sum256([]byte(filePath))
	hashStr := hex.EncodeToString(hash[:16])
	return filepath.Join(config.ThumbsDir(), fmt.Sprintf("%s_w%d_f%d.gif", hashStr, bucketW, frames))
}

// fileMeta describes one cache entry — used by EnforceLimits to age out
// the oldest files when the cap is breached.
type fileMeta struct {
	path  string
	size  int64
	mtime int64
}

// EnforceLimits trims the on-disk cache so total .jpg bytes ≤ thumbCapGB
// and total .gif bytes ≤ gifCapGB. Oldest files (by mtime) are deleted
// first. A cap of 0 disables enforcement for that kind. Safe to call
// frequently — it only walks the cache dir once per call and bails
// early when nothing needs trimming.
func EnforceLimits(thumbCapGB, gifCapGB int) {
	dir := config.ThumbsDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var thumbs, gifs []fileMeta
	var thumbBytes, gifBytes int64
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		info, err := e.Info()
		if err != nil {
			continue
		}
		fm := fileMeta{
			path:  filepath.Join(dir, name),
			size:  info.Size(),
			mtime: info.ModTime().UnixNano(),
		}
		switch {
		case strings.HasSuffix(name, ".jpg"):
			thumbs = append(thumbs, fm)
			thumbBytes += fm.size
		case strings.HasSuffix(name, ".gif"):
			gifs = append(gifs, fm)
			gifBytes += fm.size
		}
	}
	evict(thumbs, thumbBytes, int64(thumbCapGB)*1024*1024*1024)
	evict(gifs, gifBytes, int64(gifCapGB)*1024*1024*1024)
}

func evict(files []fileMeta, total, cap int64) {
	if cap <= 0 || total <= cap {
		return
	}
	// Sort oldest first.
	for i := 1; i < len(files); i++ {
		for j := i; j > 0 && files[j-1].mtime > files[j].mtime; j-- {
			files[j-1], files[j] = files[j], files[j-1]
		}
	}
	for _, f := range files {
		if total <= cap {
			break
		}
		if err := os.Remove(f.path); err == nil {
			total -= f.size
		}
	}
}

// FindThumbSource looks for an already-generated thumbnail of filePath
// that is at least wantW pixels wide, preferring the smallest such
// bucket. Callers use it to produce a missing bucket by rescaling an
// existing JPEG instead of seeking and decoding the source video again
// — hundreds of milliseconds against a few tens.
//
// Returns the on-disk path and its bucket width.
func FindThumbSource(filePath string, wantW int) (string, int, bool) {
	best, bestW := "", 0
	for _, b := range config.ThumbBuckets {
		if b < wantW {
			continue
		}
		p := ThumbnailPath(filePath, b)
		if _, err := os.Stat(p); err != nil {
			continue
		}
		if bestW == 0 || b < bestW {
			best, bestW = p, b
		}
	}
	return best, bestW, bestW != 0
}
