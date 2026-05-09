package thumb

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"randomvideo/internal/cache"
	"randomvideo/internal/config"
	"randomvideo/internal/logger"
)

// Generate produces a 120-pixel-wide JPEG thumbnail for the given media file
// using ffmpeg/ffprobe. For videos, a frame at ~10% of the duration is grabbed;
// for images, the file is rescaled. Returns the on-disk thumbnail path.
//
// If a thumbnail already exists for filePath, it is returned unchanged.
func Generate(filePath string, cfg config.AppConfig) (string, error) {
	thumbPath := cache.ThumbnailPath(filePath)
	if _, err := os.Stat(thumbPath); err == nil {
		return thumbPath, nil
	}
	if err := generateAt(filePath, thumbPath, "120", cfg); err != nil {
		return "", err
	}
	return thumbPath, nil
}

// GenerateHD produces a high-resolution JPEG for HD preview. Lazily generated
// the first time HD preview is requested for the file. Returns the on-disk
// path, derived from filePath via a stable hash.
func GenerateHD(filePath string, cfg config.AppConfig) (string, error) {
	hdPath := HDPath(filePath)
	if _, err := os.Stat(hdPath); err == nil {
		return hdPath, nil
	}
	if err := generateAt(filePath, hdPath, "1280", cfg); err != nil {
		return "", err
	}
	return hdPath, nil
}

// HDPath returns the on-disk path of the HD preview JPEG for filePath.
func HDPath(filePath string) string {
	hash := sha256.Sum256([]byte("hd:" + filePath))
	return filepath.Join(config.ThumbsDir(), fmt.Sprintf("%s_hd.jpg", hex.EncodeToString(hash[:16])))
}

// generateAt extracts a single still from filePath into outPath at the given
// scale width. videoExts/imageExts come from cfg.
func generateAt(filePath, outPath, scaleWidth string, cfg config.AppConfig) error {
	ext := strings.ToLower(filepath.Ext(filePath))
	videoExts := cfg.VideoExtensionSet()
	imageExts := cfg.ImageExtensionSet()

	var cmd *exec.Cmd
	switch {
	case videoExts[ext]:
		probe := exec.Command("ffprobe", "-v", "quiet", "-print_format", "json", "-show_format", filePath)
		out, err := probe.Output()
		if err != nil {
			return fmt.Errorf("ffprobe failed: %w", err)
		}
		var result struct {
			Format struct {
				Duration string `json:"duration"`
			} `json:"format"`
		}
		if err := json.Unmarshal(out, &result); err != nil {
			return fmt.Errorf("ffprobe parse failed: %w", err)
		}
		duration, err := strconv.ParseFloat(result.Format.Duration, 64)
		if err != nil {
			return fmt.Errorf("duration parse failed: %w", err)
		}
		ss := fmt.Sprintf("%.2f", duration*0.1)
		cmd = exec.Command("ffmpeg", "-y", "-ss", ss, "-i", filePath,
			"-vframes", "1", "-vf", fmt.Sprintf("scale=%s:-1", scaleWidth), outPath)
	case imageExts[ext]:
		cmd = exec.Command("ffmpeg", "-y", "-i", filePath,
			"-vf", fmt.Sprintf("scale=%s:-1", scaleWidth), outPath)
	default:
		return fmt.Errorf("unsupported format: %s", ext)
	}

	if err := cmd.Run(); err != nil {
		return err
	}
	logger.Logf("preview generated: %s -> %s (w=%s)", filePath, outPath, scaleWidth)
	return nil
}
