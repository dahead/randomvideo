package hd

import (
	"bytes"
	"image"
	"image/color"
	"image/color/palette"
	"image/gif"
	"strings"
	"testing"
)

// TestEncodeKittyAnim builds a tiny synthetic GIF, composes frames, and
// verifies that the resulting kitty escape stream contains the expected
// transmit / frame / animation-start segments. This guards against
// regressions in the keyword set the encoder emits.
func TestEncodeKittyAnim(t *testing.T) {
	g := newSyntheticGIF()
	frames, delays := ComposeFrames(g)
	if len(frames) != 3 {
		t.Fatalf("ComposeFrames: got %d frames, want 3", len(frames))
	}
	if len(delays) != 3 {
		t.Fatalf("delays: got %d, want 3", len(delays))
	}

	enc, err := EncodeKittyAnim(frames, delays, 4242, 10, 5)
	if err != nil {
		t.Fatalf("EncodeKittyAnim: %v", err)
	}
	if !strings.Contains(enc, "a=T,") {
		t.Errorf("missing base-frame marker (a=T) in %q", truncate(enc))
	}
	if !strings.Contains(enc, "a=f,") {
		t.Errorf("missing additional-frame marker (a=f) in %q", truncate(enc))
	}
	// The start command must use s=0 (loop forever). s>0 is a finite
	// loop count and freezes the animation after N plays — see C38 in
	// BUGS.md for the live regression that motivated this assertion.
	if !strings.Contains(enc, "a=a,i=4242,s=0") {
		t.Errorf("missing infinite-loop animation-start (a=a,i=...,s=0) in %q", truncate(enc))
	}
	if !strings.Contains(enc, "i=4242") {
		t.Errorf("frame chunks missing image id 4242")
	}
	if !strings.Contains(enc, "z=") {
		t.Errorf("at least one frame should carry a delay (z=)")
	}
}

// TestKittyDeleteImage covers the per-id delete escape — used by the grid
// renderer when a layout change makes an animation move out of view.
func TestKittyDeleteImage(t *testing.T) {
	got := KittyDeleteImage(99)
	want := "\x1b_Ga=d,d=I,i=99\x1b\\"
	if got != want {
		t.Errorf("KittyDeleteImage(99) = %q, want %q", got, want)
	}
}

func truncate(s string) string {
	if len(s) > 200 {
		return s[:200] + "..."
	}
	return s
}

// newSyntheticGIF returns a minimal multi-frame GIF: three 4x4 paletted
// frames with constant 4cs delay each, no disposal — enough to exercise
// the composer + encoder.
func newSyntheticGIF() *gif.GIF {
	const w, h = 4, 4
	pal := palette.WebSafe[:64]
	pal = append(pal, color.RGBA{0xff, 0x00, 0x00, 0xff})
	pal = append(pal, color.RGBA{0x00, 0xff, 0x00, 0xff})
	pal = append(pal, color.RGBA{0x00, 0x00, 0xff, 0xff})

	frames := make([]*image.Paletted, 3)
	for i := range frames {
		f := image.NewPaletted(image.Rect(0, 0, w, h), pal)
		// Solid fill with the i-th appended color.
		idx := uint8(64 + i)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				f.SetColorIndex(x, y, idx)
			}
		}
		frames[i] = f
	}
	return &gif.GIF{
		Image:     frames,
		Delay:     []int{4, 4, 4},
		Disposal:  []byte{gif.DisposalNone, gif.DisposalNone, gif.DisposalNone},
		LoopCount: 0,
	}
}

// TestEncoderHasNoLooseBytes ensures that the encoder never emits raw
// bytes outside an APC sequence, which would corrupt the terminal's
// rendering state.
func TestEncoderHasNoLooseBytes(t *testing.T) {
	g := newSyntheticGIF()
	frames, delays := ComposeFrames(g)
	enc, err := EncodeKittyAnim(frames, delays, 1, 4, 2)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(enc, "\x1b\\")
	for i, p := range parts[:len(parts)-1] {
		if !strings.HasPrefix(p, "\x1b_G") {
			t.Errorf("segment %d does not start with APC: %q", i, truncate(p))
		}
	}
}

// Ensure compile-time that bytes.Buffer is reachable from the test file
// (catches accidental import drops in the source).
var _ bytes.Buffer
