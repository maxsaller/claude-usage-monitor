package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

// trayIcon draws the menubar glyph as a PNG of size by size pixels: a ring with
// a pie inside that shows the fraction remaining. As usage grows the pie empties
// clockwise from the top. With ok false it draws a hollow dashed ring instead.
//
// Only the alpha channel matters, because macOS tints template images to suit
// the menubar. The menubar is 22 points high, so 44 pixels is exact on a 2x
// display.
func trayIcon(remaining float64, ok bool, size int) []byte {
	const (
		points = 22.0 // the drawing below is in menubar points
		outer  = 7.5
		stroke = 1.5
		pie    = 4.5
		dashes = 8
		grid   = 4 // samples per pixel and axis, for smooth edges
	)
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	scale := points / float64(size)

	inside := func(x, y float64) bool {
		radius := math.Hypot(x, y)
		turn := math.Atan2(x, -y) / (2 * math.Pi) // clockwise from the top
		if turn < 0 {
			turn++
		}
		if radius <= outer && radius >= outer-stroke {
			return ok || math.Mod(turn*dashes+0.3, 1) < 0.6
		}
		return ok && radius <= pie && turn >= 1-remaining
	}

	for py := range size {
		for px := range size {
			hits := 0
			for i := range grid * grid {
				x := (float64(px) + (float64(i%grid)+0.5)/grid) * scale
				y := (float64(py) + (float64(i/grid)+0.5)/grid) * scale
				if inside(x-points/2, y-points/2) {
					hits++
				}
			}
			img.SetNRGBA(px, py, color.NRGBA{A: uint8(hits * 255 / (grid * grid))})
		}
	}

	var buf bytes.Buffer
	_ = png.Encode(&buf, img) // writing to a buffer can't fail
	return buf.Bytes()
}
