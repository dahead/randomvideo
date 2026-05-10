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

// EncodeKittyAnim emits a kitty graphics escape stream that transmits an
// animated image (id) and starts looping it in place. The first frame is
// sent with a=T (transmit + display) sized to (cellCols, cellRows); each
// further frame is sent with a=f including its delay; finally a=a,s=3
// starts the animation with infinite loops.
//
// The image is positioned at the current cursor; callers must move the
// cursor before writing the result.
func EncodeKittyAnim(frames []*image.RGBA, delaysMs []int, id uint32, cellCols, cellRows uint32) (string, error) {
	if len(frames) == 0 {
		return "", errors.New("no frames")
	}
	var sb strings.Builder

	if err := writeKittyFrame(&sb, frames[0], id, true, cellCols, cellRows, delaysMs[0]); err != nil {
		return "", err
	}
	for i := 1; i < len(frames); i++ {
		if err := writeKittyFrame(&sb, frames[i], id, false, cellCols, cellRows, delaysMs[i]); err != nil {
			return "", err
		}
	}
	// Start the animation. Per the real kitty graphics protocol the
	// "s" parameter on a=a is a STATE, not a loop count:
	//   s=1 stopped
	//   s=2 play one cycle
	//   s=3 play forever (loop)
	// "c=0" makes the infinite-loop intent explicit — kitty defaults
	// c to 0 when s=3 anyway, but ghostty's interpretation has been
	// finicky enough that being explicit matters. The bogus "v=0" we
	// used to send earlier is dropped — v is not a documented key for
	// a=a and was likely what made some terminals silently ignore
	// the whole command.
	fmt.Fprintf(&sb, "\x1b_Ga=a,i=%d,c=0,s=3\x1b\\", id)
	return sb.String(), nil
}

// KittyDeleteImage removes a single transmitted image (and its animation)
// from the screen by id. Used when an animation moves out of the viewport
// or the layout changes.
func KittyDeleteImage(id uint32) string {
	return fmt.Sprintf("\x1b_Ga=d,d=I,i=%d\x1b\\", id)
}

// writeKittyFrame serialises one RGBA frame. base=true sends the first
// frame with a=T (display + display geometry); base=false sends an
// additional animation frame with a=f and the inter-frame delay.
//
// Pixel data is RGBA, zlib-compressed (o=z), then base64-encoded and
// chunked into 4096-byte windows. Continuation chunks omit the keys.
func writeKittyFrame(out io.Writer, img *image.RGBA, id uint32, base bool, cellCols, cellRows uint32, delayMs int) error {
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()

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
	if _, err := zw.Write(raw); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	encoded := base64.StdEncoding.EncodeToString(compBuf.Bytes())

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
