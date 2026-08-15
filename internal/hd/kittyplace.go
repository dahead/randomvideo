package hd

import (
	"fmt"
	"image"
	"image/draw"
	"strings"
)

// This file implements the transmit-once / place-many half of the kitty
// graphics protocol. A tile's pixel data is sent to the terminal exactly
// once (a=t, no display); every subsequent draw of that tile — page
// flips, filter changes, modal round-trips — is a placement command
// (a=p) of a few dozen bytes that the terminal serves from its own
// image storage without decoding anything again.

// EncodeKittyTransmit serialises img as a transmit-only (a=t) kitty
// escape string under the given image id. The terminal stores the
// pixels but displays nothing; pair with KittyPlace to show it.
// Re-transmitting with the same id replaces the stored pixels, which is
// how quality upgrades (sub-bucket → optimal → anim frame) work.
//
// q=2 suppresses the terminal's transmission responses so they don't
// flood the input parser.
func EncodeKittyTransmit(img image.Image, id uint32) (string, error) {
	rgba, ok := img.(*image.RGBA)
	if !ok {
		b := img.Bounds()
		rgba = image.NewRGBA(b)
		draw.Draw(rgba, b, img, b.Min, draw.Src)
	}
	var sb strings.Builder
	if err := writeKittyTransmit(&sb, rgba, id); err != nil {
		return "", err
	}
	return sb.String(), nil
}

// KittyPlace returns the placement escape that displays image id at the
// current cursor position, scaled into a cols×rows cell box.
func KittyPlace(id uint32, cols, rows uint32) string {
	return fmt.Sprintf("\x1b_Ga=p,i=%d,c=%d,r=%d,q=2\x1b\\", id, cols, rows)
}

// KittyDeletePlacements removes every visible placement but keeps the
// transmitted image data resident (lowercase d=a), so the images can be
// re-placed later without re-uploading a single pixel. This is the
// layout-change / modal-overlay wipe; KittyDeleteAll (d=A) is reserved
// for when the data itself must be freed.
func KittyDeletePlacements() string {
	return "\x1b_Ga=d,d=a\x1b\\"
}

// writeKittyTransmit mirrors writeKittyFrame but sends a=t (store only,
// no display, no display geometry — placement supplies c/r later).
func writeKittyTransmit(out *strings.Builder, img *image.RGBA, id uint32) error {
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
		m := 0
		if end < len(encoded) {
			m = 1
		}
		if i == 0 {
			fmt.Fprintf(out, "\x1b_Ga=t,f=32,s=%d,v=%d,o=z,i=%d,q=2,m=%d;%s\x1b\\",
				w, h, id, m, encoded[i:end])
		} else {
			fmt.Fprintf(out, "\x1b_Gm=%d;%s\x1b\\", m, encoded[i:end])
		}
	}
	return nil
}
