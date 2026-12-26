package tcd

import (
	"math"
	"math/rand"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/dwt"
)

// TestRoundSampleOutsideInt32 checks that a sample int32 cannot hold becomes
// the nearest one it can. The Go specification leaves int32(v) to the
// platform there: amd64 returned -2^31 for every one of them and arm64 the
// nearest.
func TestRoundSampleOutsideInt32(t *testing.T) {
	for _, c := range []struct {
		v    float64
		want int32
	}{
		{math.MaxInt32, math.MaxInt32},
		{math.MaxInt32 - 0.6, math.MaxInt32 - 1},
		{math.MaxInt32 + 0.4, math.MaxInt32},
		{math.MaxInt32 + 0.6, math.MaxInt32},
		{5e9, math.MaxInt32},
		{1e19, math.MaxInt32},
		{math.Inf(1), math.MaxInt32},
		{math.MinInt32, math.MinInt32},
		{math.MinInt32 + 0.6, math.MinInt32 + 1},
		{math.MinInt32 - 0.6, math.MinInt32},
		{-5e9, math.MinInt32},
		{-1e19, math.MinInt32},
		{math.Inf(-1), math.MinInt32},
		{2.5, 2},
		{-3.5, -4},
	} {
		if got := RoundSample(c.v); got != c.want {
			t.Errorf("RoundSample(%v) = %d, want %d", c.v, got, c.want)
		}
	}
}

// TestSynthesisThatPassesTheBoundFitsInt32 holds synthesis53Overflows to what
// it promises: for coefficients it lets through, the 32-bit inverse 5/3 gives
// what the 64-bit one does. The coefficients have all the bits it admits, their
// signs those that push one sample as far as they can, found by trying each
// alone, and then random. With one bit more it has to say so.
func TestSynthesisThatPassesTheBoundFitsInt32(t *testing.T) {
	const w, h = 13, 11
	r := rand.New(rand.NewSource(107))
	for levels := 1; levels <= 4; levels++ {
		most := int64((1<<30 - 1 - 4*levels - 1) / (1 + 6*levels))
		peak := int64(1)
		for 2*peak <= most {
			peak *= 2
		}
		peak-- // the magnitudes of as many bits as are let through
		signs := make([]int64, w*h)
		target := 5*w + 5
		for i := range signs {
			one := make([]int64, w*h)
			one[i] = 1 << 20
			dwt.ReconstructMultiLevel53Tile64(one, w, h, 0, 0, levels)
			signs[i] = 1
			if one[target] < 0 {
				signs[i] = -1
			}
		}
		for trial := 0; trial < 50; trial++ {
			narrow, wide := make([]int32, w*h), make([]int64, w*h)
			for i := range wide {
				if trial > 1 {
					signs[i] = int64(1 - 2*r.Intn(2))
				} else if trial == 1 {
					signs[i] = -signs[i]
				}
				wide[i] = signs[i] * peak
				narrow[i] = int32(wide[i])
			}
			if synthesis53Overflows(narrow, levels) {
				t.Fatalf("%d levels: %d is refused, and the bound is above it", levels, peak)
			}
			dwt.ReconstructMultiLevel53(narrow, w, h, levels)
			dwt.ReconstructMultiLevel53Tile64(wide, w, h, 0, 0, levels)
			for i, v := range wide {
				if int64(narrow[i]) != v {
					t.Fatalf("%d levels, trial %d: sample %d is %d in 32 bits and %d in 64", levels, trial, i, narrow[i], v)
				}
			}
		}
		if !synthesis53Overflows([]int32{int32(-peak - 2)}, levels) {
			t.Errorf("%d levels: %d is let through", levels, -peak-2)
		}
	}
}
