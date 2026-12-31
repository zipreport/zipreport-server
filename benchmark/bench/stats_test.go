// SPDX-License-Identifier: MIT

package main

import (
	"image"
	"image/color"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPercentile(t *testing.T) {
	values := []float64{40, 10, 30, 20}
	assert.Equal(t, 10.0, percentile(values, 0))
	assert.Equal(t, 25.0, percentile(values, 50))
	assert.InDelta(t, 38.5, percentile(values, 95), 1e-9)
	assert.Equal(t, 40.0, percentile(values, 100))
	assert.Equal(t, 7.0, median([]float64{7}))
}

func page(w, h int, black func(x, y int) bool) grey {
	img := image.NewGray(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			v := uint8(255)
			if black(x, y) {
				v = 0
			}
			img.SetGray(x, y, color.Gray{Y: v})
		}
	}
	return toGrey(img)
}

func TestSSIM(t *testing.T) {
	stripes := page(32, 32, func(x, _ int) bool { return x%4 < 2 })
	white := page(32, 32, func(int, int) bool { return false })
	assert.InDelta(t, 1.0, ssim(stripes, stripes), 1e-9)
	assert.Less(t, ssim(stripes, white), 0.1)
	assert.InDelta(t, 1.0, ssim(white, page(48, 40, func(int, int) bool { return false })), 1e-9, "padding is paper")
	one := page(32, 32, func(x, y int) bool { return x%4 < 2 || (x == 3 && y == 3) })
	assert.Greater(t, ssim(stripes, one), 0.9)
	assert.Less(t, ssim(stripes, one), 1.0)
}

func TestVerdict_OverlapIsNoDifference(t *testing.T) {
	base := []float64{100, 102, 104, 106}
	assert.Equal(t, verdictSame, verdict([]float64{70, 75, 80, 101}, base, true), "ranges overlap")
	assert.Equal(t, verdictSame, verdict([]float64{95, 96, 97, 98}, base, true), "apart but under 10 %")
	assert.Equal(t, verdictFaster, verdict([]float64{70, 72, 74, 76}, base, true))
	assert.Equal(t, verdictSlower, verdict([]float64{130, 132, 134, 136}, base, true))
	assert.Equal(t, verdictSlower, verdict([]float64{70, 72, 74, 76}, base, false), "higher is better")
	assert.Equal(t, verdictFaster, verdict([]float64{130, 132, 134, 136}, base, false))
	assert.Equal(t, verdictNone, verdict([]float64{70, 72, 74}, base, true), "3 blocks")
	assert.Equal(t, verdictNone, verdict(base, []float64{70}, true), "1 baseline block")
}

func TestBlockOrderAlternates(t *testing.T) {
	lanes := []lane{{Name: "a"}, {Name: "b"}, {Name: "c"}}
	assert.Equal(t, lanes, blockOrder(lanes, 0))
	assert.Equal(t, []lane{{Name: "c"}, {Name: "b"}, {Name: "a"}}, blockOrder(lanes, 1))
	assert.Equal(t, "a", lanes[0].Name, "the input is not reordered")
}

func TestAggregateCountsFailures(t *testing.T) {
	stats := aggregate(
		[]requestRecord{
			{Block: 1, Lane: "a", Case: "x", Clients: 1, LatencyMs: 10},
			{Block: 1, Lane: "a", Case: "x", Clients: 1, LatencyMs: 9000, Error: "status 500"},
		},
		[]cellRecord{{Block: 1, Lane: "a", Case: "x", Clients: 1, Seconds: 2, Requests: 2, Errors: 1}})
	s := stats[cellKey{"x", 1, "a"}]
	assert.Equal(t, 1, s.errors)
	assert.Equal(t, []float64{10}, s.p50)
	assert.Equal(t, []float64{0.5}, s.throughput)
}
