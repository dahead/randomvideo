package hd

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"fmt"
	"image"
	"strings"
)

// This file implements the transmit + place half of the kitty graphics
// protocol, as rv uses it for grid tiles.
//
// Two properties matter for speed, and they drive every decision here:
//
//  1. Payload size is what the TTY has to carry. Pixels are pre-scaled
//     to the cell box the tile will actually occupy (see ScaleToBox) and
//     sent without an alpha channel (f=24), so a tile costs roughly
//     boxW*boxH*3 bytes instead of the full thumbnail's
//     bucketW*bucketH*4. On a 4x4 grid that is the difference between
//     ~38 MB and ~5 MB for a full page repaint.
//  2. Compression is on the render path's critical section, so zlib runs
//     at BestSpeed. Measured on a 640x960 still: level 1 takes 16 ms and
//     level -1 (default) 39 ms, for a 14% size difference on data that
//     barely compresses anyway — video stills are noise to a deflater.
//
// Data is transmitted (a=t) and displayed by a separate placement
// command (a=p), never with the combined a=T. That split is what lets
// the renderer re-display the same bytes at a different cell box after a
// zoom without re-encoding, and re-send them at any time without
// depending on the terminal keeping unplaced images resident — ghostty
// frees those, which is what used to turn the whole grid black after a
// modal or a zoom.

// Tile is one encoded, ready-to-send kitty image: the a=t transmission
// under ID plus the pixel size the data actually has after pre-scaling.
// The renderer derives the placement cell extent from PxW/PxH so tiles
// keep their aspect ratio instead of being stretched to fill the cell.
type Tile struct {
	Transmit string
	PxW      int
	PxH      int
}

// EncodeTile pre-scales img into the given pixel box and serialises it
// as a transmit-only (a=t) kitty escape under id. Pair with KittyPlace
// to display it. Re-transmitting with the same id replaces the stored
// pixels, which is how the quality ladder (sub-bucket → optimal →
// animation frame) upgrades a cell in place.
func EncodeTile(img image.Image, id uint32, boxPxW, boxPxH int) (*Tile, error) {
	scaled := ScaleToBox(img, boxPxW, boxPxH)
	var sb strings.Builder
	w, h, err := writeTransmitRGB(&sb, scaled, id)
	if err != nil {
		return nil, err
	}
	return &Tile{Transmit: sb.String(), PxW: w, PxH: h}, nil
}

// KittyPlace returns the placement escape that displays image id at the
// current cursor position, scaled into a cols×rows cell box.
func KittyPlace(id uint32, cols, rows uint32) string {
	return fmt.Sprintf("\x1b_Ga=p,i=%d,c=%d,r=%d,q=2\x1b\\", id, cols, rows)
}

// KittyDeletePlacements removes every visible placement. The terminal
// MAY also drop the image data (ghostty frees images that have no
// placement left), so callers must be able to re-transmit — never
// assume a later a=p alone will bring a tile back.
func KittyDeletePlacements() string {
	return "\x1b_Ga=d,d=a\x1b\\"
}

// writeTransmitRGB emits img as chunked a=t transmission in RGB (f=24),
// zlib-compressed at BestSpeed. Returns the transmitted pixel size.
func writeTransmitRGB(out *strings.Builder, img *image.RGBA, id uint32) (int, int, error) {
	encoded, w, h, err := compressRGB(img)
	if err != nil {
		return 0, 0, err
	}
	const chunkSize = 4096
	for i := 0; i < len(encoded); i += chunkSize {
		end := i + chunkSize
		if end > len(encoded) {
			end = len(encoded)
		}
		m := 0
		if end < len(encoded) {
			m = 1
		}
		if i == 0 {
			fmt.Fprintf(out, "\x1b_Ga=t,f=24,s=%d,v=%d,o=z,i=%d,q=2,m=%d;%s\x1b\\",
				w, h, id, m, encoded[i:end])
		} else {
			fmt.Fprintf(out, "\x1b_Gm=%d;%s\x1b\\", m, encoded[i:end])
		}
	}
	return w, h, nil
}

// compressRGB flattens img to packed RGB (no alpha), zlib-compresses at
// BestSpeed and base64-encodes it. Thumbnails and video frames are
// fully opaque, so dropping the alpha byte is free and removes a
// quarter of the bytes from both the deflater's input and the wire.
func compressRGB(img *image.RGBA) (encoded string, w, h int, err error) {
	bounds := img.Bounds()
	w, h = bounds.Dx(), bounds.Dy()

	raw := make([]byte, 0, w*h*3)
	for y := 0; y < h; y++ {
		si := img.PixOffset(bounds.Min.X, bounds.Min.Y+y)
		for x := 0; x < w; x++ {
			raw = append(raw, img.Pix[si], img.Pix[si+1], img.Pix[si+2])
			si += 4
		}
	}

	var compBuf bytes.Buffer
	zw, err := zlib.NewWriterLevel(&compBuf, zlib.BestSpeed)
	if err != nil {
		return "", 0, 0, err
	}
	if _, err = zw.Write(raw); err != nil {
		return "", 0, 0, err
	}
	if err = zw.Close(); err != nil {
		return "", 0, 0, err
	}
	return base64.StdEncoding.EncodeToString(compBuf.Bytes()), w, h, nil
}
