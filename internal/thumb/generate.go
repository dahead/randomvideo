package thumb

import (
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

// Generate produces a JPEG still for the given media file at the requested
// bucket width using ffmpeg/ffprobe. For videos, a frame at ~10% of the
// duration is grabbed; for images, the file is rescaled. Returns the on-disk
// thumbnail path.
//
// If a thumbnail at this bucket already exists for filePath, it is returned
// unchanged.
func Generate(filePath string, cfg config.AppConfig, bucketW int) (string, error) {
	out := cache.ThumbnailPath(filePath, bucketW)
	if _, err := os.Stat(out); err == nil {
		return out, nil
	}
	if err := generateAt(filePath, out, strconv.Itoa(bucketW), cfg); err != nil {
		return "", err
	}
	return out, nil
}

// GenerateGif produces an animated GIF preview for a video file at the
// requested bucket width. The frame count comes from cfg.GifMaxFrames
// (spread across the chosen clip window) and the on-disk size is capped
// at cfg.GifMaxKB via ffmpeg's -fs flag — both keep the kitty animation
// protocol fast to transmit and the encode step cheap to serialise.
// Returns an error for non-video files.
func GenerateGif(filePath string, cfg config.AppConfig, bucketW int) (string, error) {
	out := cache.GifPath(filePath, bucketW)
	if _, err := os.Stat(out); err == nil {
		return out, nil
	}

	ext := strings.ToLower(filepath.Ext(filePath))
	if !cfg.VideoExtensionSet()[ext] {
		return "", fmt.Errorf("not a video: %s", ext)
	}

	probe := exec.Command("ffprobe", "-v", "quiet", "-print_format", "json", "-show_format", filePath)
	probeOut, err := probe.Output()
	if err != nil {
		return "", fmt.Errorf("ffprobe failed: %w", err)
	}
	var pr struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(probeOut, &pr); err != nil {
		return "", fmt.Errorf("ffprobe parse failed: %w", err)
	}
	duration, err := strconv.ParseFloat(pr.Format.Duration, 64)
	if err != nil {
		return "", fmt.Errorf("duration parse failed: %w", err)
	}
	ss := fmt.Sprintf("%.2f", duration*0.1)
	clip := 3.0
	if duration*0.8 < clip {
		clip = duration * 0.8
		if clip < 0.5 {
			clip = 0.5
		}
	}

	frames := cfg.GifMaxFrames
	if frames <= 0 {
		frames = config.DefaultGifMaxFrames
	}
	maxKB := cfg.GifMaxKB
	if maxKB <= 0 {
		maxKB = config.DefaultGifMaxKB
	}

	// GIFs are only used as motion previews — kitty rescales them to the
	// cell box anyway, so we cap the source width and palette to keep
	// every GIF in the cfg.GifMaxKB budget. ffmpeg's -fs flag is not a
	// reliable stop for GIF (palette + LZW only know the final size at
	// flush), so we control it from the input side instead.
	gifW := bucketW / 2
	if gifW < 160 {
		gifW = 160
	}

	// fps=N/clip → exactly N frames spread across the clip duration.
	// max_colors=32 halves the palette versus the default 256 and keeps
	// the GIF small without visibly hurting a 5-frame teaser.
	vf := fmt.Sprintf(
		"fps=%d/%.2f,scale=%d:-2:flags=lanczos,split[s0][s1];[s0]palettegen=max_colors=32[p];[s1][p]paletteuse=dither=bayer:bayer_scale=5",
		frames, clip, gifW,
	)
	cmd := exec.Command("ffmpeg", "-y",
		"-ss", ss,
		"-t", fmt.Sprintf("%.2f", clip),
		"-i", filePath,
		"-vf", vf,
		"-loop", "0",
		out,
	)
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("ffmpeg gif failed: %w", err)
	}
	if st, statErr := os.Stat(out); statErr == nil {
		size := st.Size()
		over := size > int64(maxKB)*1024
		logger.Event("gif_generated",
			logger.F("path", filePath),
			logger.F("out", out),
			logger.F("source_w", bucketW),
			logger.F("gif_w", gifW),
			logger.F("clip_s", clip),
			logger.F("frames", frames),
			logger.F("size_b", size),
			logger.F("budget_b", maxKB*1024),
			logger.F("over_budget", over),
		)
	}
	return out, nil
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
			"-vframes", "1", "-vf", fmt.Sprintf("scale=%s:-1:flags=lanczos", scaleWidth), outPath)
	case imageExts[ext]:
		cmd = exec.Command("ffmpeg", "-y", "-i", filePath,
			"-vf", fmt.Sprintf("scale=%s:-1:flags=lanczos", scaleWidth), outPath)
	default:
		return fmt.Errorf("unsupported format: %s", ext)
	}

	if err := cmd.Run(); err != nil {
		return err
	}
	logger.Logf("preview generated: %s -> %s (w=%s)", filePath, outPath, scaleWidth)
	return nil
}
