package hd

import (
	"image"
	"image/draw"
)

// ToRGBA returns img as *image.RGBA, reusing the input when it already
// is one. Every encoder path needs direct Pix access.
func ToRGBA(img image.Image) *image.RGBA {
	if r, ok := img.(*image.RGBA); ok {
		return r
	}
	b := img.Bounds()
	out := image.NewRGBA(b)
	draw.Draw(out, b, img, b.Min, draw.Src)
	return out
}

// FitBox returns the largest size <= (boxW, boxH) that preserves the
// aspect ratio of (w, h). Never upscales: an image smaller than the box
// keeps its own size, because upscaling in Go would ship more bytes to
// the terminal for no extra detail — the terminal can stretch the
// placement instead.
func FitBox(w, h, boxW, boxH int) (int, int) {
	if w <= 0 || h <= 0 || boxW <= 0 || boxH <= 0 {
		return w, h
	}
	if w <= boxW && h <= boxH {
		return w, h
	}
	// Compare w/h against boxW/boxH with integer cross-multiplication.
	if w*boxH > h*boxW {
		// Width-limited.
		nh := h * boxW / w
		if nh < 1 {
			nh = 1
		}
		return boxW, nh
	}
	nw := w * boxH / h
	if nw < 1 {
		nw = 1
	}
	return nw, boxH
}

// ScaleToBox downscales img to fit inside a (boxW, boxH) pixel box,
// preserving aspect ratio, using area averaging (box filter).
//
// This is the single biggest lever on both CPU and TTY bandwidth in the
// whole pipeline. A 640x960 cache thumbnail is ~2.4 MB once
// zlib+base64-encoded for the kitty protocol; scaled down to the cell
// box it actually occupies on screen (e.g. 456x160) it is ~0.3 MB. The
// terminal used to do this scaling itself — after we had already paid
// to compress and transmit every full-resolution pixel.
//
// Area averaging is the right filter for downscaling by arbitrary
// factors: it reads every source pixel exactly once, so cost is linear
// in the source image, and it produces no aliasing on the fine detail
// that video stills are full of.
func ScaleToBox(img image.Image, boxW, boxH int) *image.RGBA {
	src := ToRGBA(img)
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	dw, dh := FitBox(sw, sh, boxW, boxH)
	if dw == sw && dh == sh {
		return src
	}

	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	// Per-destination-row accumulation over the source rows that map
	// into it. Integer sums; the divisor is the exact pixel count of
	// the source rectangle, so there is no rounding drift across the
	// image.
	var accR, accG, accB []uint32
	accR = make([]uint32, dw)
	accG = make([]uint32, dw)
	accB = make([]uint32, dw)
	counts := make([]uint32, dw)

	// Precompute the destination column for each source column.
	colOf := make([]int, sw)
	for x := 0; x < sw; x++ {
		c := x * dw / sw
		if c >= dw {
			c = dw - 1
		}
		colOf[x] = c
	}

	flush := func(dy int, rows uint32) {
		if rows == 0 {
			return
		}
		di := dst.PixOffset(0, dy)
		for c := 0; c < dw; c++ {
			n := counts[c]
			if n == 0 {
				n = 1
			}
			dst.Pix[di] = uint8(accR[c] / n)
			dst.Pix[di+1] = uint8(accG[c] / n)
			dst.Pix[di+2] = uint8(accB[c] / n)
			dst.Pix[di+3] = 0xff
			di += 4
			accR[c], accG[c], accB[c], counts[c] = 0, 0, 0, 0
		}
	}

	curDy := 0
	var rowsInBand uint32
	for y := 0; y < sh; y++ {
		dy := y * dh / sh
		if dy >= dh {
			dy = dh - 1
		}
		if dy != curDy {
			flush(curDy, rowsInBand)
			curDy = dy
			rowsInBand = 0
		}
		si := src.PixOffset(sb.Min.X, sb.Min.Y+y)
		for x := 0; x < sw; x++ {
			c := colOf[x]
			accR[c] += uint32(src.Pix[si])
			accG[c] += uint32(src.Pix[si+1])
			accB[c] += uint32(src.Pix[si+2])
			counts[c]++
			si += 4
		}
		rowsInBand++
	}
	flush(curDy, rowsInBand)
	return dst
}
