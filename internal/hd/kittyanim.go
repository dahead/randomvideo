package hd

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/gif"
	"io"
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

// AnimFrames is a kitty-animation precomputed as a sequence of
// independently-displayable single-frame escapes. Each Frames[i] is a
// complete a=T transmission for one frame, all sharing the same image
// id — re-transmitting a frame with the same id REPLACES the image
// in place at the current cursor, so the renderer can switch frames by
// just emitting the next entry. Delays[i] is how long (ms) to keep
// frame i on screen before advancing to frame i+1.
//
// We render animations client-side because ghostty (and possibly other
// kitty-protocol implementations) does not honour the a=a control
// command — sending a=a,s=3 leaves the first frame static. By driving
// frame changes from the renderer's tick we sidestep the broken
// terminal-side animation engine entirely.
type AnimFrames struct {
	Frames []string
	Delays []int
}

// EncodeKittyAnimFrames builds an AnimFrames bundle: one a=T escape
// per frame, all using the same image id so re-transmission replaces
// the previous frame in place. The renderer chooses which frame to
// emit at each tick based on the per-frame delay.
func EncodeKittyAnimFrames(frames []*image.RGBA, delaysMs []int, id uint32, cellCols, cellRows uint32) (*AnimFrames, error) {
	if len(frames) == 0 {
		return nil, errors.New("no frames")
	}
	out := &AnimFrames{
		Frames: make([]string, len(frames)),
		Delays: make([]int, len(frames)),
	}
	for i, f := range frames {
		var sb strings.Builder
		if err := writeKittyFrame(&sb, f, id, true, cellCols, cellRows, 0); err != nil {
			return nil, err
		}
		out.Frames[i] = sb.String()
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

// compressRGBA flattens img row-by-row into raw RGBA, zlib-compresses
// and base64-encodes it — the payload form shared by every kitty
// transmission (a=T display frames, a=f animation frames, a=t
// transmit-only tiles). Returns the encoded payload plus pixel width
// and height.
func compressRGBA(img *image.RGBA) (encoded string, w, h int, err error) {
	bounds := img.Bounds()
	w, h = bounds.Dx(), bounds.Dy()

	raw := make([]byte, 0, w*h*4)
	for y := 0; y < h; y++ {
		off := (y - bounds.Min.Y) * img.Stride
		for x := 0; x < w; x++ {
			i := off + (x-bounds.Min.X)*4
			raw = append(raw, img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3])
		}
	}

	var compBuf bytes.Buffer
	zw := zlib.NewWriter(&compBuf)
	if _, err = zw.Write(raw); err != nil {
		return "", 0, 0, err
	}
	if err = zw.Close(); err != nil {
		return "", 0, 0, err
	}
	return base64.StdEncoding.EncodeToString(compBuf.Bytes()), w, h, nil
}

// writeKittyFrame serialises one RGBA frame. base=true sends the first
// frame with a=T (display + display geometry); base=false sends an
// additional animation frame with a=f and the inter-frame delay.
//
// Pixel data is RGBA, zlib-compressed (o=z), then base64-encoded and
// chunked into 4096-byte windows. Continuation chunks omit the keys.
func writeKittyFrame(out io.Writer, img *image.RGBA, id uint32, base bool, cellCols, cellRows uint32, delayMs int) error {
	encoded, w, h, err := compressRGBA(img)
	if err != nil {
		return err
	}

	const chunkSize = 4096
	for i := 0; i < len(encoded); i += chunkSize {
		end := i + chunkSize
		if end > len(encoded) {
			end = len(encoded)
		}
		more := end < len(encoded)
		m := 0
		if more {
			m = 1
		}
		if i == 0 {
			if base {
				fmt.Fprintf(out, "\x1b_Ga=T,f=32,s=%d,v=%d,c=%d,r=%d,o=z,i=%d,m=%d;%s\x1b\\",
					w, h, cellCols, cellRows, id, m, encoded[i:end])
			} else {
				fmt.Fprintf(out, "\x1b_Ga=f,f=32,s=%d,v=%d,z=%d,o=z,i=%d,m=%d;%s\x1b\\",
					w, h, delayMs, id, m, encoded[i:end])
			}
		} else {
			fmt.Fprintf(out, "\x1b_Gm=%d;%s\x1b\\", m, encoded[i:end])
		}
	}
	return nil
}
