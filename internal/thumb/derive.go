package thumb

import (
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"

	"randomvideo/internal/cache"
	"randomvideo/internal/hd"
	"randomvideo/internal/logger"
)

// jpegQuality is the encode quality for derived thumbnails — visually
// indistinguishable from ffmpeg's output at thumbnail sizes.
const jpegQuality = 88

// deriveFromLargerBucket writes the thumbnail for bucketW by rescaling
// an existing, larger thumbnail of the same source file.
//
// This is the difference between a zoom change costing one ffmpeg run
// per file (seek + decode a video frame: hundreds of milliseconds) and a
// JPEG decode plus an area-average downscale (tens). It only reads a
// bucket at least as wide as the target, so the result is the same kind
// of image ffmpeg would have produced: a downscale of the same frame.
//
// Returns false when no suitable source exists, in which case the caller
// falls back to ffmpeg.
func deriveFromLargerBucket(filePath, outPath string, bucketW int) bool {
	srcPath, srcW, ok := cache.FindThumbSource(filePath, bucketW)
	if !ok || srcW == bucketW {
		return false
	}
	img, err := hd.LoadImage(srcPath)
	if err != nil {
		return false
	}
	// Height is unconstrained: a bucket is a width, and ScaleToBox
	// preserves the aspect ratio.
	scaled := hd.ScaleToBox(img, bucketW, 1<<20)
	if err := writeJPEGAtomic(outPath, scaled); err != nil {
		logger.Error("derive thumbnail", err,
			logger.F("path", filePath),
			logger.F("from", srcPath),
			logger.F("bucket", bucketW),
		)
		return false
	}
	logger.Event("thumb_derived",
		logger.F("path", filePath),
		logger.F("from_bucket", srcW),
		logger.F("to_bucket", bucketW),
	)
	return true
}

// writeJPEGAtomic encodes img to a temporary file in the same directory
// and renames it into place. The encode stage stats these files and
// decodes whatever it finds, so a half-written thumbnail must never
// appear under its final name.
func writeJPEGAtomic(path string, img image.Image) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".rv-tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // no-op once the rename succeeded
	if err := jpeg.Encode(f, img, &jpeg.Options{Quality: jpegQuality}); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// probeDuration returns the duration of filePath in seconds, cached per
// (path, size, mtime).
//
// Every thumbnail bucket and every gif stage used to spawn its own
// ffprobe for the same file, so a cold directory paid four probes per
// video before producing any pixels. Size and mtime are in the key, so a
// replaced file is re-probed.
func probeDuration(filePath string) (float64, error) {
	key := filePath
	if st, err := os.Stat(filePath); err == nil {
		key = fmt.Sprintf("%s|%d|%d", filePath, st.Size(), st.ModTime().UnixNano())
	}
	if v, ok := durationCache.Load(key); ok {
		return v.(float64), nil
	}
	out, err := exec.Command("ffprobe", "-v", "quiet", "-print_format", "json",
		"-show_format", filePath).Output()
	if err != nil {
		return 0, fmt.Errorf("ffprobe failed: %w", err)
	}
	var result struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out, &result); err != nil {
		return 0, fmt.Errorf("ffprobe parse failed: %w", err)
	}
	d, err := strconv.ParseFloat(result.Format.Duration, 64)
	if err != nil {
		return 0, fmt.Errorf("duration parse failed: %w", err)
	}
	durationCache.Store(key, d)
	return d, nil
}

var durationCache sync.Map // "path|size|mtime" → float64
