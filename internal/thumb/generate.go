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
// requested bucket width and explicit frame count. The N frames are
// distributed evenly across (5%, 95%) of the total video duration so a
// 30-min video shows representative stills from beginning, middle, and
// end — not just the first 3 s.
//
// Implementation is multi-pass: each frame is extracted by an
// individual ffmpeg call with input-side seek (`-ss` before `-i`) so
// each one keyframe-snaps and decodes ~one frame. A final ffmpeg call
// stitches the PNGs into a GIF via the concat demuxer + palettegen.
// Total runtime scales with N + duration's keyframe spacing, NOT with
// duration itself, so a 2-h video isn't materially slower than a 5-min
// one. (A single-pass approach with `fps=N/duration` is ~600× slower
// because it forces ffmpeg to decode the whole video.)
func GenerateGif(filePath string, cfg config.AppConfig, bucketW, frames int) (string, error) {
	out := cache.GifPath(filePath, bucketW, frames)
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

	if frames <= 0 {
		frames = config.DefaultGifMaxFrames
	}

	// Sample window: skip the first/last 5% of the runtime to dodge
	// intros, fade-outs and trailing black. For very short clips the
	// margins collapse to 0 so we still cover the whole duration.
	margin := 0.05
	startT := duration * margin
	endT := duration * (1 - margin)
	if endT-startT < 0.5 {
		startT = 0
		endT = duration
	}

	timestamps := make([]float64, frames)
	if frames == 1 {
		timestamps[0] = (startT + endT) / 2
	} else {
		span := endT - startT
		step := span / float64(frames-1)
		for i := 0; i < frames; i++ {
			timestamps[i] = startT + step*float64(i)
		}
	}

	tmpDir, err := os.MkdirTemp("", "rvgif-")
	if err != nil {
		return "", fmt.Errorf("tmpdir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	// Phase 1: extract one PNG per timestamp via fast input-side seek.
	// `-ss` before `-i` makes ffmpeg seek to the nearest keyframe and
	// only decode forward to the requested frame — orders of magnitude
	// faster than a full-video decode, at the cost of ±1 keyframe
	// (typically <2 s) timestamp drift, which is fine for a preview.
	for i, t := range timestamps {
		framePath := filepath.Join(tmpDir, fmt.Sprintf("frame_%03d.png", i))
		cmd := exec.Command("ffmpeg", "-y",
			"-ss", fmt.Sprintf("%.3f", t),
			"-i", filePath,
			"-vframes", "1",
			"-vf", fmt.Sprintf("scale=%d:-2:flags=lanczos", bucketW),
			framePath,
		)
		if err := cmd.Run(); err != nil {
			return "", fmt.Errorf("ffmpeg gif frame %d (t=%.2f): %w", i, t, err)
		}
	}

	// Phase 2: stitch the PNGs into the gif via the concat demuxer.
	// Each frame holds for `frameHold` seconds — fixed at 1 s per
	// frame so the loop length scales with frame count (5 frames =
	// 5 s, 10 frames = 10 s). Matches the pacing of hover-preview
	// gifs on YouTube / Pornhub / Tumblr — slow enough that each
	// frame registers as its own moment, fast enough to clearly be
	// "moving" rather than a slideshow.
	const frameHold = 1.0
	listPath := filepath.Join(tmpDir, "list.txt")
	var listBuf strings.Builder
	for i := 0; i < frames; i++ {
		fmt.Fprintf(&listBuf, "file 'frame_%03d.png'\n", i)
		fmt.Fprintf(&listBuf, "duration %.3f\n", frameHold)
	}
	// Don't duplicate the last entry as a "marker" — that ffmpeg
	// idiom adds an extra zero-duration frame to the GIF output,
	// which the client-side animator then cycles through (visible
	// as a tiny stutter at the loop wrap). The closing duration
	// directive after the last file is enough to pin the final
	// frame's hold time.
	if err := os.WriteFile(listPath, []byte(listBuf.String()), 0644); err != nil {
		return "", fmt.Errorf("write concat list: %w", err)
	}

	concat := exec.Command("ffmpeg", "-y",
		"-f", "concat",
		"-safe", "0",
		"-i", listPath,
		"-vf", "split[s0][s1];[s0]palettegen[p];[s1][p]paletteuse=dither=bayer:bayer_scale=5",
		"-loop", "0",
		out,
	)
	if err := concat.Run(); err != nil {
		return "", fmt.Errorf("ffmpeg gif concat: %w", err)
	}
	if st, statErr := os.Stat(out); statErr == nil {
		logger.Event("gif_generated",
			logger.F("path", filePath),
			logger.F("out", out),
			logger.F("bucket_w", bucketW),
			logger.F("duration_s", duration),
			logger.F("span_s", endT-startT),
			logger.F("frames", frames),
			logger.F("frame_hold_s", frameHold),
			logger.F("size_b", st.Size()),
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
