package hd

import (
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/gif"
	"os"
	"strings"
)

// LoadGIF decodes the GIF at path. The returned *gif.GIF holds paletted
// frames + per-frame delays (in 1/100 s) + disposal codes.
func LoadGIF(path string) (*gif.GIF, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	g, err := gif.DecodeAll(f)
	if err != nil {
		return nil, fmt.Errorf("decode gif %s: %w", path, err)
	}
	return g, nil
}

// ComposeFrames flattens the disposal-aware frame stream of a GIF into full
// RGBA frames against a shared canvas, returning the per-frame delays in
// milliseconds. This is the form the kitty animation protocol expects.
func ComposeFrames(g *gif.GIF) ([]*image.RGBA, []int) {
	if len(g.Image) == 0 {
		return nil, nil
	}

	rect := g.Image[0].Bounds()
	for _, f := range g.Image {
		rect = rect.Union(f.Bounds())
	}
	canvas := image.NewRGBA(rect)

	var frames []*image.RGBA
	var delaysMs []int
	var prevSnapshot *image.RGBA

	for i, f := range g.Image {
		var disposal byte
		if i < len(g.Disposal) {
			disposal = g.Disposal[i]
		}
		switch disposal {
		case gif.DisposalPrevious:
			if prevSnapshot != nil {
				draw.Draw(canvas, rect, prevSnapshot, rect.Min, draw.Src)
			}
		case gif.DisposalBackground:
			draw.Draw(canvas, f.Bounds(), image.Transparent, image.Point{}, draw.Src)
		}

		// Snapshot for DisposalPrevious targeting the *next* frame.
		snap := image.NewRGBA(rect)
		draw.Draw(snap, rect, canvas, rect.Min, draw.Src)
		prevSnapshot = snap

		draw.Draw(canvas, f.Bounds(), f, f.Bounds().Min, draw.Over)

		out := image.NewRGBA(rect)
		draw.Draw(out, rect, canvas, rect.Min, draw.Src)
		frames = append(frames, out)

		delay := 100 // 1s default if missing
		if i < len(g.Delay) {
			delay = g.Delay[i] * 10
		}
		if delay <= 0 {
			delay = 40
		}
		delaysMs = append(delaysMs, delay)
	}
	return frames, delaysMs
}

// AnimFrames is a GIF preview precomputed as a sequence of kitty
// transmissions. Each Frames[i] is a complete a=t payload for one
// frame, all sharing the same image id — re-transmitting under that id
// replaces the stored pixels, so the renderer switches frames by
// emitting the next entry followed by a placement. Delays[i] is how
// long (ms) frame i stays on screen. PxW/PxH is the pixel size every
// frame was scaled to, which the renderer turns into a placement cell
// extent.
//
// Animation is driven client-side because ghostty does not honour the
// kitty a=a control command — sending a=a,s=3 leaves the first frame
// static. Driving frame changes from the render tick sidesteps the
// terminal's animation engine entirely, and costs nothing extra now
// that frames are pre-scaled to the cell box.
type AnimFrames struct {
	Frames []string
	Delays []int
	PxW    int
	PxH    int
}

// EncodeAnimTiles builds an AnimFrames bundle from composed GIF frames:
// every frame pre-scaled into the given pixel box and serialised as a
// transmit-only (a=t) escape under the same image id.
func EncodeAnimTiles(frames []*image.RGBA, delaysMs []int, id uint32, boxPxW, boxPxH int) (*AnimFrames, error) {
	if len(frames) == 0 {
		return nil, errors.New("no frames")
	}
	out := &AnimFrames{
		Frames: make([]string, len(frames)),
		Delays: make([]int, len(frames)),
	}
	for i, f := range frames {
		scaled := ScaleToBox(f, boxPxW, boxPxH)
		var sb strings.Builder
		w, h, err := writeTransmitRGB(&sb, scaled, id)
		if err != nil {
			return nil, err
		}
		out.Frames[i] = sb.String()
		out.PxW, out.PxH = w, h
		if i < len(delaysMs) {
			out.Delays[i] = delaysMs[i]
		} else {
			out.Delays[i] = 100
		}
	}
	return out, nil
}

// KittyDeleteImage removes a single transmitted image (and its animation)
// from the screen by id. Used when an animation moves out of the viewport
// or the layout changes.
func KittyDeleteImage(id uint32) string {
	return fmt.Sprintf("\x1b_Ga=d,d=I,i=%d\x1b\\", id)
}
