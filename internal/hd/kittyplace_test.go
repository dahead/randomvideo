package hd

import (
	"image"
	"image/color"
	"strings"
	"testing"
)

func testImage(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 128, A: 255})
		}
	}
	return img
}

func TestEncodeTileTransmitOnly(t *testing.T) {
	tile, err := EncodeTile(testImage(8, 4), 42, 64, 64)
	if err != nil {
		t.Fatalf("EncodeTile: %v", err)
	}
	esc := tile.Transmit
	if !strings.HasPrefix(esc, "\x1b_Ga=t,f=24,s=8,v=4,o=z,i=42,q=2,") {
		t.Fatalf("unexpected header: %q", esc[:40])
	}
	if !strings.HasSuffix(esc, "\x1b\\") {
		t.Fatalf("escape not terminated: %q", esc[len(esc)-4:])
	}
	if strings.Contains(esc, "a=T") || strings.Contains(esc, "a=p") {
		t.Fatalf("transmit-only escape must not display or place")
	}
}

func TestEncodeTileChunking(t *testing.T) {
	// Large enough that the base64 payload exceeds one 4096-byte chunk.
	tile, err := EncodeTile(testImage(256, 256), 7, 4096, 4096)
	if err != nil {
		t.Fatalf("EncodeTile: %v", err)
	}
	esc := tile.Transmit
	if !strings.Contains(esc, "m=1;") {
		t.Fatalf("expected continuation chunks (m=1) in large payload")
	}
	if !strings.Contains(esc, "\x1b_Gm=0;") {
		t.Fatalf("expected final continuation chunk (m=0)")
	}
}

func TestKittyPlace(t *testing.T) {
	got := KittyPlace(42, 10, 5)
	want := "\x1b_Ga=p,i=42,c=10,r=5,q=2\x1b\\"
	if got != want {
		t.Fatalf("KittyPlace = %q, want %q", got, want)
	}
}

func TestKittyDeleteEscapes(t *testing.T) {
	// d=a drops placements only, d=A frees the image data as well. The
	// renderer must not depend on data surviving a d=a — ghostty frees
	// unplaced images — so both are just "the screen is now empty".
	if got := KittyDeletePlacements(); got != "\x1b_Ga=d,d=a\x1b\\" {
		t.Fatalf("KittyDeletePlacements = %q", got)
	}
	if got := KittyDeleteAll(); got != "\x1b_Ga=d,d=A\x1b\\" {
		t.Fatalf("KittyDeleteAll = %q", got)
	}
}
