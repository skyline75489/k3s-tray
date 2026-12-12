package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

// makeCirclePNG builds a 32x32 PNG tray icon with a crisp status circle.
func makeCirclePNG(fill, border color.RGBA) []byte {
	const size = 32
	img := image.NewNRGBA(image.Rect(0, 0, size, size))

	cx, cy := float64(size-1)/2.0, float64(size-1)/2.0
	outerR := 13.0
	innerR := 10.5

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			dx := float64(x) - cx
			dy := float64(y) - cy
			d := math.Hypot(dx, dy)

			switch {
			case d <= innerR:
				img.SetNRGBA(x, y, color.NRGBA(fill))
			case d <= outerR:
				img.SetNRGBA(x, y, color.NRGBA(border))
			case d <= outerR+1.0:
				alpha := uint8(float64(border.A) * (outerR + 1.0 - d))
				img.SetNRGBA(x, y, color.NRGBA{R: border.R, G: border.G, B: border.B, A: alpha})
			}
		}
	}

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

var (
	iconGreen  = makeCirclePNG(color.RGBA{R: 34, G: 197, B: 94, A: 255}, color.RGBA{R: 21, G: 128, B: 61, A: 255})
	iconYellow = makeCirclePNG(color.RGBA{R: 250, G: 204, B: 21, A: 255}, color.RGBA{R: 161, G: 98, B: 7, A: 255})
	iconRed    = makeCirclePNG(color.RGBA{R: 239, G: 68, B: 68, A: 255}, color.RGBA{R: 153, G: 27, B: 27, A: 255})
)
