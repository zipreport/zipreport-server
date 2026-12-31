// SPDX-License-Identifier: MIT

package main

import (
	"math"
	"slices"
)

const (
	verdictBlocks     = 4    // fewer blocks per lane give no verdict
	verdictDifference = 0.10 // of the baseline's median

	verdictNone   = ""
	verdictSame   = "no measurable difference"
	verdictFaster = "faster"
	verdictSlower = "slower"
)

// percentile interpolates linearly between the closest ranks; p is in [0, 100].
func percentile(values []float64, p float64) float64 {
	if len(values) == 0 {
		return math.NaN()
	}
	s := slices.Sorted(slices.Values(values))
	rank := p / 100 * float64(len(s)-1)
	lo := int(math.Floor(rank))
	hi := int(math.Ceil(rank))
	return s[lo] + (s[hi]-s[lo])*(rank-float64(lo))
}

func median(values []float64) float64 { return percentile(values, 50) }

// verdict compares one metric of a lane with the baseline, from one value per block of each. It says faster or
// slower only if the block ranges do not overlap and the medians differ by at least 10 %.
func verdict(lane, baseline []float64, lowerIsBetter bool) string {
	if len(lane) < verdictBlocks || len(baseline) < verdictBlocks {
		return verdictNone
	}
	overlap := slices.Min(lane) <= slices.Max(baseline) && slices.Min(baseline) <= slices.Max(lane)
	a, b := median(lane), median(baseline)
	if overlap || math.Abs(a-b)/b < verdictDifference {
		return verdictSame
	}
	if (a < b) == lowerIsBetter {
		return verdictFaster
	}
	return verdictSlower
}
