// SPDX-License-Identifier: MIT

package main

import (
	"image"
	"image/color"
)

// grey is an image as luminance values.
type grey struct {
	w, h int
	v    []float64
}

func toGrey(img image.Image) grey {
	b := img.Bounds()
	g := grey{w: b.Dx(), h: b.Dy(), v: make([]float64, b.Dx()*b.Dy())}
	for y := range g.h {
		for x := range g.w {
			g.v[y*g.w+x] = float64(color.GrayModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.Gray).Y)
		}
	}
	return g
}

// at is the luminance at x, y; outside the image is paper.
func (g grey) at(x, y int) float64 {
	if x >= g.w || y >= g.h {
		return 255
	}
	return g.v[y*g.w+x]
}

// ssim is the mean structural similarity of two pages over 8x8 windows: 1 means identical. A page smaller than the
// other is padded with white.
func ssim(a, b grey) float64 {
	const window = 8
	const c1, c2 = (0.01 * 255) * (0.01 * 255), (0.03 * 255) * (0.03 * 255)
	w, h := max(a.w, b.w), max(a.h, b.h)
	total, n := 0.0, 0
	for y0 := 0; y0 < h; y0 += window {
		for x0 := 0; x0 < w; x0 += window {
			var sa, sb, saa, sbb, sab float64
			for y := y0; y < y0+window; y++ {
				for x := x0; x < x0+window; x++ {
					p, q := a.at(x, y), b.at(x, y)
					sa, sb, saa, sbb, sab = sa+p, sb+q, saa+p*p, sbb+q*q, sab+p*q
				}
			}
			const k = window * window
			ma, mb := sa/k, sb/k
			va, vb, cov := saa/k-ma*ma, sbb/k-mb*mb, sab/k-ma*mb
			total += (2*ma*mb + c1) * (2*cov + c2) / ((ma*ma + mb*mb + c1) * (va + vb + c2))
			n++
		}
	}
	return total / float64(n)
}
