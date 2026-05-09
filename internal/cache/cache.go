package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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
// bucket width. Stored alongside thumbnails in the same cache directory.
func GifPath(filePath string, bucketW int) string {
	hash := sha256.Sum256([]byte(filePath))
	hashStr := hex.EncodeToString(hash[:16])
	return filepath.Join(config.ThumbsDir(), fmt.Sprintf("%s_w%d.gif", hashStr, bucketW))
}
