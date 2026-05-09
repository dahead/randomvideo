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

// Data is the per-root scan cache: which files were found and which thumbnail
// path was generated for each. Persisted as JSON keyed by a hash of the root.
type Data struct {
	RootPath   string               `json:"root_path"`
	Files      []string             `json:"files"`
	Thumbnails map[string]string    `json:"thumbnails"`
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

// ThumbnailPath returns the on-disk thumbnail path for a given source file.
// The path is derived from a hash of filePath so it remains stable across runs.
func ThumbnailPath(filePath string) string {
	hash := sha256.Sum256([]byte(filePath))
	hashStr := hex.EncodeToString(hash[:16])
	return filepath.Join(config.ThumbsDir(), fmt.Sprintf("%s.jpg", hashStr))
}
