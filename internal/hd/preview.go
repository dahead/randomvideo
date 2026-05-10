// Package hd renders images to the terminal using the kitty, iTerm2, or
// sixel inline-image protocols. It does not provide a fallback: callers are
// expected to surface the "unsupported terminal" error from Detect to the
// user so they can switch terminals.
package hd

import (
	"errors"
	"fmt"
	"image"
	"image/color/palette"
	"image/draw"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"strings"

	"github.com/BourgeoisBear/rasterm"
)

// Protocol is the inline-image protocol the active terminal supports.
type Protocol int

const (
	ProtoNone Protocol = iota
	ProtoKitty
	ProtoIterm
	ProtoSixel
)

func (p Protocol) String() string {
	switch p {
	case ProtoKitty:
		return "kitty"
	case ProtoIterm:
		return "iterm2"
	case ProtoSixel:
		return "sixel"
	}
	return "none"
}

// ErrUnsupported is returned by Detect when no inline-image protocol is
// available on the current terminal.
var ErrUnsupported = errors.New("terminal does not support inline images (need kitty/wezterm/ghostty/iTerm2/sixel)")

// Detect returns the first inline-image protocol the active terminal
// advertises. Order: kitty > iTerm2 > sixel. Returns ErrUnsupported if none
// of them are available — typical for Alacritty.
func Detect() (Protocol, error) {
	if rasterm.IsKittyCapable() {
		return ProtoKitty, nil
	}
	if rasterm.IsItermCapable() {
		return ProtoIterm, nil
	}
	if ok, _ := rasterm.IsSixelCapable(); ok {
		return ProtoSixel, nil
	}
	return ProtoNone, ErrUnsupported
}

// LoadImage decodes path as image.Image. JPEG and PNG are supported via the
// standard library's blank-imported decoders.
func LoadImage(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	return img, nil
}

// RenderFile emits an inline-image escape sequence for the given image file
// to out, picking the protocol that matches the current terminal.
//
// cellCols and cellRows are honored by Kitty (which sizes images in cells);
// sixel/iTerm2 ignore them and render at the image's native pixel size.
func RenderFile(out io.Writer, path string, p Protocol, cellCols, cellRows uint32) error {
	img, err := LoadImage(path)
	if err != nil {
		return err
	}
	return Render(out, img, p, cellCols, cellRows)
}

// Render emits inline-image data for img using the given protocol.
func Render(out io.Writer, img image.Image, p Protocol, cellCols, cellRows uint32) error {
	switch p {
	case ProtoKitty:
		return rasterm.KittyWriteImage(out, img, rasterm.KittyImgOpts{
			DstCols: cellCols,
			DstRows: cellRows,
		})
	case ProtoIterm:
		return rasterm.ItermWriteImage(out, img)
	case ProtoSixel:
		return rasterm.SixelWriteImage(out, toPaletted(img))
	}
	return ErrUnsupported
}

// KittyDeleteAll returns the escape sequence that removes all kitty
// images AND frees their image storage. The d=A modifier (capital A)
// is critical — without it kitty only deletes visible placements but
// keeps image data resident, so a subsequent re-display can still
// resurrect them. With d=A the slate is truly wiped, which is what
// the overlay code path needs so the modal card isn't covered by
// stale thumbnails.
//
// Sixel/iTerm don't need an equivalent: sixel pixels are cleared by
// \x1b[2J, iTerm2 inline images scroll like text.
func KittyDeleteAll() string {
	return "\x1b_Ga=d,d=A\x1b\\"
}

// EncodeKitty renders img as a kitty graphics escape string sized to fit
// the given cell box. The optional imageID is passed as kitty's "i="
// parameter so the renderer can replace this image in place by re-
// transmitting with the same ID — no flicker, no need for KittyDeleteAll
// during normal cell updates. Pass 0 to let kitty allocate.
func EncodeKitty(img image.Image, cellCols, cellRows uint32, imageID uint32) (string, error) {
	var sb strBuilder
	if err := rasterm.KittyWriteImage(&sb, img, rasterm.KittyImgOpts{
		DstCols: cellCols,
		DstRows: cellRows,
		ImageId: imageID,
	}); err != nil {
		return "", err
	}
	return sb.s.String(), nil
}

// strBuilder is a small io.Writer adapter so the rasterm functions can write
// into a strings.Builder.
type strBuilder struct{ s strings.Builder }

func (b *strBuilder) Write(p []byte) (int, error) { return b.s.Write(p) }

// toPaletted reduces img to a 256-color paletted image suitable for the
// sixel encoder. Uses the standard-library Plan9 palette with Floyd-Steinberg
// dithering — adequate for previews; not pixel-perfect.
func toPaletted(img image.Image) *image.Paletted {
	b := img.Bounds()
	p := image.NewPaletted(b, palette.Plan9)
	draw.FloydSteinberg.Draw(p, b, img, b.Min)
	return p
}
