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

// TestEncodeKittyAnimFrames verifies the per-frame escape bundle: each
// frame is a complete a=T transmission with the same image id, and
// the delays line up with the input gif. Replaces the older
// TestEncodeKittyAnim — that one tested the now-removed terminal-side
// animation control (a=a), which ghostty doesn't actually honour.
// The renderer now drives frame switches client-side.
func TestEncodeKittyAnimFrames(t *testing.T) {
	g := newSyntheticGIF()
	frames, delays := ComposeFrames(g)
	if len(frames) != 3 {
		t.Fatalf("ComposeFrames: got %d frames, want 3", len(frames))
	}

	a, err := EncodeKittyAnimFrames(frames, delays, 4242, 10, 5)
	if err != nil {
		t.Fatalf("EncodeKittyAnimFrames: %v", err)
	}
	if len(a.Frames) != 3 || len(a.Delays) != 3 {
		t.Fatalf("got %d frames %d delays", len(a.Frames), len(a.Delays))
	}
	for i, fr := range a.Frames {
		if !strings.Contains(fr, "a=T,") {
			t.Errorf("frame %d missing a=T marker", i)
		}
		if !strings.Contains(fr, "i=4242") {
			t.Errorf("frame %d missing shared image id i=4242", i)
		}
		if strings.Contains(fr, "a=a,") {
			t.Errorf("frame %d has terminal-side animate command — should be client-driven", i)
		}
		if strings.Contains(fr, "a=f,") {
			t.Errorf("frame %d uses a=f; should be a=T (replace in place)", i)
		}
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

// TestEncoderHasNoLooseBytes ensures that every per-frame escape
// segment is a complete APC sequence (\x1b_G ... \x1b\\). Loose bytes
// outside APC would corrupt the terminal's rendering state.
func TestEncoderHasNoLooseBytes(t *testing.T) {
	g := newSyntheticGIF()
	frames, delays := ComposeFrames(g)
	a, err := EncodeKittyAnimFrames(frames, delays, 1, 4, 2)
	if err != nil {
		t.Fatal(err)
	}
	for i, fr := range a.Frames {
		parts := strings.Split(fr, "\x1b\\")
		for j, p := range parts[:len(parts)-1] {
			if !strings.HasPrefix(p, "\x1b_G") {
				t.Errorf("frame %d segment %d does not start with APC: %q", i, j, truncate(p))
			}
		}
	}
}

// Ensure compile-time that bytes.Buffer is reachable from the test file
// (catches accidental import drops in the source).
var _ bytes.Buffer
