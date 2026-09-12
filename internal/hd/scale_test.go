package hd

import (
	"image"
	"image/color"
	"testing"
)

func TestFitBoxPreservesAspectAndNeverUpscales(t *testing.T) {
	cases := []struct {
		w, h, boxW, boxH, wantW, wantH int
	}{
		{640, 960, 456, 160, 106, 160},   // height-limited portrait
		{1920, 1080, 456, 160, 284, 160}, // height-limited landscape
		{1920, 1080, 300, 600, 300, 168}, // width-limited
		{100, 80, 456, 160, 100, 80},     // smaller than box: untouched
	}
	for _, c := range cases {
		gotW, gotH := FitBox(c.w, c.h, c.boxW, c.boxH)
		if gotW != c.wantW || gotH != c.wantH {
			t.Errorf("FitBox(%d,%d,%d,%d) = %dx%d, want %dx%d",
				c.w, c.h, c.boxW, c.boxH, gotW, gotH, c.wantW, c.wantH)
		}
		if gotW > c.boxW || gotH > c.boxH {
			t.Errorf("FitBox(%d,%d,%d,%d) = %dx%d exceeds the box",
				c.w, c.h, c.boxW, c.boxH, gotW, gotH)
		}
	}
}

// A flat-coloured source must survive area averaging exactly: any
// rounding drift in the accumulator would show up as a colour shift.
func TestScaleToBoxKeepsFlatColour(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 64, 32))
	want := color.RGBA{0x20, 0x80, 0xc0, 0xff}
	for y := 0; y < 32; y++ {
		for x := 0; x < 64; x++ {
			src.SetRGBA(x, y, want)
		}
	}
	dst := ScaleToBox(src, 16, 16)
	if dst.Bounds().Dx() != 16 || dst.Bounds().Dy() != 8 {
		t.Fatalf("scaled to %v, want 16x8", dst.Bounds())
	}
	for y := 0; y < 8; y++ {
		for x := 0; x < 16; x++ {
			got := dst.RGBAAt(x, y)
			if got != want {
				t.Fatalf("pixel (%d,%d) = %v, want %v", x, y, got, want)
			}
		}
	}
}

// Halving a two-tone image must average the two tones, not pick one:
// that is the difference between area averaging and nearest neighbour,
// and it is what keeps downscaled video stills free of aliasing.
func TestScaleToBoxAveragesNeighbours(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 4, 2))
	for y := 0; y < 2; y++ {
		src.SetRGBA(0, y, color.RGBA{0, 0, 0, 0xff})
		src.SetRGBA(1, y, color.RGBA{100, 100, 100, 0xff})
		src.SetRGBA(2, y, color.RGBA{0, 0, 0, 0xff})
		src.SetRGBA(3, y, color.RGBA{100, 100, 100, 0xff})
	}
	dst := ScaleToBox(src, 2, 1)
	if dst.Bounds().Dx() != 2 || dst.Bounds().Dy() != 1 {
		t.Fatalf("scaled to %v, want 2x1", dst.Bounds())
	}
	for x := 0; x < 2; x++ {
		if got := dst.RGBAAt(x, 0); got.R != 50 {
			t.Errorf("pixel (%d,0).R = %d, want 50 (average of 0 and 100)", x, got.R)
		}
	}
}

func TestEncodeTileScalesDownAndKeepsID(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 640, 960))
	tile, err := EncodeTile(src, 7, 200, 100)
	if err != nil {
		t.Fatal(err)
	}
	if tile.PxW != 66 || tile.PxH != 100 {
		t.Errorf("tile pixel size = %dx%d, want 66x100", tile.PxW, tile.PxH)
	}
	if !containsAll(tile.Transmit, "a=t,", "f=24,", "i=7,", "o=z") {
		t.Errorf("transmit header missing expected keys: %q", head(tile.Transmit, 80))
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !contains(s, sub) {
			return false
		}
	}
	return true
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func head(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
